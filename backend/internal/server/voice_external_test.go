// Tests external gateway discovery, authentication and independently verified narrow tokens.

package server

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"

	"github.com/gomodedev/gomode"
	"github.com/gomodedev/gomode/oauth/oauthverify"
	"github.com/gomodedev/gomode/voicegateway"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage"
)

func TestExternalVoiceGateway(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"oauth", "scoped"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			t.Run(mode+"/"+method, func(t *testing.T) {
				t.Parallel()

				env := setupTestEnv(t)
				var auth dto.AuthResponse
				if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "voice-external@example.com", Password: "Pass1234", Name: "Voice"}, &auth, ""); status != http.StatusOK {
					t.Fatalf("register: %d", status)
				}
				var h *Router
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
				t.Cleanup(ts.Close)
				var key any
				var public ed25519.PublicKey
				if mode == "scoped" {
					pub, k, err := ed25519.GenerateKey(rand.Reader)
					if err != nil {
						t.Fatal(err)
					}
					key = k
					public = pub
				} else {
					k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
					if err != nil {
						t.Fatal(err)
					}
					key = k
				}
				der, err := x509.MarshalPKCS8PrivateKey(key)
				if err != nil {
					t.Fatal(err)
				}
				gateway, err := NewExternalVoiceGateway("https://voice.example.com", ts.URL, "mddb-test", voicegateway.TokenMode(mode), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
				if err != nil {
					t.Fatal(err)
				}
				cfg := &storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
				h = NewRouter(testlog.New(t), env.services, &Config{ServerSettings: storage.NewServerSettings(cfg), Version: "test", BaseURL: ts.URL, ExternalVoice: gateway, VoiceBridge: &testVoiceBridge{}})
				request := func(method, path, token string) *http.Response {
					r, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, http.NoBody)
					if err != nil {
						t.Fatal(err)
					}
					if token != "" {
						r.Header.Set("Authorization", "Bearer "+token)
					}
					res, err := http.DefaultClient.Do(r)
					if err != nil {
						t.Fatal(err)
					}

					return res
				}
				discovery := request("GET", "/.well-known/gomode.json", "")
				t.Cleanup(func() {
					if err := discovery.Body.Close(); err != nil {
						t.Error(err)
					}
				})
				var manifest gomode.Settings
				if err := json.UnmarshalRead(discovery.Body, &manifest); err != nil {
					t.Fatal(err)
				}
				if v := manifest.WebShell.VoiceGateway; v.URL != "https://voice.example.com" || v.TokenEndpoint != "/api/mddb/v1/gomode/voice/token" || !v.AuthRequired {
					t.Fatalf("discovery: %+v", v)
				}
				anonymous := request(method, voiceTokenEndpoint, "")
				t.Cleanup(func() {
					if err := anonymous.Body.Close(); err != nil {
						t.Error(err)
					}
				})
				if anonymous.StatusCode != http.StatusUnauthorized {
					t.Fatalf("anonymous: %d", anonymous.StatusCode)
				}
				res := request(method, voiceTokenEndpoint, auth.Token)
				t.Cleanup(func() {
					if err := res.Body.Close(); err != nil {
						t.Error(err)
					}
				})
				if res.StatusCode != http.StatusOK {
					t.Fatalf("token status: %d", res.StatusCode)
				}
				if res.Header.Get("Cache-Control") != "no-store" {
					t.Fatal("token response is cacheable")
				}
				var svc voicev3.ServiceAuthorization
				if err := json.UnmarshalRead(res.Body, &svc); err != nil {
					t.Fatal(err)
				}
				if svc.Kind != "mddb" || svc.InstanceID != "mddb-test" || svc.BaseURL != ts.URL || svc.Token == auth.Token {
					t.Fatalf("service authorization: %+v", svc)
				}
				user, err := env.services.User.GetByEmail("voice-external@example.com")
				if err != nil {
					t.Fatal(err)
				}
				if mode == "scoped" {
					claims, err := gomode.VerifyServiceScopedToken(svc.Token, public, gomode.ScopedTokenAudience)
					if err != nil {
						t.Fatal(err)
					}
					if claims.Subject != user.ID.String() || claims.BackendOrigin != ts.URL || claims.ServiceKind != "mddb" || claims.ServiceInstanceID != "mddb-test" || len(claims.Capabilities) != 1 || claims.Capabilities[0] != "voice.session" || time.Until(claims.Expiry.AsTime()) > 5*time.Minute {
						t.Fatalf("claims: %+v", claims)
					}
					if _, err := gomode.VerifyServiceScopedToken(svc.Token, public, "mddb"); err == nil {
						t.Fatal("voice token accepted for other audience")
					}
				} else {
					verifier := oauthverify.New(nil)
					claims, err := verifier.Verify(t.Context(), svc.Token, ts.URL, "voice-gateway", "voice.session")
					if err != nil {
						t.Fatal(err)
					}
					if claims.Subject != user.ID.String() || len(claims.Scopes) != 1 || time.Until(claims.Expiry) > 5*time.Minute {
						t.Fatalf("claims: %+v", claims)
					}
					if _, err := verifier.Verify(t.Context(), svc.Token, ts.URL, "mddb", "voice.session"); err == nil {
						t.Fatal("voice token accepted for other audience")
					}
					if _, err := verifier.Verify(t.Context(), svc.Token, ts.URL, "voice-gateway", "mcp"); err == nil {
						t.Fatal("voice token accepted for other scope")
					}
				}
				embedded := request("GET", "/api/voicegateway/v3/voice/choices", auth.Token)
				t.Cleanup(func() {
					if err := embedded.Body.Close(); err != nil {
						t.Error(err)
					}
				})
				if embedded.StatusCode != http.StatusNotFound {
					t.Fatalf("embedded choices in external mode: got %d, want 404", embedded.StatusCode)
				}
			})
		}
	}
}
