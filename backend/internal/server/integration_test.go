// Integration tests for the HTTP server.

package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/sse"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	"golang.org/x/crypto/bcrypt"
)

var testJWTSecret = []byte("test-secret-key-32-bytes-long!!!")

type testEnv struct {
	config        *Config
	dataDir       string
	server        *httptest.Server
	services      *handlers.Services
	userService   *identity.UserService
	orgService    *identity.OrganizationService
	wsService     *identity.WorkspaceService
	orgMemService *identity.OrganizationMembershipService
	wsMemService  *identity.WorkspaceMembershipService
	orgInvService *identity.OrganizationInvitationService
	wsInvService  *identity.WorkspaceInvitationService
	fileStore     *content.FileStoreService
	// fatal is canceled with the cause of the file store's first shutdown,
	// as main's context is.
	fatal context.Context
}

func setupTestEnv(t testing.TB) *testEnv {
	tempDir := t.TempDir()
	dbDir := filepath.Join(tempDir, "db")
	if err := os.MkdirAll(dbDir, 0o755); err != nil { //nolint:gosec // G301: test data
		t.Fatal(err)
	}

	rootRepo, err := git.NewRootRepo(t.Context(), tempDir, "test", "test@test.com")
	if err != nil {
		t.Fatalf("NewRootRepo: %v", err)
	}

	userService, err := identity.NewUserService(filepath.Join(dbDir, "users.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewUserService: %v", err)
	}
	userService.SetBcryptCostForTesting(bcrypt.MinCost)

	orgService, err := identity.NewOrganizationService(filepath.Join(dbDir, "organizations.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewOrganizationService: %v", err)
	}

	wsService, err := identity.NewWorkspaceService(filepath.Join(dbDir, "workspaces.jsonl"), orgService, rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewWorkspaceService: %v", err)
	}

	orgMemService, err := identity.NewOrganizationMembershipService(filepath.Join(dbDir, "org_memberships.jsonl"), userService, orgService, rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewOrganizationMembershipService: %v", err)
	}

	wsMemService, err := identity.NewWorkspaceMembershipService(filepath.Join(dbDir, "ws_memberships.jsonl"), wsService, orgService, rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewWorkspaceMembershipService: %v", err)
	}

	orgInvService, err := identity.NewOrganizationInvitationService(filepath.Join(dbDir, "org_invitations.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewOrganizationInvitationService: %v", err)
	}

	wsInvService, err := identity.NewWorkspaceInvitationService(filepath.Join(dbDir, "ws_invitations.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewWorkspaceInvitationService: %v", err)
	}

	gitMgr := git.NewManager(tempDir, "test", "test@example.com")

	serverCfg := &storagev1.ServerConfig{
		JWTSecret:  testJWTSecret,
		Quotas:     storage.DefaultServerQuotas(false),
		RateLimits: storage.DefaultRateLimits(),
	}
	settings := storage.NewServerSettings(serverCfg)
	fatal, shutdown := context.WithCancelCause(t.Context())
	fileStore, err := content.NewFileStoreService(tempDir, gitMgr, wsService, orgService, settings, shutdown)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}

	sessionService, err := identity.NewSessionService(filepath.Join(dbDir, "sessions.jsonl"), rootRepo.MarkDBDirty)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	svc := &handlers.Services{
		FileStore:     fileStore,
		Search:        content.NewSearchService(fileStore),
		User:          userService,
		Organization:  orgService,
		Workspace:     wsService,
		OrgInvitation: orgInvService,
		WSInvitation:  wsInvService,
		OrgMembership: orgMemService,
		WSMembership:  wsMemService,
		Session:       sessionService,
		EmailVerif:    nil, // disabled
		Email:         nil, // disabled
		RootRepo:      rootRepo,
		Broker:        sse.NewBroker(),
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.StopBackground(ctx); err != nil {
			t.Errorf("stop background work: %v", err)
		}
	})

	cfg := &Config{
		ServerSettings: settings,
		ConfigDir:      t.TempDir(),
		BaseURL:        "http://localhost:8080",
		Version:        "test",
		GoVersion:      "go1.24.0",
		Revision:       "abc1234",
		Dirty:          false,
		OAuth:          OAuthConfig{GitHubClientID: "client", GitHubClientSecret: "secret"},
	}
	router := NewRouter(testlog.New(t), svc, cfg)

	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	return &testEnv{
		config:        cfg,
		dataDir:       tempDir,
		server:        server,
		services:      svc,
		userService:   userService,
		orgService:    orgService,
		wsService:     wsService,
		orgMemService: orgMemService,
		wsMemService:  wsMemService,
		orgInvService: orgInvService,
		wsInvService:  wsInvService,
		fileStore:     fileStore,
		fatal:         fatal,
	}
}

// publishWriteRate publishes perMin as the server write rate through the
// administrator API, keeping the other rates. The first registered account
// is the administrator. HTTP and MCP writes share each user's write budget, so
// a test that writes more than its burst raises the rate here.
func (e *testEnv) publishWriteRate(t testing.TB, admin string, perMin int) {
	var current dto.ServerConfigResponse
	if code := e.doJSON(t, http.MethodGet, "/api/mddb/v1/server/config", nil, &current, admin); code != http.StatusOK {
		t.Fatalf("read server config: %d", code)
	}
	r := current.RateLimits
	limits := dto.RateLimitsConfigUpdate{AuthRatePerMin: r.AuthRatePerMin, WriteRatePerMin: perMin, ReadAuthRatePerMin: r.ReadAuthRatePerMin, ReadUnauthRatePerMin: r.ReadUnauthRatePerMin}
	if code := e.doJSON(t, http.MethodPost, "/api/mddb/v1/server/config", dto.UpdateServerConfigRequest{RateLimits: &limits}, nil, admin); code != http.StatusOK {
		t.Fatalf("publish write rate: %d", code)
	}
}

// doJSON performs an HTTP request, decodes the JSON response, and returns the status code.
// Body is always read and closed before returning.
func (e *testEnv) doJSON(t testing.TB, method, path string, body, response any, token string) int {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("Marshal request body: %v", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(t.Context(), method, e.server.URL+path, bodyReader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("Do request: %v", err)
	}

	data, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("ReadAll/Close: %v", err)
	}

	if response != nil && len(data) > 0 {
		if err := json.Unmarshal(data, response); err != nil {
			t.Fatalf("Unmarshal response: %v\nBody: %s", err, string(data))
		}
	}

	return resp.StatusCode
}

// wsInvite returns the acceptance of the admin's bearer invitation to ws.
func (e *testEnv) wsInvite(t *testing.T, ws ksid.ID, role dto.WorkspaceRole, adminToken string) dto.AcceptInvitationRequest {
	var inv dto.WSInvitationResponse
	if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.String()+"/invitations", dto.CreateWSInvitationRequest{Role: role}, &inv, adminToken); status != http.StatusOK {
		t.Fatalf("invite to %s: %d", ws, status)
	}
	return dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}
}

// joinWorkspace has the recipient accept the admin's bearer invitation to ws.
func (e *testEnv) joinWorkspace(t *testing.T, ws ksid.ID, role dto.WorkspaceRole, adminToken, recipientToken string) {
	if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", e.wsInvite(t, ws, role, adminToken), nil, recipientToken); status != http.StatusOK {
		t.Fatalf("join %s: %d", ws, status)
	}
}

func TestIntegration(t *testing.T) {
	t.Parallel()
	t.Run("Health reports failed history without rejecting persisted registration", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)
		lock := filepath.Join(env.dataDir, ".git", "index.lock")
		if err := os.WriteFile(lock, []byte("test owns this lock"), 0o600); err != nil {
			t.Fatal(err)
		}
		var registered dto.AuthResponse
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", &dto.RegisterRequest{Email: "history@example.com", Password: "password123", Name: "History"}, &registered, "")
		if status != http.StatusOK || registered.Token == "" {
			t.Fatalf("persisted registration: status=%d token present=%t", status, registered.Token != "")
		}
		var failure dto.ErrorResponse
		if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/health", nil, &failure, ""); status != http.StatusServiceUnavailable {
			t.Fatalf("health after failed history: %d, want503", status)
		}
		if failure.Error.Code != dto.ErrorCodeStorageError || strings.Contains(failure.Error.Message, env.dataDir) || strings.Contains(failure.Error.Message, "index.lock") {
			t.Fatalf("public history error leaks Git details or has wrong code: %+v", failure)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		if err := env.services.RootRepo.CommitDBChanges(t.Context(), git.Author{}, "recover database history"); err != nil {
			t.Fatal(err)
		}
		var health dto.HealthResponse
		if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/health", nil, &health, ""); status != http.StatusOK || health.Status != "ok" {
			t.Fatalf("recovered health: %d %+v", status, health)
		}
		if env.services.User.Count() != 1 || env.services.Session.CountActive() != 1 {
			t.Fatal("history recovery replayed registration")
		}
	})
	t.Run("AdminRejectsUnavailableHistory", func(t *testing.T) {
		t.Parallel()

		env := setupTestEnv(t)
		var auth dto.AuthResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "admin@example.com", Password: "testpassword123", Name: "Admin"}, &auth, ""); status != http.StatusOK {
			t.Fatalf("register status=%d", status)
		}
		var org dto.OrganizationResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Org"}, &org, auth.Token); status != http.StatusOK {
			t.Fatalf("organization status=%d", status)
		}
		var ws dto.WorkspaceResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Workspace"}, &ws, auth.Token); status != http.StatusOK {
			t.Fatalf("workspace status=%d", status)
		}
		if _, err := env.fileStore.GetWorkspaceStore(t.Context(), ws.ID); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(env.dataDir, ws.ID.String(), ".git"), filepath.Join(env.dataDir, ws.ID.String(), "unavailable-git")); err != nil {
			t.Fatal(err)
		}
		var result dto.ErrorResponse
		if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/admin/server", nil, &result, auth.Token); status != http.StatusInternalServerError {
			t.Fatalf("admin hid unavailable workspace history: HTTP%d", status)
		}
	})
	t.Run("AdminReportsPooledAndDataDirectoryStorage", func(t *testing.T) {
		t.Parallel()

		env := setupTestEnv(t)
		var auth dto.AuthResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "admin@example.com", Password: "testpassword123", Name: "Admin"}, &auth, ""); status != http.StatusOK {
			t.Fatalf("register status=%d", status)
		}
		var org dto.OrganizationResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Org"}, &org, auth.Token); status != http.StatusOK {
			t.Fatalf("organization status=%d", status)
		}
		var ws dto.WorkspaceResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Workspace"}, &ws, auth.Token); status != http.StatusOK {
			t.Fatalf("workspace status=%d", status)
		}
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Page", Content: "content"}, nil, auth.Token); status != http.StatusOK {
			t.Fatalf("page status=%d", status)
		}
		// The next growth check measures the first page for the pool.
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Second", Content: "content"}, nil, auth.Token); status != http.StatusOK {
			t.Fatalf("page status=%d", status)
		}
		var detail dto.AdminServerDetail
		if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/admin/server", nil, &detail, auth.Token); status != http.StatusOK {
			t.Fatalf("admin status=%d", status)
		}
		// Git history and server tables make the raw directory the largest.
		if detail.PooledStorageBytes <= 0 || detail.DataDirectoryBytes <= detail.TotalStorage || detail.TotalStorage <= detail.PooledStorageBytes {
			t.Fatalf("storage: %+v", detail)
		}
	})
	t.Run("UnreadableStorageStopsTheServer", func(t *testing.T) {
		t.Parallel()

		if runtime.GOOS == "windows" {
			t.Skip("directory permissions do not deny the owner on Windows")
		}
		deny := func(t *testing.T, dir string) {
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: a directory needs its search bit.
		}
		t.Run("workspace measurement", func(t *testing.T) {
			t.Parallel()

			env := setupTestEnv(t)
			var auth dto.AuthResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "owner@example.com", Password: "testpassword123", Name: "Owner"}, &auth, ""); status != http.StatusOK {
				t.Fatalf("register status=%d", status)
			}
			var org dto.OrganizationResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Org"}, &org, auth.Token); status != http.StatusOK {
				t.Fatalf("organization status=%d", status)
			}
			var ws dto.WorkspaceResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Workspace"}, &ws, auth.Token); status != http.StatusOK {
				t.Fatalf("workspace status=%d", status)
			}
			var page dto.CreatePageResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Page", Content: "content"}, &page, auth.Token); status != http.StatusOK {
				t.Fatalf("page status=%d", status)
			}
			deny(t, filepath.Join(env.dataDir, ws.ID.String(), page.ID.String()))
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Other", Content: "content"}, nil, auth.Token); status != http.StatusInternalServerError {
				t.Fatalf("growth in an unreadable workspace: HTTP%d", status)
			}
			if err := context.Cause(env.fatal); !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "measure workspace "+ws.ID.String()) {
				t.Fatalf("shutdown cause: %v", err)
			}
		})
		t.Run("data directory walk", func(t *testing.T) {
			t.Parallel()

			env := setupTestEnv(t)
			var auth dto.AuthResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "admin@example.com", Password: "testpassword123", Name: "Admin"}, &auth, ""); status != http.StatusOK {
				t.Fatalf("register status=%d", status)
			}
			// No workspace holds this directory, so only the walk reads it.
			dir := filepath.Join(env.dataDir, "unreadable")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			deny(t, dir)
			if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/admin/server", nil, nil, auth.Token); status != http.StatusInternalServerError {
				t.Fatalf("admin over an unreadable data directory: HTTP%d", status)
			}
			if err := context.Cause(env.fatal); !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "walk data directory: open "+dir) {
				t.Fatalf("shutdown cause: %v", err)
			}
		})
	})

	t.Run("Health", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		var health dto.HealthResponse
		status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/health", nil, &health, "")
		if status != http.StatusOK {
			t.Errorf("GET /api/mddb/v1/health: got status %d, want %d", status, http.StatusOK)
		}

		if health.Status != "ok" {
			t.Errorf("Health status: got %q, want %q", health.Status, "ok")
		}
		if health.Version != "test" {
			t.Errorf("Health version: got %q, want %q", health.Version, "test")
		}
		if health.GoVersion != "go1.24.0" {
			t.Errorf("Health go_version: got %q, want %q", health.GoVersion, "go1.24.0")
		}
		if health.Revision != "abc1234" {
			t.Errorf("Health revision: got %q, want %q", health.Revision, "abc1234")
		}
		if health.Dirty {
			t.Error("Health dirty: got true, want false")
		}
	})

	t.Run("RateLimitIgnoresSpoofedForwardedFor", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// The test client is not a trusted proxy, so rotating X-Forwarded-For
		// must not move the login attempts into fresh rate limit buckets.
		var limited bool
		for i := range 20 {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+"/api/mddb/v1/auth/login", strings.NewReader(`{"email":"a@example.com","password":"wrong"}`))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			limited = limited || resp.StatusCode == http.StatusTooManyRequests
		}
		if !limited {
			t.Error("20 login attempts with rotating X-Forwarded-For were never rate limited")
		}
	})

	t.Run("UserWorkflow", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Register a new user
		registerReq := dto.RegisterRequest{
			Email:    "alice@example.com",
			Password: "securePass1234",
			Name:     "Alice",
		}
		var loginResp dto.AuthResponse
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", registerReq, &loginResp, "")
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/auth/register: got status %d, want %d", status, http.StatusOK)
		}

		// Registration must persist identity changes in Git, not merely return a
		// successful response after logging a failed database commit.
		cmd := exec.CommandContext(t.Context(), "git", "log", "-1", "--format=%s")
		cmd.Dir = env.dataDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("read registration commit: %v\n%s", err, out)
		}
		if strings.TrimSpace(string(out)) != "POST /api/mddb/v1/auth/register" {
			t.Fatalf("registration commit = %s", out)
		}
		cmd = exec.CommandContext(t.Context(), "git", "show", "HEAD:db/users.jsonl")
		cmd.Dir = env.dataDir
		out, err = cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("read committed users: %v\n%s", err, out)
		}
		if !bytes.Contains(out, []byte("alice@example.com")) {
			t.Fatalf("registered user missing from Git: %s", out)
		}

		if loginResp.Token == "" {
			t.Fatal("Register should return a token")
		}
		if loginResp.User.Email != "alice@example.com" {
			t.Errorf("User email: got %q, want %q", loginResp.User.Email, "alice@example.com")
		}
		if loginResp.User.Name != "Alice" {
			t.Errorf("User name: got %q, want %q", loginResp.User.Name, "Alice")
		}

		token := loginResp.Token

		// Get current user (authenticated)
		var meResp dto.UserResponse
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/auth/me", nil, &meResp, token)
		if status != http.StatusOK {
			t.Fatalf("GET /api/mddb/v1/auth/me: got status %d, want %d", status, http.StatusOK)
		}

		if meResp.Email != "alice@example.com" {
			t.Errorf("Me email: got %q, want %q", meResp.Email, "alice@example.com")
		}

		// Login with the same credentials
		loginReq := dto.LoginRequest{
			Email:    "alice@example.com",
			Password: "securePass1234",
		}
		var loginResp2 dto.AuthResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/login", loginReq, &loginResp2, "")
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/auth/login: got status %d, want %d", status, http.StatusOK)
		}

		if loginResp2.Token == "" {
			t.Fatal("Login should return a token")
		}

		// Login with wrong password should fail
		loginReq.Password = "wrongpassword"
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/login", loginReq, nil, "")
		if status != http.StatusUnauthorized {
			t.Errorf("Login with wrong password: got status %d, want %d", status, http.StatusUnauthorized)
		}
	})

	t.Run("AuthMiddleware", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Request without token should be unauthorized
		status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/auth/me", nil, nil, "")
		if status != http.StatusUnauthorized {
			t.Errorf("GET /api/mddb/v1/auth/me without token: got status %d, want %d", status, http.StatusUnauthorized)
		}

		// Request with invalid token should be unauthorized
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/auth/me", nil, nil, "invalid-token")
		if status != http.StatusUnauthorized {
			t.Errorf("GET /api/mddb/v1/auth/me with invalid token: got status %d, want %d", status, http.StatusUnauthorized)
		}
	})

	t.Run("OrganizationWorkflow", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Register user first
		registerReq := dto.RegisterRequest{
			Email:    "bob@example.com",
			Password: "Pass1234",
			Name:     "Bob",
		}
		var loginResp dto.AuthResponse
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", registerReq, &loginResp, "")
		if status != http.StatusOK {
			t.Fatalf("Register: got status %d", status)
		}
		token := loginResp.Token

		// Create organization
		createOrgReq := dto.CreateOrganizationRequest{
			Name: "Bob's Organization",
		}
		var orgResp dto.OrganizationResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", createOrgReq, &orgResp, token)
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/organizations: got status %d, want %d", status, http.StatusOK)
		}

		if orgResp.Name != "Bob's Organization" {
			t.Errorf("Org name: got %q, want %q", orgResp.Name, "Bob's Organization")
		}
		if orgResp.ID.IsZero() {
			t.Fatal("Org should have an ID")
		}

		orgID := orgResp.ID

		// Get organization settings
		var getOrgResp dto.OrganizationResponse
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+orgID.String(), nil, &getOrgResp, token)
		if status != http.StatusOK {
			t.Fatalf("GET /api/mddb/v1/organizations/%s: got status %d", orgID, status)
		}

		if getOrgResp.Name != "Bob's Organization" {
			t.Errorf("Get org name: got %q, want %q", getOrgResp.Name, "Bob's Organization")
		}
	})

	t.Run("PageWorkflow", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Setup: register user and create org
		registerReq := dto.RegisterRequest{
			Email:    "charlie@example.com",
			Password: "Pass1234",
			Name:     "Charlie",
		}
		var loginResp dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", registerReq, &loginResp, "")
		token := loginResp.Token

		var orgResp dto.OrganizationResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Charlie's Organization"}, &orgResp, token)
		orgID := orgResp.ID

		// Create a workspace
		var wsResp dto.WorkspaceResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+orgID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "My Workspace"}, &wsResp, token)
		wsID := wsResp.ID

		if wsID.IsZero() {
			t.Fatal("Workspace creation should return a workspace ID")
		}

		// Create a top-level page (parent_id=0 means top-level, no root node).
		createPageReq := dto.CreatePageRequest{
			Title:   "My First Page",
			Content: "",
		}
		var createPageResp dto.CreatePageResponse
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0/page/create", createPageReq, &createPageResp, token)
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/workspaces/%s/nodes/0/page/create: got status %d", wsID, status)
		}

		// Top-level page should have a non-zero ID.
		page1ID := createPageResp.ID
		if page1ID.IsZero() {
			t.Fatal("Top-level page should have a non-zero ID")
		}

		// Create another top-level page.
		createPage2Req := dto.CreatePageRequest{
			Title:   "Second Page",
			Content: "Some content",
		}
		var createPage2Resp dto.CreatePageResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0/page/create", createPage2Req, &createPage2Resp, token)
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/workspaces/%s/nodes/0/page/create (page2): got status %d", wsID, status)
		}

		// Second page should also have a non-zero ID.
		nodeID := createPage2Resp.ID
		if nodeID.IsZero() {
			t.Fatal("Second page should have a non-zero ID")
		}

		// Get node 0 should return 404 (no root node exists).
		var notFoundResp dto.NodeResponse
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0", nil, &notFoundResp, token)
		if status != http.StatusNotFound {
			t.Fatalf("GET /api/mddb/v1/workspaces/%s/nodes/0: got status %d, want 404", wsID, status)
		}

		// Get single node should work.
		var getNodeResp dto.NodeResponse
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+page1ID.String(), nil, &getNodeResp, token)
		if status != http.StatusOK {
			t.Fatalf("GET /api/mddb/v1/workspaces/%s/nodes/%s: got status %d", wsID, page1ID, status)
		}

		if getNodeResp.Title != "My First Page" {
			t.Errorf("Get node title: got %q, want %q", getNodeResp.Title, "My First Page")
		}

		// Update page
		updatePageReq := dto.UpdatePageRequest{
			ExpectedRevision: pageRevisionHTTP(t, env, token, wsID, nodeID),
			Title:            "Updated Title",
			Content:          "# Updated Content\n\nThis page has been updated.",
		}
		var updateResp dto.UpdatePageResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+nodeID.String()+"/page", updatePageReq, &updateResp, token)
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/workspaces/%s/nodes/%s/page: got status %d", wsID, nodeID, status)
		}

		if updateResp.Node.ID != nodeID {
			t.Errorf("Updated page ID: got %v, want %v", updateResp.Node.ID, nodeID)
		}

		// Verify update by getting the node again
		var getNodeResp2 dto.NodeResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+nodeID.String(), nil, &getNodeResp2, token)

		if getNodeResp2.Title != "Updated Title" {
			t.Errorf("Updated node title: got %q, want %q", getNodeResp2.Title, "Updated Title")
		}

		// Delete node
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+nodeID.String()+"/delete", nil, nil, token)
		if status != http.StatusOK {
			t.Fatalf("POST /api/mddb/v1/workspaces/%s/nodes/%s/delete: got status %d", wsID, nodeID, status)
		}

		// Verify node is deleted
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+nodeID.String(), nil, nil, token)
		if status != http.StatusNotFound {
			t.Errorf("Get deleted node: got status %d, want %d", status, http.StatusNotFound)
		}
	})

	t.Run("PageHierarchy", func(t *testing.T) {
		// Tests navigation and child page creation in the no-root workspace model.
		t.Parallel()
		env := setupTestEnv(t)

		// Setup: register user, create org and workspace
		var loginResp dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "hierarchy@example.com", Password: "Pass1234", Name: "Hierarchy Test",
		}, &loginResp, "")
		token := loginResp.Token

		var orgResp dto.OrganizationResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
			Name: "Hierarchy Org",
		}, &orgResp, token)

		var wsResp dto.WorkspaceResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+orgResp.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
			Name: "Hierarchy Workspace",
		}, &wsResp, token)
		wsID := wsResp.ID

		// 1. List children of 0 (top-level nodes) - should be empty initially
		var emptyChildren dto.ListNodeChildrenResponse
		status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0/children", nil, &emptyChildren, token)
		if status != http.StatusOK {
			t.Fatalf("GET /nodes/0/children: got status %d", status)
		}
		if len(emptyChildren.Nodes) != 0 {
			t.Errorf("expected 0 top-level nodes initially, got %d", len(emptyChildren.Nodes))
		}

		// 2. Create a top-level page (parent=0)
		var topLevelResp dto.CreatePageResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0/page/create", dto.CreatePageRequest{
			Title: "Top Level Page",
		}, &topLevelResp, token)
		if status != http.StatusOK {
			t.Fatalf("POST create top-level page: got status %d", status)
		}
		topLevelID := topLevelResp.ID
		if topLevelID.IsZero() {
			t.Fatal("top-level page should have non-zero ID")
		}

		// 3. List children of 0 - should now have 1 top-level node
		var topLevelChildren dto.ListNodeChildrenResponse
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0/children", nil, &topLevelChildren, token)
		if status != http.StatusOK {
			t.Fatalf("GET /nodes/0/children: got status %d", status)
		}
		if len(topLevelChildren.Nodes) != 1 {
			t.Fatalf("expected 1 top-level node, got %d", len(topLevelChildren.Nodes))
		}
		if topLevelChildren.Nodes[0].ID != topLevelID {
			t.Errorf("expected top-level node ID %s, got %s", topLevelID, topLevelChildren.Nodes[0].ID)
		}
		if topLevelChildren.Nodes[0].Title != "Top Level Page" {
			t.Errorf("expected title 'Top Level Page', got %q", topLevelChildren.Nodes[0].Title)
		}

		// 4. Create a child page under the top-level page
		var childResp dto.CreatePageResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+topLevelID.String()+"/page/create", dto.CreatePageRequest{
			Title:   "Child Page",
			Content: "This is a child page",
		}, &childResp, token)
		if status != http.StatusOK {
			t.Fatalf("POST create child page: got status %d", status)
		}
		childID := childResp.ID
		if childID.IsZero() {
			t.Fatal("child page should have non-zero ID")
		}

		// 5. List children of top-level page - should have 1 child
		var childChildren dto.ListNodeChildrenResponse
		status = env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+topLevelID.String()+"/children", nil, &childChildren, token)
		if status != http.StatusOK {
			t.Fatalf("GET /nodes/%s/children: got status %d", topLevelID, status)
		}
		if len(childChildren.Nodes) != 1 {
			t.Fatalf("expected 1 child node, got %d", len(childChildren.Nodes))
		}
		if childChildren.Nodes[0].ID != childID {
			t.Errorf("expected child node ID %s, got %s", childID, childChildren.Nodes[0].ID)
		}

		// 6. Create a grandchild page under the child
		var grandchildResp dto.CreatePageResponse
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+childID.String()+"/page/create", dto.CreatePageRequest{
			Title:   "Grandchild Page",
			Content: "This is a grandchild page",
		}, &grandchildResp, token)
		if status != http.StatusOK {
			t.Fatalf("POST create grandchild page: got status %d", status)
		}
		grandchildID := grandchildResp.ID

		// 7. Navigate: read each node and verify parent relationships
		var topLevelNode dto.NodeResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+topLevelID.String(), nil, &topLevelNode, token)
		if !topLevelNode.ParentID.IsZero() {
			t.Errorf("top-level node parent should be 0, got %s", topLevelNode.ParentID)
		}

		var childNode dto.NodeResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+childID.String(), nil, &childNode, token)
		if childNode.ParentID != topLevelID {
			t.Errorf("child node parent should be %s, got %s", topLevelID, childNode.ParentID)
		}

		var grandchildNode dto.NodeResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+grandchildID.String(), nil, &grandchildNode, token)
		if grandchildNode.ParentID != childID {
			t.Errorf("grandchild node parent should be %s, got %s", childID, grandchildNode.ParentID)
		}

		// 8. Verify top-level still has only 1 node (child creation doesn't affect top-level list)
		var finalTopLevel dto.ListNodeChildrenResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/0/children", nil, &finalTopLevel, token)
		if len(finalTopLevel.Nodes) != 1 {
			t.Errorf("expected 1 top-level node after hierarchy creation, got %d", len(finalTopLevel.Nodes))
		}

		// 9. List children of grandchild - should be empty (leaf node)
		var grandchildChildren dto.ListNodeChildrenResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+grandchildID.String()+"/children", nil, &grandchildChildren, token)
		if len(grandchildChildren.Nodes) != 0 {
			t.Errorf("expected grandchild to have 0 children (leaf), got %d", len(grandchildChildren.Nodes))
		}
	})

	t.Run("ForbiddenAccess", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Register two users
		var daveLogin dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "dave@example.com", Password: "Pass1234", Name: "Dave",
		}, &daveLogin, "")
		daveToken := daveLogin.Token

		var eveLogin dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "eve@example.com", Password: "Pass1234", Name: "Eve",
		}, &eveLogin, "")
		eveToken := eveLogin.Token

		// Dave creates an organization
		var orgResp dto.OrganizationResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
			Name: "Dave's Organization",
		}, &orgResp, daveToken)
		orgID := orgResp.ID

		// Dave creates a workspace
		var wsResp dto.WorkspaceResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+orgID.String()+"/workspaces", dto.CreateWorkspaceRequest{
			Name: "Dave's Workspace",
		}, &wsResp, daveToken)
		daveWSID := wsResp.ID

		// Eve tries to access Dave's workspace - should be forbidden
		status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+daveWSID.String()+"/nodes/0", nil, nil, eveToken)
		if status != http.StatusForbidden {
			t.Errorf("Eve accessing Dave's workspace: got status %d, want %d", status, http.StatusForbidden)
		}

		// Eve tries to create a page in Dave's workspace - should be forbidden
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+daveWSID.String()+"/nodes/0/page/create", dto.CreatePageRequest{
			Title: "Sneaky Page",
		}, nil, eveToken)
		if status != http.StatusForbidden {
			t.Errorf("Eve creating page in Dave's workspace: got status %d, want %d", status, http.StatusForbidden)
		}
	})

	t.Run("ValidationErrors", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Register with empty email
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "", Password: "Pass1234", Name: "Test",
		}, nil, "")
		if status != http.StatusBadRequest {
			t.Errorf("Register with empty email: got status %d, want %d", status, http.StatusBadRequest)
		}

		// Register with empty name
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "valid@example.com", Password: "Pass1234", Name: "",
		}, nil, "")
		if status != http.StatusBadRequest {
			t.Errorf("Register with empty name: got status %d, want %d", status, http.StatusBadRequest)
		}

		// Register with empty password
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "valid@example.com", Password: "", Name: "Test",
		}, nil, "")
		if status != http.StatusBadRequest {
			t.Errorf("Register with empty password: got status %d, want %d", status, http.StatusBadRequest)
		}
	})

	t.Run("DuplicateUser", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// Register user first time
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "duplicate@example.com", Password: "Pass1234", Name: "First",
		}, nil, "")
		if status != http.StatusOK {
			t.Fatalf("First registration: got status %d", status)
		}

		// Register user second time with same email - should fail
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "duplicate@example.com", Password: "Pass4567", Name: "Second",
		}, nil, "")
		if status != http.StatusConflict {
			t.Errorf("Duplicate registration: got status %d, want %d", status, http.StatusConflict)
		}
	})

	t.Run("WorkspaceCreationEnforcement", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)

		// 1. Register owner
		var ownerLogin dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "owner@example.com", Password: "Pass1234", Name: "Owner",
		}, &ownerLogin, "")
		ownerToken := ownerLogin.Token

		// 2. Create organization
		var orgResp dto.OrganizationResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
			Name: "Enforced Org",
		}, &orgResp, ownerToken)
		orgID := orgResp.ID

		// 3. Register member
		var memberLogin dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "member@example.com", Password: "Pass1234", Name: "Member",
		}, &memberLogin, "")
		memberToken := memberLogin.Token

		// 4. Invite member to organization with 'member' role
		inviteReq := dto.CreateOrgInvitationRequest{
			Email: "member@example.com",
			Role:  dto.OrgRoleMember,
		}
		status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+orgID.String()+"/invitations", inviteReq, nil, ownerToken)
		if status != http.StatusOK {
			t.Fatalf("Owner inviting member: got status %d, want %d", status, http.StatusOK)
		}

		// 5. Member accepts invitation (need to list invitations first to get token)
		// Since we don't have a direct way to get the token without email integration,
		// we'll fetch invitations as the owner to simulate the member finding it?
		// Actually, ListOrgInvitations is for the org.
		var invitesResp dto.ListOrgInvitationsResponse
		env.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+orgID.String()+"/invitations", nil, &invitesResp, ownerToken)
		if len(invitesResp.Invitations) == 0 {
			t.Fatal("No invitation found")
		}
		// The API response doesn't include the secret token for security.
		// We have to cheat and look it up in the database or use the direct service if possible.
		// BUT: Since we are in an integration test with `testEnv`, we can use `orgInvService`.
		var inviteToken string
		for inv := range env.orgInvService.IterByOrg(orgID) {
			if inv.Email == "member@example.com" {
				inviteToken = inv.Token
				break
			}
		}
		if inviteToken == "" {
			t.Fatal("Invitation token not found")
		}

		// Independently verified ownership is required before accepting the grant.
		if _, err := env.userService.Modify(memberLogin.User.ID, func(u *identityv1.User) error { u.EmailVerified = true; return nil }); err != nil {
			t.Fatal(err)
		}
		acceptBody := dto.AcceptInvitationRequest{Token: inviteToken}

		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/org/accept", acceptBody, nil, memberToken)
		if status != http.StatusOK {
			t.Fatalf("Member accepting invitation: got status %d, want %d", status, http.StatusOK)
		}

		// 6. Member attempts to create workspace
		createWSReq := dto.CreateWorkspaceRequest{
			Name: "Unauthorized Workspace",
		}
		status = env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+orgID.String()+"/workspaces", createWSReq, nil, memberToken)

		// 7. Expect 403 Forbidden
		if status != http.StatusForbidden {
			t.Errorf("Member creating workspace: got status %d, want %d", status, http.StatusForbidden)
		}
	})

	t.Run("OAuthLink", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)
		var auth dto.AuthResponse
		env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
			Email: "link@example.com", Password: "securePass1234", Name: "Link",
		}, &auth, "")

		link := func(token string) (int, []*http.Cookie, []byte) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+"/api/mddb/v1/auth/oauth/link", strings.NewReader(`{"provider":"github"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			if err2 := resp.Body.Close(); err == nil {
				err = err2
			}
			if err != nil {
				t.Fatal(err)
			}
			return resp.StatusCode, resp.Cookies(), body
		}

		if status, cookies, _ := link(""); status != http.StatusUnauthorized || len(cookies) != 0 {
			t.Errorf("unauthenticated link: status %d, cookies %v", status, cookies)
		}

		status, cookies, body := link(auth.Token)
		if status != http.StatusOK {
			t.Fatalf("link: status %d; body %s", status, body)
		}
		var out dto.LinkOAuthAccountResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(out.RedirectURL)
		if err != nil {
			t.Fatal(err)
		}
		state := u.Query().Get("state")
		if u.Host != "github.com" || !strings.HasPrefix(state, "link:"+auth.User.ID.String()+":github:") {
			t.Errorf("redirect_url = %q", out.RedirectURL)
		}
		if len(cookies) != 1 || cookies[0].Path != "/auth" || !strings.HasPrefix(cookies[0].Value, state+".") {
			t.Errorf("cookies = %v, want the signed state %q", cookies, state)
		}
	})

	// The OAuth navigations live outside /api/ and must reach their handlers,
	// not the SPA fallback.
	t.Run("OAuthNavigation", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		// get returns the status, Location, and cookies of the unfollowed response.
		get := func(path string) (int, string, []*http.Cookie) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, env.server.URL+path, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			return resp.StatusCode, resp.Header.Get("Location"), resp.Cookies()
		}

		status, loc, cookies := get("/auth/github/start?next=" + url.QueryEscape("/device?user_code=ABCD"))
		if status != http.StatusTemporaryRedirect {
			t.Fatalf("start: status %d", status)
		}
		u, err := url.Parse(loc)
		if err != nil {
			t.Fatal(err)
		}
		if u.Host != "github.com" || u.Query().Get("redirect_uri") != "http://localhost:8080/auth/github/callback" {
			t.Errorf("start: Location = %q", loc)
		}
		if len(cookies) != 1 || cookies[0].Path != "/auth" {
			t.Errorf("start: cookies = %v", cookies)
		}

		if status, loc, _ = get("/auth/github/callback?code=c&state=unknown"); status != http.StatusSeeOther || !strings.HasPrefix(loc, "/login?") {
			t.Errorf("callback without state cookie: status %d, Location %q", status, loc)
		}
	})
}

func pageRevisionHTTP(t *testing.T, env *testEnv, token string, wsID, id ksid.ID) string {
	var node dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+wsID.String()+"/nodes/"+id.String(), nil, &node, token); status != http.StatusOK {
		t.Fatalf("read baseline: %d", status)
	}
	return node.Revision
}
