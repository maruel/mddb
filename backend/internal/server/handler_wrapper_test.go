// Tests request body decoding errors, session authentication and parent-session asset links; benchmarks the body limit for read-only multipart transports.

package server

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/handlers"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/storage"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/utils"
	"golang.org/x/crypto/bcrypt"
)

func TestReadAndDecodeBody(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, body := range map[string]string{"malformed JSON": "{", "unknown field": `{"email":"a@example.com","password":"x","extra":1}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+"/api/mddb/v1/auth/login", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := e.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := errors.Join(err, resp.Body.Close()); err != nil {
				t.Fatal(err)
			}
			wantErrorResponse(t, resp.StatusCode, data, http.StatusBadRequest, dto.ErrorCodeInvalidFormat)
		})
	}
}

// TestErrorRequestID checks that an error response carries the request ID that
// the router echoes: the client's when valid, else one the server generated.
func TestErrorRequestID(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, sent := range map[string]string{"client": "client-id_1", "invalid": "not a token", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+"/api/mddb/v1/auth/login", strings.NewReader("{"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if sent != "" {
				req.Header.Set("X-Request-ID", sent)
			}
			resp, err := e.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := errors.Join(err, resp.Body.Close()); err != nil {
				t.Fatal(err)
			}
			var got dto.ErrorResponse
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			echoed := resp.Header.Get("X-Request-ID")
			if echoed == "" || got.Error.RequestID != echoed || (name == "client") != (echoed == sent) {
				t.Fatalf("sent %q, echoed %q, body %s", sent, echoed, data)
			}
		})
	}
}

func TestHTTPMediaNegotiation(t *testing.T) {
	t.Parallel()

	f := newEventsFixture(t)
	workspace := "/api/mddb/v1/workspaces/" + f.ws2.String()
	create := workspace + "/nodes/0/page/create"
	const page = `{"title":"Rejected"}`
	cases := []struct {
		name, method, path, token, contentType, accept, body string
		status                                               int
		code                                                 dto.ErrorCode
	}{
		{"unsupported body", http.MethodPost, create, f.owner.token, "text/plain", "*/*", page, http.StatusUnsupportedMediaType, dto.ErrorCodeInvalidFormat},
		{"unacceptable success", http.MethodPost, create, f.owner.token, "application/json; charset=UTF-8", "application/json;q=0, */*;q=1", page, http.StatusNotAcceptable, dto.ErrorCodeBadRequest},
		{"authentication first", http.MethodPost, create, "", "text/plain", "text/plain", page, http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"workspace role first", http.MethodPost, create, f.b1.token, "text/plain", "text/plain", page, http.StatusForbidden, dto.ErrorCodeForbidden},
		{"unacceptable stream", http.MethodGet, workspace + "/events", f.owner.token, "", "application/json", "", http.StatusNotAcceptable, dto.ErrorCodeBadRequest},
		{"legacy health", http.MethodGet, "/api/mddb/v1/health", "", "text/plain", "", "", http.StatusOK, ""},
	}
	for _, tc := range cases {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, f.env.server.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.contentType != "" {
			req.Header.Set("Content-Type", tc.contentType)
		}
		if tc.accept != "" {
			req.Header.Set("Accept", tc.accept)
		}
		req.Header.Set("X-Request-ID", "media-fixture")
		resp, err := f.env.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		if err := errors.Join(err, resp.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.status || resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("%s: status %d, headers %v, body %s", tc.name, resp.StatusCode, resp.Header, data)
		}
		vary := resp.Header.Values("Vary")
		if tc.status != http.StatusUnauthorized && tc.status != http.StatusForbidden &&
			(!slices.Contains(vary, "Accept") || !slices.Contains(vary, "Accept-Encoding") || !resp.Uncompressed) {
			t.Fatalf("%s: Vary = %v, decompressed = %v", tc.name, vary, resp.Uncompressed)
		}
		if tc.code != "" {
			wantErrorResponse(t, resp.StatusCode, data, tc.status, tc.code)
			var failure dto.ErrorResponse
			if err := json.Unmarshal(data, &failure); err != nil || failure.Error.RequestID != "media-fixture" || resp.Header.Get("X-Request-ID") != failure.Error.RequestID {
				t.Fatalf("%s: error body %s and request ID %q", tc.name, data, resp.Header.Get("X-Request-ID"))
			}
		}
	}
	var got dto.ListNodeChildrenResponse
	if status := f.env.doJSON(t, http.MethodGet, workspace+"/nodes/0/children", nil, &got, f.owner.token); status != http.StatusOK || len(got.Nodes) != 0 {
		t.Errorf("list after refusals: status %d, nodes %+v", status, got.Nodes)
	}
}

// TestAPICatchAll checks that an unmatched API path or method gets a JSON 404
// with the request ID instead of the SPA or a plain-text 405.
func TestAPICatchAll(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, tc := range map[string]struct{ method, path string }{
		"unknown path":   {http.MethodGet, "/api/mddb/v1/nonexistent/route"},
		"unknown method": {http.MethodGet, "/api/mddb/v1/auth/login"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), tc.method, e.server.URL+tc.path, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := e.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := errors.Join(err, resp.Body.Close()); err != nil {
				t.Fatal(err)
			}
			wantErrorResponse(t, resp.StatusCode, data, http.StatusNotFound, dto.ErrorCodeNotFound)
			var got dto.ErrorResponse
			if err := json.Unmarshal(data, &got); err != nil || got.Error.RequestID == "" || got.Error.RequestID != resp.Header.Get("X-Request-ID") {
				t.Fatalf("body %s, header %q", data, resp.Header.Get("X-Request-ID"))
			}
		})
	}
}

// wantErrorResponse checks a response's status and decoded error code.
func wantErrorResponse(t *testing.T, gotStatus int, body []byte, status int, code dto.ErrorCode) {
	var got dto.ErrorResponse
	if err := json.Unmarshal(body, &got); err != nil || gotStatus != status || got.Error.Code != code {
		t.Fatalf("got %d %s (%v), want %d %q", gotStatus, body, err, status, code)
	}
}

func BenchmarkReadOnlyMultipartBodyLimit(b *testing.B) {
	body := bytes.Repeat([]byte("x"), 1024)
	for _, tc := range []struct {
		name    string
		bounded bool
	}{
		{name: "unbounded"},
		{name: "bounded", bounded: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			w := httptest.NewRecorder()
			for b.Loop() {
				r := io.NopCloser(bytes.NewReader(body))
				if tc.bounded {
					r = http.MaxBytesReader(w, r, 10*1024*1024)
				}
				if _, err := io.Copy(io.Discard, r); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestSessionAssets(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	var login dto.AuthResponse
	if status := env.doJSON(t, "POST", "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "assets@example.com", Password: "Pass1234", Name: "Owner"}, &login, ""); status != 200 {
		t.Fatal(status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, "POST", "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{Name: "Assets"}, &org, login.Token); status != 200 {
		t.Fatal(status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, "POST", "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Assets"}, &ws, login.Token); status != 200 {
		t.Fatal(status)
	}
	user, err := env.services.User.Get(login.User.ID)
	if err != nil {
		t.Fatal(err)
	}
	var page dto.CreatePageResponse
	prefix := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/"
	if status := env.doJSON(t, "POST", prefix+"0/page/create", dto.CreatePageRequest{Title: "Photo", Content: "![Photo](photo.png)"}, &page, login.Token); status != 200 {
		t.Fatal(status)
	}
	store, err := env.services.FileStore.GetWorkspaceStore(t.Context(), ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveAsset(t.Context(), page.ID, "photo #1.png", bytes.NewReader([]byte("image data")), int64(len([]byte("image data"))), handlers.GitAuthor(user)); err != nil {
		t.Fatal(err)
	}
	cfg := &handlers.Config{ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{JWTSecret: testJWTSecret})}
	request := func(method, path, body, token string, cookie bool) (int, []byte, http.Header) {
		r, err := http.NewRequestWithContext(t.Context(), method, env.server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", env.server.URL)
		if cookie {
			r.Header.Set("Cookie", handlers.SessionCookieName+"="+token)
		} else if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := env.server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := response.Body.Close(); err != nil {
				t.Error(err)
			}
		}()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, data, response.Header
	}
	token, sid, err := cfg.IssueToken(env.services.Session, user, "", "Browser", "")
	if err != nil {
		t.Fatal(err)
	}
	var link string
	for _, cookie := range []bool{false, true} {
		status, data, _ := request("GET", prefix+page.ID.String(), "", token, cookie)
		if status != 200 {
			t.Fatal(status, string(data))
		}
		var node dto.NodeResponse
		if err := json.Unmarshal(data, &node); err != nil {
			t.Fatal(err)
		}
		link = node.AssetURLs["photo #1.png"]
		if link == "" {
			t.Fatal("missing parent-bound image link")
		}
		status, data, headers := request("GET", link, "", "", false)
		if status != 200 || string(data) != "image data" || headers.Get("Cache-Control") != "no-store" {
			t.Fatalf("image=%d %s", status, data)
		}
		if status, _, _ := request("GET", strings.Replace(link, "sid="+sid.String(), "sid="+login.User.SessionID.String(), 1), "", "", false); status != 403 {
			t.Fatal("tampered parent accepted", status)
		}
	}
	// A player seeks with ranges, and a browser accepts compression too.
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, env.server.URL+link, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Accept-Encoding", "gzip, br, zstd")
	r.Header.Set("Range", "bytes=6-")
	response, err := env.server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	if err := errors.Join(err, response.Body.Close()); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusPartialContent || string(data) != "data" ||
		response.Header.Get("Content-Range") != "bytes 6-9/10" || response.Header.Get("Content-Encoding") != "" {
		t.Fatalf("range: status %d, headers %v, body %q", response.StatusCode, response.Header, data)
	}
	if err := env.services.Session.Revoke(sid); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request("GET", link, "", "", false); status != 403 {
		t.Fatal("asset survived revocation", status)
	}
	for _, cookie := range []bool{false, true} {
		if status, _, _ := request("GET", "/api/mddb/v1/auth/me", "", token, cookie); status != 401 {
			t.Fatal("credential survived revoke", status)
		}
	}
	expired, err := env.services.Session.Create(user.ID, "expired-hash", "Browser", "", "", apidto.FromTime(time.Now().Add(-time.Hour)), 0)
	if err != nil {
		t.Fatal(err)
	}
	link = cfg.GenerateSignedAssetURL(reqctx.WithSession(t.Context(), expired), ws.ID, page.ID, "photo #1.png")
	if status, _, _ := request("GET", link, "", "", false); status != 403 {
		t.Fatal("asset survived expiry", status)
	}
	// Existing ordinary owner reads still issue working images; losing membership revokes the link.
	status, data, _ := request("GET", prefix+page.ID.String(), "", login.Token, false)
	if status != 200 {
		t.Fatal(status)
	}
	var node dto.NodeResponse
	if err := json.Unmarshal(data, &node); err != nil {
		t.Fatal(err)
	}
	membership, err := env.services.OrgMembership.Get(user.ID, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.services.OrgMembership.Delete(membership.ID); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := request("GET", node.AssetURLs["photo #1.png"], "", "", false); status != 403 {
		t.Fatal("asset survived membership removal", status)
	}
}

func TestValidateJWTAndSession(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	users, err := identity.NewUserService(filepath.Join(dir, "users.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	users.SetBcryptCostForTesting(bcrypt.MinCost)
	user, err := users.Create("session@example.com", "password123", "User", 0)
	if err != nil {
		t.Fatal(err)
	}
	// newSessions returns an independent store, because parallel tests cannot share its file.
	newSessions := func(t *testing.T) (path string, sessions *identity.SessionService) {
		path = filepath.Join(t.TempDir(), "sessions.jsonl")
		sessions, err := identity.NewSessionService(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		return path, sessions
	}
	cfg := &handlers.Config{ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{JWTSecret: testJWTSecret})}
	request := func(token string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", http.NoBody)
		r.Header.Set("Authorization", "Bearer "+token)
		return r
	}
	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		path, sessions := newSessions(t)
		first, _, err := cfg.IssueToken(sessions, user, "192.0.2.1", "Browser", "CA")
		if err != nil {
			t.Fatal(err)
		}
		second, _, err := cfg.IssueToken(sessions, user, "192.0.2.2", "Display", "CA")
		if err != nil {
			t.Fatal(err)
		}
		u, sid, tok, err := validateJWTAndSession(request(first), users, sessions, testJWTSecret)
		if err != nil || u.ID != user.ID || tok != first || sid.IsZero() {
			t.Fatalf("valid credential: %v", err)
		}
		if err := sessions.Revoke(sid); err != nil {
			t.Fatal(err)
		}
		restarted, err := identity.NewSessionService(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := validateJWTAndSession(request(first), users, restarted, testJWTSecret); err == nil {
			t.Fatal("revoked session survived restart")
		}
		if _, _, _, err := validateJWTAndSession(request(second), users, restarted, testJWTSecret); err != nil {
			t.Fatal("independent session rejected", err)
		}
	})
	t.Run("valid/authenticated request records use", func(t *testing.T) {
		t.Parallel()

		path, sessions := newSessions(t)
		token, sid, err := cfg.IssueToken(sessions, user, "192.0.2.1", "Browser", "CA")
		if err != nil {
			t.Fatal(err)
		}
		// Backdate the persisted use beyond the recording resolution.
		stale := apidto.FromTime(time.Now().Add(-2 * time.Hour))
		data, err := os.ReadFile(path) //nolint:gosec // G304: fixture path comes from t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(data, []byte("\n"))
		for i, line := range lines {
			var s identityv1.Session
			if json.Unmarshal(line, &s) != nil || s.ID != sid {
				continue
			}
			s.LastUsed = stale
			if lines[i], err = json.Marshal(&s); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, bytes.Join(lines, []byte("\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		restarted, err := identity.NewSessionService(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := restarted.Get(sid); err != nil || s.LastUsed != stale {
			t.Fatalf("backdated session: %v", err)
		}
		svc := &handlers.Services{User: users, Session: restarted}
		if _, _, err := validateAuthWithContext(t.Context(), request(token), svc, cfg); err != nil {
			t.Fatal(err)
		}
		if err := restarted.FlushUses(); err != nil {
			t.Fatal(err)
		}
		if s, err := restarted.Get(sid); err != nil || s.LastUsed.UnixMilli() <= stale.UnixMilli() {
			t.Fatalf("authenticated request did not record use: %v", err)
		}
	})
	t.Run("error", func(t *testing.T) {
		t.Parallel()

		_, sessions := newSessions(t)
		for _, name := range []string{"missing sub", "missing sid", "missing iat", "missing exp", "missing email", "invalid sub", "invalid sid", "future iat", "invalid lifetime", "expired JWT", "HS384", "unsigned", "missing session", "wrong user", "unknown user", "wrong hash", "wrong expiry", "revoked", "expired session", "deleted session", "missing session service", "weak key"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				now := time.Now().Truncate(time.Second)
				exp := now.Add(time.Hour)
				sid := ksid.NewID()
				uid := user.ID
				hash := ""
				storedExp := exp
				claims := jwt.MapClaims{"sub": uid.String(), "email": user.Email, "sid": sid.String(), "iat": now.Unix(), "exp": exp.Unix()}
				method := jwt.SigningMethod(jwt.SigningMethodHS256)
				key := any(testJWTSecret)
				switch name {
				case "missing sub":
					delete(claims, "sub")
				case "missing sid":
					delete(claims, "sid")
				case "missing iat":
					delete(claims, "iat")
				case "missing exp":
					delete(claims, "exp")
				case "missing email":
					delete(claims, "email")
				case "invalid sub":
					claims["sub"] = "bad"
				case "invalid sid":
					claims["sid"] = "bad"
				case "future iat":
					claims["iat"] = exp.Add(time.Hour).Unix()
				case "invalid lifetime":
					claims["iat"] = now.Add(-time.Hour).Unix()
					claims["exp"] = now.Add(-2 * time.Hour).Unix()
				case "expired JWT":
					claims["exp"] = now.Add(-time.Minute).Unix()
				case "HS384":
					method = jwt.SigningMethodHS384
				case "unsigned":
					method = jwt.SigningMethodNone
					key = jwt.UnsafeAllowNoneSignatureType
				case "wrong user":
					uid = ksid.NewID()
				case "unknown user":
					uid = ksid.NewID()
					claims["sub"] = uid.String()
				case "wrong hash":
					hash = utils.HashToken("different credential")
				case "wrong expiry":
					storedExp = exp.Add(time.Hour)
				case "expired session", "deleted session":
					storedExp = now.Add(-time.Hour)
				}
				token, err := jwt.NewWithClaims(method, claims).SignedString(key)
				if err != nil {
					t.Fatal(err)
				}
				if hash == "" {
					hash = utils.HashToken(token)
				}
				if name != "missing session" {
					if _, err := sessions.CreateWithID(sid, uid, hash, "Browser", "", "", apidto.FromTime(storedExp), 0); err != nil {
						t.Fatal(err)
					}
				}
				if name == "revoked" {
					if err := sessions.Revoke(sid); err != nil {
						t.Fatal(err)
					}
				}
				if name == "deleted session" {
					if _, err := sessions.CleanupExpired(0); err != nil {
						t.Fatal(err)
					}
				}
				svc := sessions
				secret := testJWTSecret
				if name == "missing session service" {
					svc = nil
				}
				if name == "weak key" {
					secret = []byte("weak")
				}
				if _, _, _, err := validateJWTAndSession(request(token), users, svc, secret); err == nil {
					t.Fatal("unsupported credential authenticated")
				}
			})
		}
	})
}

func TestTrackedLoginEntrypoints(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	var registration, login dto.AuthResponse
	if got := e.doJSON(t, "POST", "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "tracked@example.com", Password: "password123", Name: "User"}, &registration, ""); got != http.StatusOK {
		t.Fatalf("register: %d", got)
	}
	if got := e.doJSON(t, "POST", "/api/mddb/v1/auth/login", dto.LoginRequest{Email: "tracked@example.com", Password: "password123"}, &login, ""); got != http.StatusOK {
		t.Fatalf("login: %d", got)
	}
	var listed dto.ListSessionsResponse
	if got := e.doJSON(t, "GET", "/api/mddb/v1/auth/sessions", nil, &listed, registration.Token); got != http.StatusOK || len(listed.Sessions) != 2 {
		t.Fatalf("sessions: %d %+v", got, listed)
	}
	if got := e.doJSON(t, "POST", "/api/mddb/v1/auth/logout", nil, nil, login.Token); got != http.StatusOK {
		t.Fatalf("logout: %d", got)
	}
	if got := e.doJSON(t, "GET", "/api/mddb/v1/auth/me", nil, nil, login.Token); got != http.StatusUnauthorized {
		t.Fatalf("logged-out credential accepted: %d", got)
	}
	if got := e.doJSON(t, "GET", "/api/mddb/v1/auth/me", nil, nil, registration.Token); got != http.StatusOK {
		t.Fatalf("other session revoked: %d", got)
	}
}

// TestAuthorizationErrors checks that every authorization wrapper answers with
// the JSON error body the SDK client decodes.
func TestAuthorizationErrors(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	// The first account becomes the global admin; reg is an ordinary user.
	var admin, reg dto.AuthResponse
	for _, a := range []struct {
		email string
		resp  *dto.AuthResponse
	}{{"admin@example.com", &admin}, {"authz@example.com", &reg}} {
		if got := e.doJSON(t, "POST", "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: a.email, Password: "password123", Name: "User"}, a.resp, ""); got != http.StatusOK {
			t.Fatalf("register %s: %d", a.email, got)
		}
	}
	unknown := ksid.NewID().String()
	for _, tc := range []struct {
		name, method, path, token string
		status                    int
		code                      dto.ErrorCode
	}{
		{"WrapAuth without credential", "GET", "/api/mddb/v1/auth/me", "", http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"raw without credential", "POST", "/api/mddb/v1/auth/oauth/link", "", http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"org without credential", "GET", "/api/mddb/v1/organizations/" + unknown, "", http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"org invalid ID", "GET", "/api/mddb/v1/organizations/bad!", reg.Token, http.StatusBadRequest, dto.ErrorCodeInvalidFormat},
		{"org non-member", "GET", "/api/mddb/v1/organizations/" + unknown, reg.Token, http.StatusForbidden, dto.ErrorCodeForbidden},
		{"workspace without credential", "GET", "/api/mddb/v1/workspaces/" + unknown, "", http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"workspace invalid ID", "GET", "/api/mddb/v1/workspaces/bad!", reg.Token, http.StatusBadRequest, dto.ErrorCodeInvalidFormat},
		{"workspace unknown", "GET", "/api/mddb/v1/workspaces/" + unknown, reg.Token, http.StatusNotFound, dto.ErrorCodeNotFound},
		{"global admin without credential", "GET", "/api/mddb/v1/server/config", "", http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"global admin non-admin", "GET", "/api/mddb/v1/server/config", reg.Token, http.StatusForbidden, dto.ErrorCodeForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var resp dto.ErrorResponse
			if got := e.doJSON(t, tc.method, tc.path, nil, &resp, tc.token); got != tc.status || resp.Error.Code != tc.code {
				t.Fatalf("got %d %q, want %d %q", got, resp.Error.Code, tc.status, tc.code)
			}
		})
	}
}

func TestGetSession(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	var reg dto.AuthResponse
	if got := e.doJSON(t, "POST", "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "session-probe@example.com", Password: "password123", Name: "User"}, &reg, ""); got != http.StatusOK {
		t.Fatalf("register: %d", got)
	}
	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		var resp dto.SessionUserResponse
		if got := e.doJSON(t, "GET", "/api/mddb/v1/auth/session", nil, &resp, reg.Token); got != http.StatusOK || resp.User == nil || resp.User.ID != reg.User.ID || resp.User.SessionID.IsZero() {
			t.Fatalf("signed in: %d %+v", got, resp.User)
		}
	})
	t.Run("signed out", func(t *testing.T) {
		t.Parallel()

		for name, token := range map[string]string{"no credential": "", "invalid credential": "not-a-jwt"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				var resp dto.SessionUserResponse
				if got := e.doJSON(t, "GET", "/api/mddb/v1/auth/session", nil, &resp, token); got != http.StatusOK || resp.User != nil {
					t.Fatalf("got %d %+v, want 200 and no user", got, resp.User)
				}
			})
		}
	})
}
