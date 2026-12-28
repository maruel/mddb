// Tests the HTTP server through its router: request policies, live settings, SDK routes, quotas, invitations, roles, conditional writes, events, and history; benchmarks uploads.

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage/content"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"
	"golang.org/x/crypto/bcrypt"

	"github.com/gomodedev/gomode/httpserver/geoip"
	"github.com/gomodedev/gomode/mcp"
	"github.com/maruel/mddb/backend/internal/server/bandwidth"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/sse"
	"github.com/maruel/mddb/backend/internal/storage"
)

func TestRouter(t *testing.T) {
	t.Parallel()

	t.Run("ServeHTTP", func(t *testing.T) {
		t.Parallel()

		t.Run("session metadata", func(t *testing.T) {
			t.Parallel()

			for _, tc := range []struct {
				name, peer, forwarded, ip, country string
				geo                                bool
			}{
				{name: "trusted proxy", peer: "192.0.2.1:1234", forwarded: "100.101.102.103", ip: "100.101.102.103", country: "tailscale", geo: true},
				{name: "untrusted peer", peer: "127.0.0.1:1234", forwarded: "100.101.102.103", ip: "127.0.0.1", country: "local", geo: true},
				{name: "unknown country allowed", peer: "192.0.2.1:1234", forwarded: "8.8.8.8", ip: "8.8.8.8", geo: true},
				{name: "optional geo disabled", peer: "192.0.2.1:1234", forwarded: "100.101.102.103", ip: "100.101.102.103"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()

					env := setupTestEnv(t)
					cfg := &Config{
						ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}),
						BaseURL:        "https://configured.example.com",
						TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
					}
					if tc.geo {
						// A CIDR-only checker exercises enrichment without a country DB.
						checker, err := geoip.NewChecker(t.Context(), testlog.New(t), "0.0.0.0/0,::/0", "", "")
						if err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { _ = checker.Close() })
						cfg.IPGeo = checker
					}
					router := NewRouter(testlog.New(t), env.services, cfg)
					req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://other.example.com/api/mddb/v1/auth/register", strings.NewReader(`{"email":"metadata@example.com","password":"password123","name":"Metadata"}`))
					req.RemoteAddr = tc.peer
					req.Header.Set("X-Forwarded-For", tc.forwarded)
					req.Header.Set("User-Agent", "test-browser")
					w := httptest.NewRecorder()
					router.ServeHTTP(w, req)
					if w.Code != http.StatusOK {
						t.Fatalf("register: %d %s", w.Code, w.Body.String())
					}
					var auth dto.AuthResponse
					if err := json.Unmarshal(w.Body.Bytes(), &auth); err != nil {
						t.Fatal(err)
					}
					session, err := env.services.Session.Get(auth.User.SessionID)
					if err != nil {
						t.Fatal(err)
					}
					if session.IPAddress != tc.ip || session.CountryCode != tc.country || session.DeviceInfo != "test-browser" {
						t.Fatalf("session metadata: ip=%q country=%q device=%q", session.IPAddress, session.CountryCode, session.DeviceInfo)
					}
				})
			}
		})
		t.Run("configured origin filtering", func(t *testing.T) {
			t.Parallel()

			request := func(t *testing.T, peer, forwarded string) (*httptest.ResponseRecorder, *testEnv) {
				env := setupTestEnv(t)
				geo := geoip.Config{AllowOrigins: []string{"local", "203.0.113.0/24"}}
				checker, err := geo.Open(t.Context(), testlog.New(t), "")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = checker.Close() })
				router := NewRouter(testlog.New(t), env.services, &Config{
					ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}),
					IPGeo:          checker,
					TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")},
				})
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/auth/register", strings.NewReader(`{"email":"filter@example.com","password":"password123","name":"Filter"}`))
				req.RemoteAddr = peer
				req.Header.Set("X-Forwarded-For", forwarded)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				return w, env
			}
			t.Run("valid", func(t *testing.T) {
				t.Parallel()

				for _, forwarded := range []string{"127.0.0.1", "203.0.113.5"} {
					t.Run(forwarded, func(t *testing.T) {
						t.Parallel()

						w, env := request(t, "192.0.2.1:1234", forwarded)
						if w.Code != http.StatusOK || env.services.User.Count() != 1 {
							t.Fatalf("registration: status=%d users=%d body=%s", w.Code, env.services.User.Count(), w.Body.String())
						}
					})
				}
			})
			t.Run("error", func(t *testing.T) {
				t.Parallel()

				for _, tc := range []struct{ name, peer, forwarded string }{
					{"unknown forwarded client", "192.0.2.1:1234", "8.8.8.8"},
					{"untrusted spoof", "198.51.100.1:1234", "127.0.0.1"},
				} {
					t.Run(tc.name, func(t *testing.T) {
						t.Parallel()

						w, env := request(t, tc.peer, tc.forwarded)
						if w.Code != http.StatusForbidden || env.services.User.Count() != 0 {
							t.Fatalf("blocked registration: status=%d users=%d", w.Code, env.services.User.Count())
						}
					})
				}
			})
		})
		t.Run("host and cross-origin policies", func(t *testing.T) {
			t.Parallel()

			env := setupTestEnv(t)
			cfg := &Config{
				ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}),
				BaseURL:        "https://configured.example.com",
			}
			router := NewRouter(testlog.New(t), env.services, cfg)
			for _, host := range []string{"first.example.com", "second.example.com"} {
				r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+host+"/api/mddb/v1/health", http.NoBody)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("host %s: %d", host, w.Code)
				}
			}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://first.example.com/api/mddb/v1/auth/register", strings.NewReader(`{"email":"cross@example.com","password":"password123","name":"Cross"}`))
			r.Header.Set("Origin", "https://attacker.example.com")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden || env.services.User.Count() != 0 {
				t.Fatalf("cross-site registration: %d, users=%d", w.Code, env.services.User.Count())
			}
		})
		t.Run("cancels bandwidth wait", func(t *testing.T) {
			t.Parallel()

			env := setupTestEnv(t)
			settings := &storagev1.ServerConfig{
				JWTSecret:  testJWTSecret,
				Quotas:     storage.DefaultServerQuotas(false),
				RateLimits: storage.DefaultRateLimits(),
			}
			settings.Quotas.MaxEgressBandwidthBps = 1
			cfg := &Config{ServerSettings: storage.NewServerSettings(settings)}
			synctest.Test(t, func(t *testing.T) {
				router := NewRouter(testlog.New(t), env.services, cfg)
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				w := httptest.NewRecorder()
				done := make(chan struct{})
				t.Cleanup(func() { <-done })
				go func() {
					router.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/mddb/v1/health", nil))
					close(done)
				}()
				synctest.Wait()
				select {
				case <-done:
					t.Fatal("response did not wait for bandwidth")
				default:
				}
				cancel()
				synctest.Wait()
				select {
				case <-done:
					if w.Body.Len() != 0 {
						t.Fatalf("canceled response wrote %q", w.Body.String())
					}
				default:
					t.Error("request stayed blocked after cancellation")
				}
			})
		})
	})

	t.Run("published settings reach authenticated handlers", func(t *testing.T) {
		t.Parallel()
		env := setupTestEnv(t)
		var login dto.AuthResponse
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "admin@example.com", Password: "Pass1234", Name: "Admin"}, &login, ""); status != http.StatusOK {
			t.Fatalf("register admin: %d", status)
		}
		var current dto.ServerConfigResponse
		if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/server/config", nil, &current, login.Token); status != http.StatusOK {
			t.Fatalf("read settings: %d", status)
		}
		data, err := json.Marshal(current.Quotas)
		if err != nil {
			t.Fatal(err)
		}
		var quotas dto.QuotasConfigUpdate
		if err := json.Unmarshal(data, &quotas); err != nil {
			t.Fatal(err)
		}
		quotas.MaxUsers = 1
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/server/config", dto.UpdateServerConfigRequest{Quotas: &quotas}, nil, login.Token); status != http.StatusOK {
			t.Fatalf("update settings: %d", status)
		}
		if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "member@example.com", Password: "Pass1234", Name: "Member"}, nil, ""); status != http.StatusTooManyRequests {
			t.Fatalf("registration ignored the published user quota: %d", status)
		}
	})
	t.Run("auth tier limits login without owning a worker", func(t *testing.T) {
		t.Parallel()

		env := setupTestEnv(t)
		cfg := &Config{ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{
			JWTSecret:  testJWTSecret,
			Quotas:     storage.DefaultServerQuotas(false),
			RateLimits: storage.DefaultRateLimits(),
		})}
		// The bubble cannot complete if the router leaves a goroutine running.
		synctest.Test(t, func(t *testing.T) {
			r := NewRouter(testlog.New(t), env.services, cfg)
			for i := range 5 {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/auth/login", strings.NewReader("{}")))
				if w.Code != http.StatusBadRequest {
					t.Fatalf("login status = %d", w.Code)
				}
				if got, want := w.Header().Get("X-Ratelimit-Remaining"), strconv.Itoa(4-i); got != want {
					t.Errorf("login %d X-RateLimit-Remaining = %q, want %q", i+1, got, want)
				}
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/auth/login", strings.NewReader("{}")))
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("login status after the burst = %d", w.Code)
			}
			if got := w.Header().Get("Retry-After"); got != "12" {
				t.Errorf("Retry-After = %q, want the 12 s until the next of 5 tokens per minute", got)
			}
		})
	})
	t.Run("auth navigations go through rate tiers", func(t *testing.T) {
		t.Parallel()

		env := setupTestEnv(t)
		limits := storage.DefaultRateLimits()
		// The auth tier's burst is its whole minute, 2; the read tier's is a sixth of its minute, 4.
		limits.AuthRatePerMin, limits.ReadUnauthRatePerMin = 2, 24
		cfg := &Config{
			ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: limits}),
			OAuth:          OAuthConfig{GitHubClientID: "client", GitHubClientSecret: "secret"},
		}
		synctest.Test(t, func(t *testing.T) {
			r := NewRouter(testlog.New(t), env.services, cfg)
			// Each case comes from its own client IP, as the auth-tier routes share one bucket per IP.
			// served prefixes the Location of a served request; rejected is that of a rate-limited one.
			for i, tc := range []struct {
				path             string
				burst            int
				served, rejected string
			}{
				{"/auth/github/start?next=%2Fdevice%3Fuser_code%3DABCD", 4, "https://github.com/", "/device?error=RATE_LIMITED&user_code=ABCD"},
				{"/auth/github/callback?code=c&state=unknown", 2, "/login?error=EXPIRED", "/login?error=RATE_LIMITED"},
				{"/api/mddb/v1/auth/email/verify?token=guess", 2, "/verify-email?error=NOT_IMPLEMENTED", "/verify-email?error=RATE_LIMITED"},
			} {
				get := func() *httptest.ResponseRecorder {
					req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.path, http.NoBody)
					req.RemoteAddr = "192.0.2." + strconv.Itoa(10+i) + ":1234"
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					return w
				}
				for n := range tc.burst {
					w := get()
					if loc := w.Header().Get("Location"); w.Code < 300 || w.Code > 399 || !strings.HasPrefix(loc, tc.served) {
						t.Fatalf("%s request %d: status %d, Location %q, want served", tc.path, n+1, w.Code, loc)
					}
				}
				w := get()
				if loc := w.Header().Get("Location"); w.Code < 300 || w.Code > 399 || loc != tc.rejected {
					t.Fatalf("%s request %d: status %d, Location %q, want %q", tc.path, tc.burst+1, w.Code, loc, tc.rejected)
				}
				if got := w.Header().Get("Retry-After"); got == "" {
					t.Errorf("%s has no Retry-After", tc.path)
				}
				if got := w.Header().Get("X-Ratelimit-Remaining"); got != "0" {
					t.Errorf("%s X-RateLimit-Remaining = %q, want 0", tc.path, got)
				}
			}
		})
	})
}

func TestBandwidthWriter(t *testing.T) {
	t.Parallel()

	t.Run("Write", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			w := httptest.NewRecorder()
			rw := &bandwidthWriter{ResponseWriter: w, ctx: t.Context(), bandwidthLimiter: bandwidth.NewLimiter(8)}
			start := time.Now()
			for _, b := range []string{"12345678", "abcd"} {
				if _, err := rw.Write([]byte(b)); err != nil {
					t.Fatal(err)
				}
			}
			if got := time.Since(start); got != 500*time.Millisecond {
				t.Fatalf("bandwidth wait = %s, want 500ms", got)
			}
			if got := w.Body.String(); got != "12345678abcd" {
				t.Fatalf("body = %q", got)
			}
		})
		t.Run("canceled", func(t *testing.T) {
			t.Parallel()

			for _, limit := range []int64{0, 8} {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				w := httptest.NewRecorder()
				rw := &bandwidthWriter{ResponseWriter: w, ctx: ctx, bandwidthLimiter: bandwidth.NewLimiter(limit)}
				n, err := rw.Write([]byte("abcd"))
				if n != 0 || !errors.Is(err, context.Canceled) || w.Body.Len() != 0 {
					t.Fatalf("limit %d: write = %d, %v; body = %q", limit, n, err, w.Body.String())
				}
			}
		})
		t.Run("deadline", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
				t.Cleanup(cancel)
				w := httptest.NewRecorder()
				rw := &bandwidthWriter{ResponseWriter: w, ctx: ctx, bandwidthLimiter: bandwidth.NewLimiter(8)}
				start := time.Now()
				n, err := rw.Write([]byte("1234567890123456"))
				if n != 0 || !errors.Is(err, context.DeadlineExceeded) || w.Body.Len() != 0 {
					t.Fatalf("write = %d, %v; body = %q", n, err, w.Body.String())
				}
				if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
					t.Fatalf("deadline returned after %s", elapsed)
				}
			})
		})
	})
}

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
// It fails the test on error, so it must run on the test goroutine; use tryJSON elsewhere.
func (e *testEnv) doJSON(t testing.TB, method, path string, body, response any, token string) int {
	status, err := e.tryJSON(t.Context(), method, path, body, response, token)
	if err != nil {
		t.Fatal(err)
	}
	return status
}

// tryJSON performs an HTTP request, decodes the JSON response, and returns the status code.
// Body is always read and closed before returning.
func (e *testEnv) tryJSON(ctx context.Context, method, path string, body, response any, token string) (int, error) {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.server.URL+path, bodyReader)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.server.Client().Do(req)
	if err != nil {
		return 0, err
	}
	data, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, fmt.Errorf("read response: %w", err)
	}
	if response != nil && len(data) > 0 {
		if err := json.Unmarshal(data, response); err != nil {
			return 0, fmt.Errorf("unmarshal response: %w\nBody: %s", err, data)
		}
	}
	return resp.StatusCode, nil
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

// countEnv is a test server whose global admin can change server limits.
type countEnv struct {
	*testEnv

	admin string
}

// setupCountEnv starts a server with unlimited request rates, so that only
// count limits refuse requests.
func setupCountEnv(t *testing.T) *countEnv {
	e := &countEnv{testEnv: setupTestEnv(t)}
	e.admin = e.token(t, e.user(t, "admin@example.com"))
	e.setServerQuotas(t, func(*dto.QuotasConfigUpdate) {})
	return e
}

// user creates an account directly; the first one is the global admin.
func (e *countEnv) user(t *testing.T, email string) *identityv1.User {
	u, err := e.userService.Create(email, "password123", email, 0)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// token issues a session for u.
func (e *countEnv) token(t *testing.T, u *identityv1.User) string {
	token, _, err := (&handlers.Config{ServerSettings: e.config.ServerSettings}).IssueToken(e.services.Session, u, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// setServerQuotas applies edit to the published server limits and disables
// request rate limits.
func (e *countEnv) setServerQuotas(t *testing.T, edit func(*dto.QuotasConfigUpdate)) {
	var current dto.ServerConfigResponse
	if status := e.doJSON(t, http.MethodGet, "/api/mddb/v1/server/config", nil, &current, e.admin); status != http.StatusOK {
		t.Fatalf("read settings: %d", status)
	}
	data, err := json.Marshal(current.Quotas)
	if err != nil {
		t.Fatal(err)
	}
	var quotas dto.QuotasConfigUpdate
	if err := json.Unmarshal(data, &quotas); err != nil {
		t.Fatal(err)
	}
	edit(&quotas)
	if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/server/config", dto.UpdateServerConfigRequest{Quotas: &quotas, RateLimits: &dto.RateLimitsConfigUpdate{}}, nil, e.admin); status != http.StatusOK {
		t.Fatalf("update settings: %d", status)
	}
}

// org creates an organization owned by owner, then applies edit to its quotas.
func (e *countEnv) org(t *testing.T, owner *identityv1.User, edit func(*identityv1.OrganizationQuotas)) *identityv1.Organization {
	org, err := e.orgService.Create(t.Context(), "Org", owner.Email, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.orgMemService.Create(owner.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
		t.Fatal(err)
	}
	if org, err = e.orgService.Modify(org.ID, func(o *identityv1.Organization) error { edit(&o.Quotas); return nil }); err != nil {
		t.Fatal(err)
	}
	return org
}

// refusedCount fails unless a response is the 429 QUOTA_EXCEEDED that names
// resource and limit.
func refusedCount(t *testing.T, what string, status int, failure *dto.ErrorResponse, resource identity.QuotaResource, limit int) {
	if status != http.StatusTooManyRequests || failure.Error.Code != dto.ErrorCodeQuotaExceeded || failure.Details["resource"] != string(resource) || failure.Details["limit"] != float64(limit) {
		t.Fatalf("%s: %d %+v, want the %s quota of %d", what, status, failure, resource, limit)
	}
}

// inviteToken returns the secret of a copied invitation link.
func inviteToken(t *testing.T, link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Query().Get("token") == "" {
		t.Fatalf("invalid invitation link %q: %v", link, err)
	}
	return u.Query().Get("token")
}

func TestCountQuotas(t *testing.T) {
	t.Parallel()
	t.Run("registration over the user limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		limit := e.userService.Count()
		e.setServerQuotas(t, func(q *dto.QuotasConfigUpdate) { q.MaxUsers = limit })
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "new@example.com", Password: "password123", Name: "New"}, &failure, "")
		refusedCount(t, "registration", status, &failure, identity.QuotaResourceUsers, limit)
	})
	t.Run("organization creation over the server limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		e.org(t, e.user(t, "owner@example.com"), func(*identityv1.OrganizationQuotas) {})
		limit := e.orgService.Count()
		e.setServerQuotas(t, func(q *dto.QuotasConfigUpdate) { q.MaxOrganizations = limit })
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "New"}, &failure, e.token(t, e.user(t, "new@example.com")))
		refusedCount(t, "organization", status, &failure, identity.QuotaResourceOrganizations, limit)
	})
	t.Run("a creator at their organization limit keeps no organization", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		shared := e.org(t, e.user(t, "owner@example.com"), func(*identityv1.OrganizationQuotas) {})
		u := e.user(t, "member@example.com")
		if _, err := e.userService.Modify(u.ID, func(u *identityv1.User) error { u.Quotas.MaxOrganizations = 1; return nil }); err != nil {
			t.Fatal(err)
		}
		if _, err := e.orgMemService.Create(u.ID, shared.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		before := e.orgService.Count()
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "New"}, &failure, e.token(t, u))
		refusedCount(t, "organization", status, &failure, identity.QuotaResourceOrganizationsPerUser, 1)
		if e.orgService.Count() != before {
			t.Fatal("refused creation kept its organization")
		}
	})
	t.Run("workspace creation over the organization limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxWorkspacesPerOrg = 1 })
		if _, err := e.wsService.Create(t.Context(), org.ID, "First", 0); err != nil {
			t.Fatal(err)
		}
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "New"}, &failure, e.token(t, owner))
		refusedCount(t, "workspace", status, &failure, identity.QuotaResourceWorkspacesPerOrg, 1)
	})
	t.Run("workspace creation over the server limit", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		if _, err := e.wsService.Create(t.Context(), org.ID, "First", 0); err != nil {
			t.Fatal(err)
		}
		limit := e.wsService.Count()
		e.setServerQuotas(t, func(q *dto.QuotasConfigUpdate) { q.MaxWorkspaces = limit })
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "New"}, &failure, e.token(t, owner))
		refusedCount(t, "workspace", status, &failure, identity.QuotaResourceWorkspaces, limit)
	})
	t.Run("hosted import refuses a full organization before contacting Notion", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxWorkspacesPerOrg = 1 })
		if _, err := e.wsService.Create(t.Context(), org.ID, "Existing", 0); err != nil {
			t.Fatal(err)
		}
		var failure dto.ErrorResponse
		// The token is invalid; contacting Notion would report it instead.
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/notion/import", dto.NotionImportRequest{NotionToken: "invalid"}, &failure, e.token(t, owner)); status != http.StatusTooManyRequests ||
			failure.Details["resource"] != string(identity.QuotaResourceWorkspacesPerOrg) {
			t.Fatalf("import into a full organization: %d %+v", status, failure)
		}
		if e.wsService.CountByOrg(org.ID) != 1 {
			t.Fatal("refused import created a workspace")
		}
	})
	t.Run("an invitation claim waits for a released seat", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, member, recipient, other := e.user(t, "owner@example.com"), e.user(t, "member@example.com"), e.user(t, "recipient@example.com"), e.user(t, "other@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerOrg = 2 })
		if _, err := e.orgMemService.Create(member.ID, org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		var inv dto.OrgInvitationResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleMember}, &inv, ownerToken); status != http.StatusOK {
			t.Fatalf("create invitation: %d", status)
		}
		accept := dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}
		recipientToken := e.token(t, recipient)
		var failure dto.ErrorResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/org/accept", accept, &failure, recipientToken); status != http.StatusTooManyRequests ||
			failure.Details["resource"] != string(identity.QuotaResourceMembersPerOrg) {
			t.Fatalf("claim of a full organization: %d %+v", status, failure)
		}
		// The persisted claim keeps the link for the claimant.
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/org/accept", accept, nil, e.token(t, other)); status != http.StatusConflict {
			t.Fatalf("another account reused the claim: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/remove", dto.RemoveOrgMemberRequest{UserID: member.ID}, nil, ownerToken); status != http.StatusOK {
			t.Fatalf("remove member: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/org/accept", accept, nil, recipientToken); status != http.StatusOK {
			t.Fatalf("claim after a released seat: %d", status)
		}
	})
	t.Run("an invitation claim over the workspace seat limit keeps its organization grant", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner := e.user(t, "owner@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(q *identityv1.OrganizationQuotas) { q.MaxMembersPerWorkspace = 1 })
		ws, err := e.wsService.Create(t.Context(), org.ID, "Shared", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.wsMemService.Create(owner.ID, ws.ID, identityv1.WSRoleAdmin); err != nil {
			t.Fatal(err)
		}
		var inv dto.WSInvitationResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/invitations", dto.CreateWSInvitationRequest{Role: dto.WSRoleViewer}, &inv, ownerToken); status != http.StatusOK {
			t.Fatalf("create invitation: %d", status)
		}
		var failure dto.ErrorResponse
		status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}, &failure, e.token(t, e.user(t, "recipient@example.com")))
		refusedCount(t, "claim", status, &failure, identity.QuotaResourceMembersPerWorkspace, 1)
		if failure.Details["organization_membership_present"] != true || failure.Details["workspace_membership_present"] != false {
			t.Fatalf("claim hid its partial grant: %+v", failure)
		}
	})
}

func TestInvitationEmailOwnership(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"org", "ws"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			e := setupTestEnv(t)
			register := func(email string) dto.AuthResponse {
				var out dto.AuthResponse
				if got := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: email, Password: "password123", Name: email}, &out, ""); got != http.StatusOK {
					t.Fatalf("register: %d", got)
				}
				return out
			}
			owner := register("owner@example.com")
			recipient := register("recipient@example.com")
			org, err := e.orgService.Create(t.Context(), "Organization", "owner@example.com", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.orgMemService.Create(owner.User.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
				t.Fatal(err)
			}
			ws, err := e.wsService.Create(t.Context(), org.ID, "Workspace", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.wsMemService.Create(owner.User.ID, ws.ID, identityv1.WSRoleAdmin); err != nil {
				t.Fatal(err)
			}
			notifications, err := identity.NewNotificationService(filepath.Join(t.TempDir(), "notifications.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			e.services.Notification = notifications
			var token string
			if kind == "org" {
				if got := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/invitations", dto.CreateOrgInvitationRequest{Email: recipient.User.Email, Role: dto.OrgRoleMember}, nil, owner.Token); got != http.StatusOK {
					t.Fatalf("invite: %d", got)
				}
				for inv := range e.orgInvService.IterByOrg(org.ID) {
					token = inv.Token
				}
			} else {
				if got := e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/invitations", dto.CreateWSInvitationRequest{Email: recipient.User.Email, Role: dto.WSRoleEditor}, nil, owner.Token); got != http.StatusOK {
					t.Fatalf("invite: %d", got)
				}
				for inv := range e.wsInvService.IterByWorkspace(ws.ID) {
					token = inv.Token
				}
			}
			if token == "" {
				t.Fatal("missing invitation")
			}
			if got := notifications.CountByUser(recipient.User.ID); got != 0 {
				t.Fatalf("unverified account received %d invitation notifications", got)
			}
			path := "/api/mddb/v1/auth/invitations/" + kind + "/accept"
			body := dto.AcceptInvitationRequest{Token: token}
			before := e.services.Session.CountActive()
			for _, tc := range []struct {
				name, auth string
				status     int
			}{
				{"token alone", "", http.StatusUnauthorized},
				{"inviter reads own link", owner.Token, http.StatusForbidden},
				{"unverified squatter", recipient.Token, http.StatusForbidden},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if got := e.doJSON(t, http.MethodPost, path, body, nil, tc.auth); got != tc.status {
						t.Fatalf("accept: %d, want %d", got, tc.status)
					}
					if got := e.services.Session.CountActive(); got != before {
						t.Fatalf("accept created a session: %d -> %d", before, got)
					}
					if _, err := e.orgMemService.Get(recipient.User.ID, org.ID); err == nil {
						t.Fatal("unproven recipient gained organization membership")
					}
					if _, err := e.wsMemService.Get(recipient.User.ID, ws.ID); err == nil {
						t.Fatal("unproven recipient gained workspace membership")
					}
				})
			}
			if _, err := e.userService.Modify(owner.User.ID, func(u *identityv1.User) error { u.EmailVerified = true; return nil }); err != nil {
				t.Fatal(err)
			}
			if got := e.doJSON(t, http.MethodPost, path, body, nil, owner.Token); got != http.StatusForbidden {
				t.Fatalf("verified wrong recipient: %d", got)
			}
			// Independent email/provider proof is modeled at the user service boundary.
			if _, err := e.userService.Modify(recipient.User.ID, func(u *identityv1.User) error { u.EmailVerified = true; return nil }); err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			if got := e.doJSON(t, http.MethodPost, path, body, &out, recipient.Token); got != http.StatusOK {
				t.Fatalf("verified recipient: %d", got)
			}
			if out["id"] != recipient.User.ID.String() {
				t.Fatalf("response user: %v", out)
			}
			if _, ok := out["token"]; ok {
				t.Fatal("invitation issued credential")
			}
			if got := e.services.Session.CountActive(); got != before {
				t.Fatalf("accept created session: %d -> %d", before, got)
			}
			if _, err := e.orgMemService.Get(recipient.User.ID, org.ID); err != nil {
				t.Fatal("missing accepted org membership", err)
			}
			if kind == "ws" {
				if _, err := e.wsMemService.Get(recipient.User.ID, ws.ID); err != nil {
					t.Fatal("missing accepted workspace membership", err)
				}
			}
		})
	}
}

func TestBearerInvitationLinks(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"org", "ws"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := setupTestEnv(t)
			register := func(address string) dto.AuthResponse {
				var out dto.AuthResponse
				if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: address, Password: "password123", Name: address}, &out, ""); status != http.StatusOK {
					t.Fatalf("register: %d", status)
				}
				return out
			}
			owner := register("owner@example.com")
			recipient := register("recipient@example.com")
			other := register("other@example.com")
			org, err := e.orgService.Create(t.Context(), "Shared organization", "owner@example.com", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.orgMemService.Create(owner.User.ID, org.ID, identityv1.OrgRoleOwner); err != nil {
				t.Fatal(err)
			}
			ws, err := e.wsService.Create(t.Context(), org.ID, "Shared workspace", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.wsMemService.Create(owner.User.ID, ws.ID, identityv1.WSRoleAdmin); err != nil {
				t.Fatal(err)
			}
			// create returns a link granting the lowest role, or a higher one. The
			// workspace recipient joins from outside as a guest, so editor is the
			// highest role it can accept.
			create := func(higher bool) (string, ksid.ID) {
				var link string
				var id ksid.ID
				if kind == "org" {
					role := dto.OrgRoleMember
					if higher {
						role = dto.OrgRoleAdmin
					}
					var out dto.OrgInvitationResponse
					if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/invitations", dto.CreateOrgInvitationRequest{Role: role}, &out, owner.Token); status != http.StatusOK {
						t.Fatalf("create org link: %d", status)
					}
					link, id = out.InviteURL, out.ID
				} else {
					role := dto.WSRoleViewer
					if higher {
						role = dto.WSRoleEditor
					}
					var out dto.WSInvitationResponse
					if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/invitations", dto.CreateWSInvitationRequest{Role: role}, &out, owner.Token); status != http.StatusOK {
						t.Fatalf("create workspace link: %d", status)
					}
					link, id = out.InviteURL, out.ID
				}
				u, err := url.Parse(link)
				if err != nil || u.Host == "" || u.Path != "/accept-invitation/"+kind || u.Query().Get("token") == "" {
					t.Fatalf("invalid copied link: %q (%v)", link, err)
				}
				return u.Query().Get("token"), id
			}
			token, _ := create(false)
			sessions := e.services.Session.CountActive()
			var preview map[string]any
			if status := e.doJSON(t, http.MethodGet, "/api/mddb/v1/auth/invitations/"+kind+"?token="+token, nil, &preview, ""); status != http.StatusOK {
				t.Fatalf("preview: %d", status)
			}
			if preview["email"] != "" || preview["organization_id"] != org.ID.String() {
				t.Fatalf("incorrect grant metadata: %v", preview)
			}
			if _, err := e.orgMemService.Get(recipient.User.ID, org.ID); err == nil {
				t.Fatal("preview created membership")
			}
			acceptPath := "/api/mddb/v1/auth/invitations/" + kind + "/accept"
			if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, nil, ""); status != http.StatusUnauthorized {
				t.Fatalf("anonymous claim: %d", status)
			}
			if kind == "ws" {
				// An actual membership-file write failure must expose the already
				// published organization grant, not imply complete rejection.
				membershipPath := filepath.Join(e.dataDir, "db", "ws_memberships.jsonl")
				backup := membershipPath + ".saved"
				if err := os.Rename(membershipPath, backup); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(membershipPath, 0o700); err != nil {
					t.Fatal(err)
				}
				var writeFailure dto.ErrorResponse
				if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, &writeFailure, recipient.Token); status != http.StatusInternalServerError {
					t.Fatalf("failed membership persistence: %d", status)
				}
				if writeFailure.Details["organization_membership_present"] != true || writeFailure.Details["workspace_membership_present"] != false || writeFailure.Details["retryable"] != true || writeFailure.Details["persistence_uncertain"] != true {
					t.Fatalf("hidden partial write: %+v", writeFailure)
				}
				if err := os.Remove(membershipPath); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(backup, membershipPath); err != nil {
					t.Fatal(err)
				}
				// Reload the persisted claim before retry: a different account must
				// remain excluded even when the membership write never completed.
				restarted, err := identity.NewWorkspaceInvitationService(filepath.Join(e.dataDir, "db", "ws_invitations.jsonl"), nil)
				if err != nil {
					t.Fatal(err)
				}
				e.services.WSInvitation = restarted
				e.wsInvService = restarted
				memberships, err := identity.NewOrganizationMembershipService(filepath.Join(e.dataDir, "db", "org_memberships.jsonl"), e.userService, e.orgService, nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := memberships.Get(recipient.User.ID, org.ID); err != nil {
					t.Fatalf("organization grant not durable: %v", err)
				}

				// Fail after the organization membership persists. The claimant must stay
				// bound across the partial workspace grant and its retry.
				if _, err := e.orgService.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 1; return nil }); err != nil {
					t.Fatal(err)
				}
				var failure dto.ErrorResponse
				if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, &failure, recipient.Token); status != http.StatusTooManyRequests || failure.Error.Code != dto.ErrorCodeQuotaExceeded {
					t.Fatalf("partial grant: %d %+v", status, failure)
				}
				if failure.Details["resource"] != string(identity.QuotaResourceMembersPerWorkspace) || failure.Details["limit"] != float64(1) ||
					failure.Details["organization_id"] != org.ID.String() || failure.Details["workspace_id"] != ws.ID.String() || failure.Details["organization_membership_present"] != true || failure.Details["workspace_membership_present"] != false || failure.Details["retryable"] != true || failure.Details["persistence_uncertain"] != false {
					t.Fatalf("partial publication not reported: %+v", failure)
				}
				if _, err := e.orgMemService.Get(recipient.User.ID, org.ID); err != nil {
					t.Fatal("partial organization membership was not retained")
				}
				if _, err := e.wsMemService.Get(recipient.User.ID, ws.ID); err == nil {
					t.Fatal("workspace quota was bypassed")
				}
				if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, nil, other.Token); status != http.StatusConflict {
					t.Fatalf("other claimant reused partial grant: %d", status)
				}
				if _, err := e.orgService.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 10; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, nil, recipient.Token); status != http.StatusOK {
				t.Fatalf("bearer acceptance: %d", status)
			}
			if current, err := e.userService.Get(recipient.User.ID); err != nil || current.EmailVerified {
				t.Fatal("invitation verified an unproven address")
			}
			if e.services.Session.CountActive() != sessions {
				t.Fatal("invitation minted a session")
			}
			if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, nil, other.Token); status == http.StatusOK {
				t.Fatal("bearer link was reusable by another account")
			}
			// A fresh invitation does not change a pre-existing membership's role.
			token, _ = create(true)
			if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, nil, recipient.Token); status != http.StatusOK {
				t.Fatalf("existing member acceptance: %d", status)
			}
			if kind == "org" {
				m, err := e.orgMemService.Get(recipient.User.ID, org.ID)
				if err != nil || m.Role != identityv1.OrgRoleMember {
					t.Fatal("invitation changed an existing organization role")
				}
			} else {
				m, err := e.wsMemService.Get(recipient.User.ID, ws.ID)
				if err != nil || m.Role != identityv1.WSRoleViewer {
					t.Fatal("invitation changed an existing workspace role")
				}
				var members dto.ListWorkspaceMembersResponse
				if status := e.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/members", nil, &members, recipient.Token); status != http.StatusOK {
					t.Fatalf("workspace-scoped members: %d", status)
				}
				found := false
				for _, member := range members.Members {
					if member.ID == recipient.User.ID {
						found = true
						if member.Role != dto.WSRoleViewer {
							t.Fatalf("listed workspace role: %s", member.Role)
						}
					}
				}
				if !found {
					t.Fatal("recipient absent from workspace member list")
				}
			}
			token, id := create(false)
			var revokePath string
			if kind == "org" {
				revokePath = "/api/mddb/v1/organizations/" + org.ID.String() + "/invitations/" + id.String() + "/delete"
			} else {
				revokePath = "/api/mddb/v1/workspaces/" + ws.ID.String() + "/invitations/" + id.String() + "/delete"
			}
			if status := e.doJSON(t, http.MethodPost, revokePath, nil, nil, other.Token); status != http.StatusForbidden {
				t.Fatalf("foreign revocation: %d", status)
			}
			if status := e.doJSON(t, http.MethodPost, revokePath, nil, nil, owner.Token); status != http.StatusOK {
				t.Fatalf("revoke link: %d", status)
			}
			if status := e.doJSON(t, http.MethodGet, "/api/mddb/v1/auth/invitations/"+kind+"?token="+token, nil, nil, ""); status != http.StatusNotFound {
				t.Fatalf("revoked preview: %d", status)
			}
			if status := e.doJSON(t, http.MethodPost, acceptPath, dto.AcceptInvitationRequest{Token: token}, nil, other.Token); status != http.StatusNotFound {
				t.Fatalf("revoked claim: %d", status)
			}
		})
	}
}

func TestMembershipRoles(t *testing.T) {
	t.Parallel()
	t.Run("a role change does not add a member", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, outsider := e.user(t, "owner@example.com"), e.user(t, "outsider@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		var ws dto.WorkspaceResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "W"}, &ws, ownerToken); status != http.StatusOK {
			t.Fatalf("create workspace: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: outsider.ID, Role: dto.OrgRoleMember}, nil, ownerToken); status != http.StatusNotFound {
			t.Fatalf("organization role for an outsider: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/users/role", dto.UpdateWSMemberRoleRequest{UserID: outsider.ID, Role: dto.WSRoleEditor}, nil, ownerToken); status != http.StatusNotFound {
			t.Fatalf("workspace role for an outsider: %d", status)
		}
		if _, err := e.orgMemService.Get(outsider.ID, org.ID); err == nil {
			t.Fatal("organization role change added a member")
		}
		if _, err := e.wsMemService.Get(outsider.ID, ws.ID); err == nil {
			t.Fatal("workspace role change added a member")
		}
	})
	t.Run("the last owner keeps the role", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, other := e.user(t, "owner@example.com"), e.user(t, "other@example.com")
		ownerToken := e.token(t, owner)
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		if _, err := e.orgMemService.Create(other.ID, org.ID, identityv1.OrgRoleAdmin); err != nil {
			t.Fatal(err)
		}
		demote := dto.UpdateOrgMemberRoleRequest{UserID: owner.ID, Role: dto.OrgRoleAdmin}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", demote, nil, ownerToken); status != http.StatusForbidden {
			t.Fatalf("demotion of the last owner: %d", status)
		}
		promote := dto.UpdateOrgMemberRoleRequest{UserID: other.ID, Role: dto.OrgRoleOwner}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", promote, nil, ownerToken); status != http.StatusOK {
			t.Fatalf("promotion to owner: %d", status)
		}
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/users/role", demote, nil, ownerToken); status != http.StatusOK {
			t.Fatalf("demotion of one of two owners: %d", status)
		}
	})
	t.Run("only an owner grants or changes the owner role", func(t *testing.T) {
		t.Parallel()
		e := setupCountEnv(t)
		owner, admin := e.user(t, "owner@example.com"), e.user(t, "orgadmin@example.com")
		org := e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
		if _, err := e.orgMemService.Create(admin.ID, org.ID, identityv1.OrgRoleAdmin); err != nil {
			t.Fatal(err)
		}
		adminToken := e.token(t, admin)
		base := "/api/mddb/v1/organizations/" + org.ID.String()
		for _, c := range []struct {
			name, path string
			body       any
		}{
			{"raise itself", "/users/role", dto.UpdateOrgMemberRoleRequest{UserID: admin.ID, Role: dto.OrgRoleOwner}},
			{"demote the owner", "/users/role", dto.UpdateOrgMemberRoleRequest{UserID: owner.ID, Role: dto.OrgRoleMember}},
			{"remove the owner", "/users/remove", dto.RemoveOrgMemberRequest{UserID: owner.ID}},
			{"invite an owner", "/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleOwner}},
		} {
			if status := e.doJSON(t, http.MethodPost, base+c.path, c.body, nil, adminToken); status != http.StatusForbidden {
				t.Errorf("an administrator could %s: %d", c.name, status)
			}
		}
		if m, err := e.orgMemService.Get(owner.ID, org.ID); err != nil || m.Role != identityv1.OrgRoleOwner {
			t.Fatalf("owner membership changed: %+v %v", m, err)
		}
		if status := e.doJSON(t, http.MethodPost, base+"/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleOwner}, nil, e.token(t, owner)); status != http.StatusOK {
			t.Fatalf("owner invitation by an owner: %d", status)
		}
	})
	t.Run("a workspace invitation makes an outsider a guest", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws, dto.WSRoleAdmin, g.ownerToken), nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("outsider accepted an administrator invitation: %d", status)
		}
		if _, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err == nil {
			t.Fatal("refused invitation added a membership")
		}
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, g.ownerToken, g.outsiderToken)
		if m, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err != nil || m.Role != identityv1.OrgRoleGuest {
			t.Fatalf("outsider membership: %+v %v", m, err)
		}
		// A guest sees its workspace, not the organization.
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+g.ws.String()+"/members", nil, nil, g.outsiderToken); status != http.StatusOK {
			t.Fatalf("guest reads its workspace: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String(), nil, nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("guest reads the organization: %d", status)
		}
		var org dto.OrganizationResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String(), nil, &org, g.ownerToken); status != http.StatusOK || org.MemberCount != 1 || org.GuestCount != 1 {
			t.Fatalf("organization counts: %d %d members %d guests", status, org.MemberCount, org.GuestCount)
		}
		var users dto.ListUsersResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/users", nil, &users, g.ownerToken); status != http.StatusOK || len(users.Users) != 2 {
			t.Fatalf("list organization members: %d %d", status, len(users.Users))
		}
		for _, u := range users.Users {
			if want := map[bool]dto.OrganizationRole{true: dto.OrgRoleGuest, false: dto.OrgRoleOwner}[u.ID == g.outsider.ID]; u.OrgRole != want {
				t.Errorf("%s organization role = %q, want %q", u.Email, u.OrgRole, want)
			}
		}
		var members dto.ListWorkspaceMembersResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/workspaces/"+g.ws.String()+"/members", nil, &members, g.ownerToken); status != http.StatusOK {
			t.Fatalf("list members: %d", status)
		}
		for _, m := range members.Members {
			if m.Guest != (m.ID == g.outsider.ID) {
				t.Errorf("member %s guest = %t", m.Email, m.Guest)
			}
		}
		// An existing guest gains no administrator role by invitation or role change.
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws2, dto.WSRoleAdmin, g.ownerToken), nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("guest accepted an administrator invitation: %d", status)
		}
		promote := dto.UpdateWSMemberRoleRequest{UserID: g.outsider.ID, Role: dto.WSRoleAdmin}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+g.ws.String()+"/users/role", promote, nil, g.ownerToken); status != http.StatusForbidden {
			t.Fatalf("guest made workspace administrator: %d", status)
		}
		// Once a member, the same person can administer the workspace and
		// cannot return to guest while it does.
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: g.outsider.ID, Role: dto.OrgRoleMember}, nil, g.ownerToken); status != http.StatusOK {
			t.Fatalf("guest promoted to member: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+g.ws.String()+"/users/role", promote, nil, g.ownerToken); status != http.StatusOK {
			t.Fatalf("member made workspace administrator: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/users/role", dto.UpdateOrgMemberRoleRequest{UserID: g.outsider.ID, Role: dto.OrgRoleGuest}, nil, g.ownerToken); status != http.StatusForbidden {
			t.Fatalf("workspace administrator made guest: %d", status)
		}
	})
	t.Run("guest seats bound outsiders", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		if _, err := g.e.orgService.Modify(g.org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxGuestsPerOrg = 0; return nil }); err != nil {
			t.Fatal(err)
		}
		var failure dto.ErrorResponse
		status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws, dto.WSRoleViewer, g.ownerToken), &failure, g.outsiderToken)
		refusedCount(t, "guest in an organization without guest seats", status, &failure, identity.QuotaResourceGuestsPerOrg, 0)
	})
	t.Run("an organization can reserve guest invitations to its administrators", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		insider := g.e.user(t, "insider@example.com")
		insiderToken := g.e.token(t, insider)
		if _, err := g.e.orgMemService.Create(insider.ID, g.org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		g.e.joinWorkspace(t, g.ws, dto.WSRoleAdmin, g.ownerToken, insiderToken)
		var org dto.OrganizationResponse
		if status := g.e.doJSON(t, http.MethodGet, "/api/mddb/v1/organizations/"+g.org.ID.String(), nil, &org, g.ownerToken); status != http.StatusOK {
			t.Fatalf("get organization: %d", status)
		}
		org.Settings.GuestInvitesByOrgAdminsOnly = true
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/settings", dto.UpdateOrgPreferencesRequest{Settings: &org.Settings}, nil, g.ownerToken); status != http.StatusOK {
			t.Fatalf("restrict guest invitations: %d", status)
		}
		fromInsider := g.e.wsInvite(t, g.ws, dto.WSRoleEditor, insiderToken)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", fromInsider, nil, g.outsiderToken); status != http.StatusForbidden {
			t.Fatalf("workspace administrator brought in a guest: %d", status)
		}
		// An existing guest is still an outsider: the workspace administrator
		// cannot add it to another workspace either.
		guest := g.e.user(t, "guest@example.com")
		guestToken := g.e.token(t, guest)
		g.e.joinWorkspace(t, g.ws2, dto.WSRoleViewer, g.ownerToken, guestToken)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", g.e.wsInvite(t, g.ws, dto.WSRoleEditor, insiderToken), nil, guestToken); status != http.StatusForbidden {
			t.Fatalf("workspace administrator added a guest to another workspace: %d", status)
		}
		// The policy limits guests only: a member still joins through the
		// workspace administrator's invitation.
		member := g.e.user(t, "member@example.com")
		if _, err := g.e.orgMemService.Create(member.ID, g.org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, insiderToken, g.e.token(t, member))
		other := g.e.user(t, "other@example.com")
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, g.ownerToken, g.e.token(t, other))
	})
	t.Run("an organization invitation makes a guest a member", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		g.e.joinWorkspace(t, g.ws, dto.WSRoleViewer, g.ownerToken, g.outsiderToken)
		var inv dto.OrgInvitationResponse
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/invitations", dto.CreateOrgInvitationRequest{Role: dto.OrgRoleMember}, &inv, g.ownerToken); status != http.StatusOK {
			t.Fatalf("create invitation: %d", status)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/org/accept", dto.AcceptInvitationRequest{Token: inviteToken(t, inv.InviteURL)}, nil, g.outsiderToken); status != http.StatusOK {
			t.Fatalf("accept: %d", status)
		}
		if m, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err != nil || m.Role != identityv1.OrgRoleMember {
			t.Fatalf("membership after the organization invitation: %+v %v", m, err)
		}
	})
	t.Run("organization administrators learn that a guest joined a workspace", func(t *testing.T) {
		t.Parallel()
		g := newGuestFixture(t)
		notifications, err := identity.NewNotificationService(filepath.Join(t.TempDir(), "notifications.jsonl"), nil)
		if err != nil {
			t.Fatal(err)
		}
		g.e.services.Notification = notifications
		admin, member := g.e.user(t, "orgadmin@example.com"), g.e.user(t, "member@example.com")
		if _, err := g.e.orgMemService.Create(admin.ID, g.org.ID, identityv1.OrgRoleAdmin); err != nil {
			t.Fatal(err)
		}
		if _, err := g.e.orgMemService.Create(member.ID, g.org.ID, identityv1.OrgRoleMember); err != nil {
			t.Fatal(err)
		}
		// joined returns the titles of the join notifications a user received.
		joined := func(u ksid.ID) []string {
			var titles []string
			for _, n := range notifications.ListByUser(u, 0, 0, false) {
				if n.Type == identityv1.NotifMemberJoined {
					titles = append(titles, n.Title)
				}
			}
			return titles
		}
		// A member joining reaches only the workspace's administrators.
		g.e.joinWorkspace(t, g.ws, dto.WSRoleEditor, g.ownerToken, g.e.token(t, member))
		if got := joined(admin.ID); len(got) != 0 {
			t.Fatalf("organization administrator notified of a member: %q", got)
		}
		// A guest refused on the workspace limit keeps its guest membership;
		// the retry that completes the grant reports the join.
		if _, err := g.e.orgService.Modify(g.org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 2; return nil }); err != nil {
			t.Fatal(err)
		}
		accept := g.e.wsInvite(t, g.ws, dto.WSRoleViewer, g.ownerToken)
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", accept, nil, g.outsiderToken); status != http.StatusTooManyRequests {
			t.Fatalf("guest over the workspace limit: %d", status)
		}
		if _, err := g.e.orgMemService.Get(g.outsider.ID, g.org.ID); err != nil {
			t.Fatalf("partial grant lost its guest membership: %v", err)
		}
		if _, err := g.e.orgService.Modify(g.org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxMembersPerWorkspace = 10; return nil }); err != nil {
			t.Fatal(err)
		}
		if status := g.e.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/invitations/ws/accept", accept, nil, g.outsiderToken); status != http.StatusOK {
			t.Fatalf("retry: %d", status)
		}
		// The owner administers the workspace explicitly and the organization
		// administrator implicitly; each hears once.
		want := g.outsider.Name + " joined W as a guest"
		if got := joined(admin.ID); len(got) != 1 || got[0] != want {
			t.Errorf("organization administrator join notifications: %q, want one %q", got, want)
		}
		if got := joined(g.owner.ID); len(got) != 2 || got[0] != want {
			t.Errorf("owner join notifications: %q, want %q, then the member's", got, want)
		}
		if got := joined(member.ID); len(got) != 0 {
			t.Errorf("organization member notified: %q", got)
		}
	})
}

// guestFixture is an organization owner with two workspaces and an account
// outside the organization.
type guestFixture struct {
	e                         *countEnv
	org                       *identityv1.Organization
	ws, ws2                   ksid.ID
	ownerToken, outsiderToken string
	owner, outsider           *identityv1.User
}

func newGuestFixture(t *testing.T) *guestFixture {
	e := setupCountEnv(t)
	owner := e.user(t, "owner@example.com")
	g := &guestFixture{e: e, ownerToken: e.token(t, owner), owner: owner, outsider: e.user(t, "outsider@example.com")}
	g.outsiderToken = e.token(t, g.outsider)
	g.org = e.org(t, owner, func(*identityv1.OrganizationQuotas) {})
	for _, id := range []*ksid.ID{&g.ws, &g.ws2} {
		var ws dto.WorkspaceResponse
		if status := e.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+g.org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "W"}, &ws, g.ownerToken); status != http.StatusOK {
			t.Fatalf("create workspace: %d", status)
		}
		*id = ws.ID
	}
	return g
}

func TestTableRevisionPreventsStaleSchemaReplacement(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, wsID := setupGoModeWorkspace(t, env, "table-revision@example.com")
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var table dto.CreateTableUnderParentResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Original"}, &table, token); status != http.StatusOK {
		t.Fatal(status)
	}
	path := base + table.ID.String()
	var original dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, path, nil, &original, token); status != http.StatusOK || original.SchemaRevision == "" {
		t.Fatalf("get table: status %d, revision %q", status, original.SchemaRevision)
	}
	var view dto.CreateViewResponse
	if status := env.doJSON(t, http.MethodPost, path+"/views/create", dto.CreateViewRequest{Name: "Concurrent", Type: "table"}, &view, token); status != http.StatusOK {
		t.Fatal(status)
	}
	change := dto.UpdateTableRequest{Title: "Changed", Properties: []dto.Property{{Name: "key", Type: "text"}}, ExpectedTitle: original.Title, ExpectedSchemaRevision: original.SchemaRevision}
	var updated dto.UpdateTableResponse
	if status := env.doJSON(t, http.MethodPost, path+"/table", change, &updated, token); status != http.StatusOK || updated.Title != "Changed" || updated.SchemaRevision == original.SchemaRevision || len(updated.Views) != 1 || updated.Views[0].ID != view.View.ID {
		t.Fatalf("updated table: status %d, result %+v", status, updated)
	}
	var schema dto.GetTableSchemaResponse
	if status := env.doJSON(t, http.MethodGet, path+"/table", nil, &schema, token); status != http.StatusOK || schema.SchemaRevision != updated.SchemaRevision || len(schema.Views) != 1 || schema.Views[0].ID != view.View.ID {
		t.Fatalf("table schema: status %d, result %+v", status, schema)
	}
	change.ExpectedTitle = updated.Title
	if status := env.doJSON(t, http.MethodPost, path+"/table", change, nil, token); status != http.StatusConflict {
		t.Fatalf("stale schema: status %d", status)
	}
	change.ExpectedTitle = original.Title
	change.ExpectedSchemaRevision = updated.SchemaRevision
	if status := env.doJSON(t, http.MethodPost, path+"/table", change, nil, token); status != http.StatusConflict {
		t.Fatalf("stale title: status %d", status)
	}
}

//nolint:tparallel // Later statements of this test depend on its subtests having finished.
func TestRecordRevisionPreventsStaleReplacement(t *testing.T) {
	t.Parallel()
	t.Run("large integer returned revision survives read and immediate undo", func(t *testing.T) {
		env := setupTestEnv(t)
		token, wsID := setupGoModeWorkspace(t, env, "large-record-revision@example.com")
		base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
		var table dto.CreateTableUnderParentResponse
		if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Numbers", Properties: []dto.Property{{Name: "number", Type: "number"}}}, &table, token); status != http.StatusOK {
			t.Fatal(status)
		}
		path := base + table.ID.String()
		var node dto.NodeResponse
		if status := env.doJSON(t, http.MethodGet, path, nil, &node, token); status != http.StatusOK {
			t.Fatal(status)
		}
		var created dto.CreateRecordResponse
		if status := env.doJSON(t, http.MethodPost, path+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{"number": "1"}}, &created, token); status != http.StatusOK {
			t.Fatal(status)
		}
		recordPath := path + "/table/records/" + created.ID.String()
		var original dto.GetRecordResponse
		if status := env.doJSON(t, http.MethodGet, recordPath, nil, &original, token); status != http.StatusOK {
			t.Fatal(status)
		}
		var saved dto.UpdateRecordResponse
		change := dto.UpdateRecordRequest{Data: map[string]any{"number": "9007199254740993"}, ExpectedRevision: original.Revision, ExpectedSchemaRevision: node.SchemaRevision}
		if status := env.doJSON(t, http.MethodPost, recordPath, change, &saved, token); status != http.StatusOK {
			t.Fatal(status)
		}
		var read dto.GetRecordResponse
		if status := env.doJSON(t, http.MethodGet, recordPath, nil, &read, token); status != http.StatusOK || read.Revision != saved.Record.Revision {
			t.Fatalf("write revision unusable after read: status=%d returned=%q read=%q", status, saved.Record.Revision, read.Revision)
		}
		change.Data, change.ExpectedRevision = map[string]any{"number": "1"}, saved.Record.Revision
		if status := env.doJSON(t, http.MethodPost, recordPath, change, nil, token); status != http.StatusOK {
			t.Fatalf("immediate undo rejected: %d", status)
		}
	})
	env := setupTestEnv(t)
	token, wsID := setupGoModeWorkspace(t, env, "record-revision@example.com")
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var table dto.CreateTableUnderParentResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Table"}, &table, token); status != http.StatusOK {
		t.Fatal(status)
	}
	path := base + table.ID.String()
	var node dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, path, nil, &node, token); status != http.StatusOK || node.SchemaRevision == "" {
		t.Fatalf("get table: status %d, node %+v", status, node)
	}
	var created dto.CreateRecordResponse
	if status := env.doJSON(t, http.MethodPost, path+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{"key": "original"}}, &created, token); status != http.StatusOK {
		t.Fatal(status)
	}
	recordPath := path + "/table/records/" + created.ID.String()
	var original dto.GetRecordResponse
	if status := env.doJSON(t, http.MethodGet, recordPath, nil, &original, token); status != http.StatusOK || original.Revision == "" || created.Revision != original.Revision {
		t.Fatalf("get record: status %d, record %+v, created %+v", status, original, created)
	}
	if status := env.doJSON(t, http.MethodPost, path+"/views/create", dto.CreateViewRequest{Name: "Unrelated", Type: "table"}, nil, token); status != http.StatusOK {
		t.Fatal(status)
	}
	change := dto.UpdateRecordRequest{Data: map[string]any{"key": "first"}, ExpectedRevision: original.Revision, ExpectedSchemaRevision: node.SchemaRevision}
	var saved dto.UpdateRecordResponse
	if status := env.doJSON(t, http.MethodPost, recordPath, change, &saved, token); status != http.StatusOK || saved.Record.Revision == original.Revision {
		t.Fatalf("first write: status %d, record %+v", status, saved.Record)
	}
	change.Data = map[string]any{"key": "stale"}
	if status := env.doJSON(t, http.MethodPost, recordPath, change, nil, token); status != http.StatusConflict {
		t.Fatalf("stale write: status %d", status)
	}
	var current dto.GetRecordResponse
	if status := env.doJSON(t, http.MethodGet, recordPath, nil, &current, token); status != http.StatusOK || current.Data["key"] != "first" || current.Revision != saved.Record.Revision {
		t.Fatalf("current record: status %d, record %+v", status, current)
	}
	var updated dto.UpdateTableResponse
	tableChange := dto.UpdateTableRequest{Title: "Table", Properties: []dto.Property{{Name: "key", Type: "number"}}, ExpectedTitle: node.Title, ExpectedSchemaRevision: node.SchemaRevision}
	if status := env.doJSON(t, http.MethodPost, path+"/table", tableChange, &updated, token); status != http.StatusOK || updated.SchemaRevision == node.SchemaRevision {
		t.Fatalf("schema update: status %d, result %+v", status, updated)
	}
	change.ExpectedRevision = current.Revision
	if status := env.doJSON(t, http.MethodPost, recordPath, change, nil, token); status != http.StatusConflict {
		t.Fatalf("stale schema write: status %d", status)
	}
}

func TestRecordRevisionPreventsStaleDeletion(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, wsID := setupGoModeWorkspace(t, env, "record-delete-revision@example.com")
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var table dto.CreateTableUnderParentResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Table"}, &table, token); status != http.StatusOK {
		t.Fatal(status)
	}
	path := base + table.ID.String()
	var node dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, path, nil, &node, token); status != http.StatusOK {
		t.Fatal(status)
	}
	var created dto.CreateRecordResponse
	if status := env.doJSON(t, http.MethodPost, path+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{"key": "original"}}, &created, token); status != http.StatusOK {
		t.Fatal(status)
	}
	recordPath := path + "/table/records/" + created.ID.String()
	var original dto.GetRecordResponse
	if status := env.doJSON(t, http.MethodGet, recordPath, nil, &original, token); status != http.StatusOK || created.Revision != original.Revision {
		t.Fatalf("creation revision: %d, %+v, %+v", status, created, original)
	}
	var updated dto.UpdateRecordResponse
	change := dto.UpdateRecordRequest{Data: map[string]any{"key": "new"}, ExpectedRevision: original.Revision, ExpectedSchemaRevision: node.SchemaRevision}
	if status := env.doJSON(t, http.MethodPost, recordPath, change, &updated, token); status != http.StatusOK {
		t.Fatal(status)
	}
	if status := env.doJSON(t, http.MethodPost, recordPath+"/delete", dto.DeleteRecordRequest{ExpectedRevision: original.Revision}, nil, token); status != http.StatusConflict {
		t.Fatalf("stale delete: status %d", status)
	}
	var retained dto.GetRecordResponse
	if status := env.doJSON(t, http.MethodGet, recordPath, nil, &retained, token); status != http.StatusOK || retained.Revision != updated.Record.Revision {
		t.Fatalf("stale delete changed record: status %d, record %+v", status, retained)
	}
	if status := env.doJSON(t, http.MethodPost, recordPath+"/delete", dto.DeleteRecordRequest{ExpectedRevision: updated.Record.Revision}, nil, token); status != http.StatusOK {
		t.Fatalf("delete current record: status %d", status)
	}
}

func TestRecordRevisionAfterCoercion(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, wsID := setupGoModeWorkspace(t, env, "record-normalization@example.com")
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var table dto.CreateTableUnderParentResponse
	request := dto.CreateTableRequest{Title: "Table", Properties: []dto.Property{{Name: "amount", Type: "number"}}}
	if code := env.doJSON(t, http.MethodPost, base+"0/table/create", request, &table, token); code != http.StatusOK {
		t.Fatal(code)
	}
	path := base + table.ID.String()
	var node dto.NodeResponse
	if code := env.doJSON(t, http.MethodGet, path, nil, &node, token); code != http.StatusOK {
		t.Fatal(code)
	}
	var created dto.CreateRecordResponse
	if code := env.doJSON(t, http.MethodPost, path+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{"amount": "9007199254740993"}}, &created, token); code != http.StatusOK {
		t.Fatal(code)
	}
	recordPath := path + "/table/records/" + created.ID.String()
	var original dto.GetRecordResponse
	if code := env.doJSON(t, http.MethodGet, recordPath, nil, &original, token); code != http.StatusOK || created.Revision != original.Revision {
		t.Fatalf("created revision: %d, %+v, %+v", code, created, original)
	}
	var updated dto.UpdateRecordResponse
	change := dto.UpdateRecordRequest{Data: map[string]any{"amount": "9007199254740995"}, ExpectedRevision: original.Revision, ExpectedSchemaRevision: node.SchemaRevision}
	if code := env.doJSON(t, http.MethodPost, recordPath, change, &updated, token); code != http.StatusOK {
		t.Fatal(code)
	}
	var current dto.GetRecordResponse
	if code := env.doJSON(t, http.MethodGet, recordPath, nil, &current, token); code != http.StatusOK || updated.Record.Revision != current.Revision {
		t.Fatalf("updated revision: %d, %+v, %+v", code, updated.Record, current)
	}
}

func TestConcurrentRecordReplacements(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, wsID := setupGoModeWorkspace(t, env, "record-race@example.com")
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var table dto.CreateTableUnderParentResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Table"}, &table, token); status != http.StatusOK {
		t.Fatal(status)
	}
	path := base + table.ID.String()
	var node dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, path, nil, &node, token); status != http.StatusOK {
		t.Fatal(status)
	}
	var created dto.CreateRecordResponse
	if status := env.doJSON(t, http.MethodPost, path+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{"key": "original"}}, &created, token); status != http.StatusOK {
		t.Fatal(status)
	}
	recordPath := path + "/table/records/" + created.ID.String()
	var record dto.GetRecordResponse
	if status := env.doJSON(t, http.MethodGet, recordPath, nil, &record, token); status != http.StatusOK {
		t.Fatal(status)
	}
	results := make(chan int, 2)
	var workers sync.WaitGroup
	for _, value := range []string{"first", "second"} {
		workers.Go(func() {
			request := dto.UpdateRecordRequest{Data: map[string]any{"key": value}, ExpectedRevision: record.Revision, ExpectedSchemaRevision: node.SchemaRevision}
			status, err := env.tryJSON(t.Context(), http.MethodPost, recordPath, request, nil, token)
			if err != nil {
				t.Error(err)
			}
			results <- status
		})
	}
	workers.Wait()
	close(results)
	var statuses []int
	for status := range results {
		statuses = append(statuses, status)
	}
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{http.StatusOK, http.StatusConflict}) {
		t.Fatalf("concurrent writes: statuses %v", statuses)
	}
}

func TestWorkspaceInvalidationAspects(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	env.services.Broker = sse.NewBroker()
	token, wsID := setupGoModeWorkspace(t, env, "invalidation-aspects@example.com")
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var created dto.CreatePageResponse
	if code := env.doJSON(t, http.MethodPost, base+"0/page/create", dto.CreatePageRequest{Title: "Original", Content: "body"}, &created, token); code != http.StatusOK {
		t.Fatal(code)
	}
	all, stop := subscribeWorkspaceChanges(t, env.services.Broker, wsID, &sse.EventInterest{All: true})
	t.Cleanup(stop)
	catalog, stopCatalog := subscribeWorkspaceChanges(t, env.services.Broker, wsID, &sse.EventInterest{Catalog: true})
	t.Cleanup(stopCatalog)
	previous := pageRevisionHTTP(t, env, token, wsID, created.ID)
	var result dto.UpdatePageResponse
	for _, mutation := range []struct {
		title, body string
		catalog     bool
	}{
		{"Original", "changed body", false}, {"Renamed", "changed body", true},
	} {
		if code := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page", dto.UpdatePageRequest{Title: mutation.title, Content: mutation.body, ExpectedRevision: previous}, &result, token); code != http.StatusOK {
			t.Fatal(code)
		}
		event := <-all
		if event.ChangeID == "" || event.Revision != result.Node.Revision || !slices.Contains(event.Aspects, dto.EventAspectBody) {
			t.Fatalf("mutation event=%+v", event)
		}
		select {
		case event := <-catalog:
			if !mutation.catalog || !slices.Contains(event.Aspects, dto.EventAspectCatalog) {
				t.Fatalf("unexpected catalog effect=%+v", event)
			}
		default:
			if mutation.catalog {
				t.Fatal("rename failed to invalidate descriptor")
			}
		}
		previous = result.Node.Revision
		// An actual HTTP retry with identical canonical content is a source no-op.
		if code := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page", dto.UpdatePageRequest{Title: mutation.title, Content: mutation.body, ExpectedRevision: previous}, &result, token); code != http.StatusOK {
			t.Fatal(code)
		}
		select {
		case event := <-all:
			t.Fatalf("unchanged write published=%+v", event)
		default:
		}
	}
	if code := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page/frontmatter", dto.UpdatePageFrontmatterRequest{Icon: "icon"}, nil, token); code != http.StatusOK {
		t.Fatal(code)
	}
	event := <-all
	if !slices.Contains(event.Aspects, dto.EventAspectMetadata) || slices.Contains(event.Aspects, dto.EventAspectBody) || slices.Contains(event.Aspects, dto.EventAspectCatalog) {
		t.Fatalf("metadata effects=%+v", event)
	}
	if actual := pageRevisionHTTP(t, env, token, wsID, created.ID); actual != previous {
		t.Fatal("metadata changed canonical CAS")
	}
	// Table metadata on an existing page creates a hybrid. Removing one part
	// retains its resource; the remaining title determines descriptor effects.
	store, err := env.services.FileStore.GetWorkspaceStore(t.Context(), wsID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := env.services.User.GetByEmail("invalidation-aspects@example.com")
	if err != nil {
		t.Fatal(err)
	}
	hybrid := &content.Node{ID: created.ID, Title: "Table title"}
	if err := store.WriteTable(t.Context(), hybrid, true, handlers.GitAuthor(user)); err != nil {
		t.Fatal(err)
	}
	if code := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/table/delete", dto.DeleteTableRequest{}, nil, token); code != http.StatusOK {
		t.Fatal(code)
	}
	event = <-all
	if event.Type != dto.EventNodeUpdated || !slices.Contains(event.Aspects, dto.EventAspectSchema) || !slices.Contains(event.Aspects, dto.EventAspectCatalog) {
		t.Fatalf("hybrid retained effects=%+v", event)
	}
	if _, err := store.ReadNodeSummary(t.Context(), created.ID); err != nil {
		t.Fatal("hybrid resource withdrawn", err)
	}
}

func TestSDKRoutesMatchRouter(t *testing.T) {
	t.Parallel()

	file, err := parser.ParseFile(gotoken.NewFileSet(), "router.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// registered maps each wrapped endpoint to whether its handler is raw. A raw
	// handler, such as a stream or a multipart upload, may stay out of the SDK.
	registered := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Handle" {
			return true
		}
		wrapper, ok := call.Args[1].(*ast.CallExpr)
		if !ok {
			return true
		}
		name, ok := wrapper.Fun.(*ast.Ident)
		if !ok || !strings.HasPrefix(strings.ToLower(name.Name), "wrap") {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.STRING {
			return true
		}
		pattern, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Errorf("invalid route pattern %s: %v", lit.Value, err)
			return true
		}
		if !strings.HasPrefix(pattern, "GET ") && !strings.HasPrefix(pattern, "POST ") {
			pattern = "GET " + pattern
		}
		if _, ok := registered[pattern]; ok {
			t.Errorf("duplicate router endpoint %s", pattern)
		}
		registered[pattern] = name.Name == "WrapAuthRaw"
		return true
	})

	specified := make(map[string]struct{})
	for _, route := range dto.SDKAPI.Routes {
		pattern := route.Method + " " + route.Path
		if _, ok := specified[pattern]; ok {
			t.Errorf("duplicate SDK endpoint %s", pattern)
		}
		specified[pattern] = struct{}{}
		if _, ok := registered[pattern]; !ok {
			t.Errorf("SDK endpoint missing from router: %s", pattern)
		}
	}
	for pattern, raw := range registered {
		if _, ok := specified[pattern]; !raw && !ok {
			t.Errorf("router endpoint missing from SDK: %s", pattern)
		}
	}
}

func TestWorkspaceEvents(t *testing.T) {
	t.Parallel()

	t.Run("workspace membership", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		owner, b1ws1, b1ws2, b2ws1 := f.open(t, f.owner, f.ws1), f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2), f.open(t, f.b2, f.ws1)
		m, err := f.env.wsMemService.Get(f.member, f.ws1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.env.wsMemService.Delete(m.ID); err != nil {
			t.Fatal(err)
		}
		page := f.write(t, f.owner, f.ws1)
		b1ws1.revoked(t)
		b2ws1.revoked(t)
		owner.receives(t, page)
		b1ws2.receives(t, f.write(t, f.owner, f.ws2))
		f.refused(t, f.b1, f.ws1, http.StatusForbidden)
	})

	t.Run("organization membership", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		owner, b1ws1, b1ws2 := f.open(t, f.owner, f.ws1), f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2)
		if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+f.org.String()+"/users/remove", dto.RemoveOrgMemberRequest{UserID: f.member}, nil, f.owner.token); code != http.StatusOK {
			t.Fatalf("remove member: %d", code)
		}
		page := f.write(t, f.owner, f.ws1)
		f.write(t, f.owner, f.ws2)
		b1ws1.revoked(t)
		b1ws2.revoked(t)
		owner.receives(t, page)
		f.refused(t, f.b1, f.ws2, http.StatusForbidden)
	})

	t.Run("role", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		b1ws1, b1ws2 := f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2)
		if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+f.ws1.String()+"/users/role", dto.UpdateWSMemberRoleRequest{UserID: f.member, Role: dto.WSRoleViewer}, nil, f.owner.token); code != http.StatusOK {
			t.Fatalf("downgrade: %d", code)
		}
		f.write(t, f.owner, f.ws1)
		b1ws1.revoked(t)
		// The downgrade removes editing only: a reconnect reads as a viewer.
		f.open(t, f.b1, f.ws1).receives(t, f.write(t, f.owner, f.ws1))
		b1ws2.receives(t, f.write(t, f.owner, f.ws2))
		f.refused(t, f.b1, f.ws1, http.StatusForbidden)
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		b1ws1, b1ws2, b2ws1 := f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2), f.open(t, f.b2, f.ws1)
		if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/sessions/revoke", dto.RevokeSessionRequest{SessionID: f.b1.session}, nil, f.b2.token); code != http.StatusOK {
			t.Fatalf("revoke: %d", code)
		}
		// A revoked login ends its streams at once, without a later delivery.
		b1ws1.revoked(t)
		b1ws2.revoked(t)
		b2ws1.receives(t, f.write(t, f.owner, f.ws1))
		if code := f.status(t, f.b1, f.ws1); code != http.StatusUnauthorized {
			t.Fatalf("revoked login reconnected: %d", code)
		}
	})

	t.Run("bound scope", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		b1ws1 := f.open(t, f.b1, f.ws1)
		if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{WsID: f.ws2}, nil, f.b1.token); code != http.StatusOK {
			t.Fatalf("switch workspace: %d", code)
		}
		// The active workspace does not retarget a stream bound to its path.
		f.write(t, f.owner, f.ws2)
		b1ws1.receives(t, f.write(t, f.owner, f.ws1))
		// Another login of the same account cannot claim this login's stream.
		if code := f.status(t, login{token: f.b2.token, session: f.b1.session}, f.ws1); code != http.StatusUnauthorized {
			t.Fatalf("another login opened the bound session's stream: %d", code)
		}
	})
}

// eventsFixture is an organization owner with two workspaces and a member who
// edits the first and views the second, signed in twice.
type eventsFixture struct {
	env      *testEnv
	owner    login
	b1, b2   login
	member   ksid.ID
	org      ksid.ID
	ws1, ws2 ksid.ID
}

func newEventsFixture(t *testing.T) *eventsFixture {
	env := setupTestEnv(t)
	token, ws1 := setupGoModeWorkspace(t, env, "events-owner@example.com")
	env.publishWriteRate(t, token, 0)
	f := &eventsFixture{env: env, owner: signedIn(t, env, token), ws1: ws1}
	ws, err := env.wsService.Get(ws1)
	if err != nil {
		t.Fatal(err)
	}
	f.org = ws.OrganizationID
	var second dto.WorkspaceResponse
	if code := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+f.org.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Second"}, &second, token); code != http.StatusOK {
		t.Fatalf("create workspace: %d", code)
	}
	f.ws2 = second.ID
	var member dto.AuthResponse
	if code := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "events-member@example.com", Password: "Pass1234", Name: "Member"}, &member, ""); code != http.StatusOK {
		t.Fatalf("register member: %d", code)
	}
	f.b1 = signedIn(t, env, member.Token)
	f.member = member.User.ID
	env.joinWorkspace(t, f.ws1, dto.WSRoleEditor, token, member.Token)
	env.joinWorkspace(t, f.ws2, dto.WSRoleViewer, token, member.Token)
	var again dto.AuthResponse
	if code := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/login", dto.LoginRequest{Email: "events-member@example.com", Password: "Pass1234"}, &again, ""); code != http.StatusOK {
		t.Fatalf("second login: %d", code)
	}
	f.b2 = signedIn(t, env, again.Token)
	return f
}

// write creates a page in ws as l and returns its ID, which its event carries.
func (f *eventsFixture) write(t *testing.T, l login, ws ksid.ID) ksid.ID {
	var page dto.CreatePageResponse
	if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Page", Content: "Body"}, &page, l.token); code != http.StatusOK {
		t.Fatalf("write: %d", code)
	}
	return page.ID
}

// refused asserts that l can no longer write in ws.
func (f *eventsFixture) refused(t *testing.T, l login, ws ksid.ID, want int) {
	if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Page"}, nil, l.token); code != want {
		t.Fatalf("write after the change: %d, want %d", code, want)
	}
}

func (f *eventsFixture) request(t *testing.T, ctx context.Context, l login, ws ksid.ID) *http.Response {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.env.server.URL+"/api/mddb/v1/workspaces/"+ws.String()+"/events?session_id="+l.session.String(), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+l.token)
	resp, err := f.env.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// status returns the status of a stream request that must not open.
func (f *eventsFixture) status(t *testing.T, l login, ws ksid.ID) int {
	resp := f.request(t, t.Context(), l, ws)
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

// open starts l's stream of ws and waits for its admission.
func (f *eventsFixture) open(t *testing.T, l login, ws ksid.ID) *eventStream {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	resp := f.request(t, ctx, l, ws)
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("open stream: %d", resp.StatusCode)
	}
	s := &eventStream{frames: make(chan sseFrame, 16)}
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(s.frames)
		scanner := bufio.NewScanner(resp.Body)
		var frame sseFrame
		for scanner.Scan() {
			line := scanner.Text()
			if event, ok := strings.CutPrefix(line, "event: "); ok {
				frame.event = event
			} else if data, ok := strings.CutPrefix(line, "data: "); ok {
				frame.data = data
			} else if line == "" && frame.data != "" {
				if frame.event == "" {
					frame.event = "message"
				}
				s.frames <- frame
				frame = sseFrame{}
			}
		}
	})
	t.Cleanup(func() { cancel(); _ = resp.Body.Close(); wg.Wait() })
	if got := s.next(t); got.event != "server" {
		t.Fatalf("first frame = %+v", got)
	}
	return s
}

type login struct {
	token   string
	session ksid.ID
}

// signedIn returns token's persisted session.
func signedIn(t *testing.T, e *testEnv, token string) login {
	var me dto.UserResponse
	if code := e.doJSON(t, http.MethodGet, "/api/mddb/v1/auth/me", nil, &me, token); code != http.StatusOK {
		t.Fatalf("me: %d", code)
	}
	return login{token: token, session: me.SessionID}
}

// listen opens l's native MCP subscription to the workspace catalog of ws.
func (f *eventsFixture) listen(t *testing.T, l login, ws ksid.ID) *mcpStream {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "subscriptions/listen",
		"params": map[string]any{
			"notifications": map[string]any{"resourceSubscriptions": []string{voiceItemsURI}},
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
				"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "isolation-test", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				"openai/session": "isolation",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.env.server.URL+goModeMCPEndpoint+"?workspaceId="+ws.String(), bytes.NewReader(body))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+l.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	resp, err := f.env.server.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		_ = resp.Body.Close()
		t.Fatalf("listen: %d", resp.StatusCode)
	}
	s := &mcpStream{methods: make(chan string, 16)}
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(s.methods)
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			data, ok := strings.CutPrefix(scanner.Text(), "data: ")
			if !ok {
				continue
			}
			var message struct {
				Method string `json:"method"`
			}
			if json.Unmarshal([]byte(data), &message) == nil && message.Method != "" {
				s.methods <- message.Method
			}
		}
	})
	t.Cleanup(func() { cancel(); _ = resp.Body.Close(); wg.Wait() })
	for _, want := range []string{"notifications/subscriptions/acknowledged", "notifications/subscriptions/initial_state"} {
		if got := s.next(t); got != want {
			t.Fatalf("message = %q, want %q", got, want)
		}
	}
	return s
}

type sseFrame struct{ event, data string }

type eventStream struct {
	frames chan sseFrame
}

// next returns the next frame other than a heartbeat; the zero frame means the
// server ended the stream.
func (s *eventStream) next(t *testing.T) sseFrame {
	for {
		select {
		case frame := <-s.frames:
			if frame.event != "heartbeat" {
				return frame
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no frame")
		}
	}
}

// receives asserts that the next frame is the workspace event about node.
func (s *eventStream) receives(t *testing.T, node ksid.ID) {
	if frame := s.next(t); frame.event != "message" || !strings.Contains(frame.data, `"node_id":"`+node.String()+`"`) {
		t.Fatalf("frame = %+v, want the event of %s", frame, node)
	}
}

// revoked asserts that the stream delivers no further event: it ends with an
// access frame.
func (s *eventStream) revoked(t *testing.T) {
	if frame := s.next(t); frame.event != "access" {
		t.Fatalf("frame = %+v, want access", frame)
	}
	if frame := s.next(t); frame != (sseFrame{}) {
		t.Fatalf("frame after access = %+v, want the end of the stream", frame)
	}
}

func TestGoModeMCPStreamIsolation(t *testing.T) {
	t.Parallel()

	t.Run("workspace membership", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		ws1, ws2 := f.listen(t, f.b1, f.ws1), f.listen(t, f.b1, f.ws2)
		m, err := f.env.wsMemService.Get(f.member, f.ws1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.env.wsMemService.Delete(m.ID); err != nil {
			t.Fatal(err)
		}
		f.write(t, f.owner, f.ws1)
		f.write(t, f.owner, f.ws2)
		ws1.ends(t)
		ws2.updated(t)
	})

	t.Run("role", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		ws1, ws2 := f.listen(t, f.b1, f.ws1), f.listen(t, f.b1, f.ws2)
		if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+f.ws1.String()+"/users/role", dto.UpdateWSMemberRoleRequest{UserID: f.member, Role: dto.WSRoleViewer}, nil, f.owner.token); code != http.StatusOK {
			t.Fatalf("downgrade: %d", code)
		}
		f.write(t, f.owner, f.ws1)
		ws1.ends(t)
		// The subscription follows the role it was admitted with; a viewer resubscribes.
		viewer := f.listen(t, f.b1, f.ws1)
		f.write(t, f.owner, f.ws1)
		viewer.updated(t)
		f.write(t, f.owner, f.ws2)
		ws2.updated(t)
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		revoked, other := f.listen(t, f.b1, f.ws1), f.listen(t, f.b2, f.ws1)
		if code := f.env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/sessions/revoke", dto.RevokeSessionRequest{SessionID: f.b1.session}, nil, f.b2.token); code != http.StatusOK {
			t.Fatalf("revoke: %d", code)
		}
		revoked.ends(t)
		f.write(t, f.owner, f.ws1)
		other.updated(t)
	})
}

type mcpStream struct {
	methods chan string
}

// next returns the next notification method; "" means the server ended the stream.
func (s *mcpStream) next(t *testing.T) string {
	select {
	case method := <-s.methods:
		return method
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
		return ""
	}
}

// updated asserts that the stream reports a resource update.
func (s *mcpStream) updated(t *testing.T) {
	if got := s.next(t); got != string(mcp.NotificationMethodResourcesUpdated) {
		t.Fatalf("notification = %q, want a resource update", got)
	}
}

// ends asserts that the stream ends; a withdrawal may first invalidate its
// resources so the client rereads them under its current access.
func (s *mcpStream) ends(t *testing.T) {
	for {
		switch got := s.next(t); got {
		case "":
			return
		case string(mcp.NotificationMethodResourcesUpdated):
		default:
			t.Fatalf("notification = %q, want the end of the stream", got)
		}
	}
}

func TestWorkspaceHistory(t *testing.T) {
	t.Parallel()

	env := setupTestEnv(t)
	env.services.Broker = sse.NewBroker()
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "workspace-history@example.com", Password: "password123", Name: "History"}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register=%d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Org"}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("org=%d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Workspace"}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("workspace=%d", status)
	}
	base := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/"
	var target dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/page/create", dto.CreatePageRequest{Title: "Target"}, &target, auth.Token); status != http.StatusOK {
		t.Fatalf("target=%d", status)
	}
	var source dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/page/create", dto.CreatePageRequest{Title: "Source"}, &source, auth.Token); status != http.StatusOK {
		t.Fatalf("source=%d", status)
	}
	var table dto.CreateTableUnderParentResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Records"}, &table, auth.Token); status != http.StatusOK {
		t.Fatalf("table=%d", status)
	}
	store, err := env.fileStore.GetWorkspaceStore(t.Context(), ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetBacklinks(t.Context(), target.ID); err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := subscribeWorkspaceChanges(t, env.services.Broker, ws.ID, &sse.EventInterest{All: true})
	t.Cleanup(unsubscribe)
	// Submodule metadata is absorbed by the real production creation path.
	gitFile, err := os.ReadFile(filepath.Join(env.dataDir, ws.ID.String(), ".git"))
	if err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Clean(filepath.Join(env.dataDir, ws.ID.String(), strings.TrimSpace(strings.TrimPrefix(string(gitFile), "gitdir: "))))
	lock := filepath.Join(gitDir, "index.lock")
	if err := os.WriteFile(lock, []byte("test owns this lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[Target](../" + target.ID.String() + "/index.md)"
	var updated dto.UpdatePageResponse
	if status := env.doJSON(t, http.MethodPost, base+source.ID.String()+"/page", dto.UpdatePageRequest{Title: "Saved", Content: body, ExpectedRevision: pageRevision(t, t.Context(), store, source.ID)}, &updated, auth.Token); status != http.StatusOK {
		t.Fatalf("saved page=%d", status)
	}
	select {
	case event := <-events:
		if event.Type != dto.EventNodeUpdated || event.NodeID != source.ID {
			t.Fatalf("page event=%+v", event)
		}
	default:
		t.Fatal("missing page event")
	}
	links, err := store.GetBacklinks(t.Context(), target.ID)
	if err != nil || len(links) != 1 || links[0].NodeID != source.ID {
		t.Fatalf("backlinks=%+v err=%v", links, err)
	}
	var record dto.CreateRecordResponse
	if status := env.doJSON(t, http.MethodPost, base+table.ID.String()+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{}}, &record, auth.Token); status != http.StatusOK {
		t.Fatalf("saved record=%d", status)
	}
	select {
	case event := <-events:
		if event.Type != dto.EventRecordsChanged || event.RecordID != record.ID {
			t.Fatalf("record event=%+v", event)
		}
	default:
		t.Fatal("missing record event")
	}
	var read dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, base+source.ID.String(), nil, &read, auth.Token); status != http.StatusOK || read.Content != body {
		t.Fatalf("saved read=%d %+v", status, read)
	}
	var failure dto.ErrorResponse
	if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/health", nil, &failure, ""); status != http.StatusServiceUnavailable || failure.Error.Code != dto.ErrorCodeStorageError {
		t.Fatalf("pending health=%d %+v", status, failure)
	}
	if failure.Error.Message != "Storage history is pending recovery" {
		t.Fatalf("unsanitized health=%+v", failure)
	}
	env.fileStore.InvalidateWorkspaceStore(ws.ID)
	if !env.fileStore.HasPendingHistory() {
		t.Fatal("cache invalidation lost pending history")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	// Push must reconcile saved history before it can report remote success.
	// A missing remote is expected here; it must still leave real local history.
	if err := store.Repo().Push(t.Context(), "missing", ""); err == nil {
		t.Fatal("missing remote unexpectedly succeeded")
	}
	if env.fileStore.HasPendingHistory() {
		t.Fatal("local history did not recover before push")
	}
	for _, path := range []string{source.ID.String() + "/index.md", table.ID.String() + "/data.jsonl"} {
		saved, err := os.ReadFile(filepath.Join(env.dataDir, ws.ID.String(), path)) //nolint:gosec // G304: saved file in the test-owned workspace.
		if err != nil {
			t.Fatal(err)
		}
		recorded, err := store.Repo().GetFileAtCommit(t.Context(), "HEAD", path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(saved, recorded) {
			t.Fatalf("history did not record current saved snapshot for %s", path)
		}
	}

	var health dto.HealthResponse
	if status := env.doJSON(t, http.MethodGet, "/api/mddb/v1/health", nil, &health, ""); status != http.StatusOK {
		t.Fatalf("recovered health=%d", status)
	}
	select {
	case event := <-events:
		t.Fatalf("recovery replayed mutation: %+v", event)
	default:
	}
	var records dto.ListRecordsResponse
	if status := env.doJSON(t, http.MethodGet, base+table.ID.String()+"/table/records", nil, &records, auth.Token); status != http.StatusOK || len(records.Records) != 1 || records.Records[0].ID != record.ID {
		t.Fatalf("saved records=%d %+v", status, records)
	}
}

func subscribeWorkspaceChanges(t *testing.T, broker *sse.Broker, wsID ksid.ID, interest *sse.EventInterest) (<-chan *sse.Change, context.CancelFunc) {
	ctx, cancel := context.WithCancel(t.Context())
	events, err := broker.Subscribe(ctx, wsID, 0, interest, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	return events.Events, cancel
}

func quotaWorkspace(t testing.TB) (*testEnv, string, dto.WorkspaceResponse, dto.CreatePageResponse) {
	e := setupTestEnv(t)
	var login dto.AuthResponse
	if code := e.doJSON(t, "POST", "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "quota@example.com", Password: "password123", Name: "Quota"}, &login, ""); code != 200 {
		t.Fatal(code)
	}
	var org dto.OrganizationResponse
	if code := e.doJSON(t, "POST", "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Quota"}, &org, login.Token); code != 200 {
		t.Fatal(code)
	}
	var ws dto.WorkspaceResponse
	if code := e.doJSON(t, "POST", "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Quota"}, &ws, login.Token); code != 200 {
		t.Fatal(code)
	}
	var page dto.CreatePageResponse
	if code := e.doJSON(t, "POST", "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Quota"}, &page, login.Token); code != 200 {
		t.Fatal(code)
	}
	return e, login.Token, ws, page
}

func uploadQuotaAsset(t testing.TB, e *testEnv, token, path, contentType string, body io.Reader, size int64) int {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestWorkspaceQuotas(t *testing.T) {
	t.Parallel()

	t.Run("conditional table mutations preserve quota recovery and conflicts", func(t *testing.T) {
		t.Parallel()

		e, token, ws, _ := quotaWorkspace(t)
		base := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/"
		var created dto.CreateTableUnderParentResponse
		if status := e.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "Original table with plenty of space to shrink for serialization changes", Properties: []dto.Property{{Name: "key", Type: "text"}}}, &created, token); status != http.StatusOK {
			t.Fatal(status)
		}
		path := base + created.ID.String()
		var original dto.NodeResponse
		if status := e.doJSON(t, http.MethodGet, path, nil, &original, token); status != http.StatusOK {
			t.Fatal(status)
		}
		if _, err := e.wsService.Modify(ws.ID, func(w *identityv1.Workspace) error {
			w.Quotas.MaxStorageBytes = 0
			w.Quotas.MaxColumnsPerTable = 0
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		e.fileStore.InvalidateWorkspaceStore(ws.ID)
		change := dto.UpdateTableRequest{Title: "Short", Properties: original.Properties, ExpectedTitle: original.Title, ExpectedSchemaRevision: original.SchemaRevision}
		var saved dto.UpdateTableResponse
		if status := e.doJSON(t, http.MethodPost, path+"/table", change, &saved, token); status != http.StatusOK {
			t.Fatalf("shrinking conditional table denied: %d properties=%+v", status, original.Properties)
		}
		if status := e.doJSON(t, http.MethodPost, path+"/table", change, nil, token); status != http.StatusConflict {
			t.Fatalf("stale conditional table lost conflict: %d", status)
		}
		change.ExpectedTitle, change.ExpectedSchemaRevision = saved.Title, saved.SchemaRevision
		change.Title = saved.Title
		if status := e.doJSON(t, http.MethodPost, path+"/table", change, nil, token); status != http.StatusOK {
			t.Fatalf("unchanged conditional table denied: %d", status)
		}
		change.Properties = append(change.Properties, dto.Property{Name: "second", Type: "text"})
		if status := e.doJSON(t, http.MethodPost, path+"/table", change, nil, token); status != http.StatusTooManyRequests {
			t.Fatalf("conditional schema growth escaped admission: %d", status)
		}
		var current dto.NodeResponse
		if status := e.doJSON(t, http.MethodGet, path, nil, &current, token); status != http.StatusOK || current.Title != saved.Title || current.SchemaRevision != saved.SchemaRevision {
			t.Fatalf("rejected writes changed conditional table: status=%d node=%+v", status, current)
		}
	})
	t.Run("regular blobs-suffix replacements retain pooled recovery", func(t *testing.T) {
		t.Parallel()

		for _, name := range []string{"example.blobs", "photo.bin", ".user-note"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				e, token, ws, page := quotaWorkspace(t)
				path := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/" + page.ID.String() + "/assets"
				upload := func(data string) int {
					var body bytes.Buffer
					w := multipart.NewWriter(&body)
					p, err := w.CreateFormFile("file", name)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := io.WriteString(p, data); err != nil {
						t.Fatal(err)
					}
					if err := w.Close(); err != nil {
						t.Fatal(err)
					}
					return uploadQuotaAsset(t, e, token, path, w.FormDataContentType(), &body, int64(body.Len()))
				}
				if code := upload("abcd"); code != 201 {
					t.Fatal(code)
				}
				if err := e.config.Update(t.TempDir(), func(c *storagev1.ServerConfig) error { c.Quotas.MaxTotalStorageBytes = 1; return nil }, nil); err != nil {
					t.Fatal(err)
				}
				for _, data := range []string{"efgh", "abc"} {
					if code := upload(data); code != 201 {
						t.Fatalf("replacement %q/%q: %d", name, data, code)
					}
				}
				if code := upload("new growth"); code != 429 {
					t.Fatalf("pooled growth unexpectedly admitted: %d", code)
				}
			})
		}
	})
	t.Run("frontmatter quota errors preserve their cause", func(t *testing.T) {
		t.Parallel()

		e, token, ws, page := quotaWorkspace(t)
		if _, err := e.wsService.Modify(ws.ID, func(w *identityv1.Workspace) error { w.Quotas.MaxStorageBytes = 0; return nil }); err != nil {
			t.Fatal(err)
		}
		e.fileStore.InvalidateWorkspaceStore(ws.ID)
		var failure dto.ErrorResponse
		path := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/" + page.ID.String() + "/page/frontmatter"
		if code := e.doJSON(t, "POST", path, dto.UpdatePageFrontmatterRequest{Icon: "icon"}, &failure, token); code != 429 || failure.Error.Code != dto.ErrorCodeQuotaExceeded {
			t.Fatalf("frontmatter response %d: %+v", code, failure)
		}
		missing := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/" + ksid.NewID().String() + "/page/frontmatter"
		if code := e.doJSON(t, "POST", missing, dto.UpdatePageFrontmatterRequest{Icon: "icon"}, nil, token); code != 404 {
			t.Fatalf("missing page status: %d", code)
		}
		file := filepath.Join(e.dataDir, ws.ID.String(), page.ID.String(), "index.md")
		if err := os.Rename(file, file+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(file, 0o700); err != nil {
			t.Fatal(err)
		}
		if code := e.doJSON(t, "POST", path, dto.UpdatePageFrontmatterRequest{Icon: "icon"}, nil, token); code != 500 {
			t.Fatalf("I/O error concealed as absence: %d", code)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(file+".saved", file); err != nil {
			t.Fatal(err)
		}
	})
}

type quotaZeroReader struct{}

func (quotaZeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func BenchmarkWorkspaceUploads(b *testing.B) {
	for _, sample := range []struct {
		size, maxAsset int64
		status         int
	}{{16 << 20, 1, 429}, {64 << 20, 1, 429}, {64 << 20, 128 << 20, 201}} {
		size := sample.size
		b.Run(fmt.Sprintf("%dMiB/status%d", size>>20, sample.status), func(b *testing.B) {
			e, token, ws, page := quotaWorkspace(b)
			if err := e.config.Update(b.TempDir(), func(c *storagev1.ServerConfig) error {
				c.Quotas.MaxRequestBodyBytes = 0
				c.Quotas.MaxAssetSizeBytes = sample.maxAsset
				return nil
			}, nil); err != nil {
				b.Fatal(err)
			}
			if _, err := e.wsService.Modify(ws.ID, func(w *identityv1.Workspace) error { w.Quotas.MaxAssetSizeBytes = sample.maxAsset; return nil }); err != nil {
				b.Fatal(err)
			}
			e.fileStore.InvalidateWorkspaceStore(ws.ID)
			bodyPath := filepath.Join(b.TempDir(), "body")
			body, err := os.Create(bodyPath) //nolint:gosec // G304: Benchmark-owned temporary path.
			if err != nil {
				b.Fatal(err)
			}
			w := multipart.NewWriter(body)
			part, err := w.CreateFormFile("file", "large.bin")
			if err != nil {
				b.Fatal(err)
			}
			if _, err := io.CopyN(part, quotaZeroReader{}, size); err != nil {
				b.Fatal(err)
			}
			if err := w.Close(); err != nil {
				b.Fatal(err)
			}
			if err := body.Close(); err != nil {
				b.Fatal(err)
			}
			info, err := os.Stat(bodyPath)
			if err != nil {
				b.Fatal(err)
			}
			path := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/" + page.ID.String() + "/assets"
			b.ReportAllocs()
			b.SetBytes(size)
			b.ResetTimer()
			for range b.N {
				f, err := os.Open(bodyPath) //nolint:gosec // G304: Benchmark-owned temporary path.
				if err != nil {
					b.Fatal(err)
				}
				code := uploadQuotaAsset(b, e, token, path, w.FormDataContentType(), f, info.Size())
				if code != sample.status {
					b.Fatalf("upload: %d", code)
				}
			}
		})
	}
}
