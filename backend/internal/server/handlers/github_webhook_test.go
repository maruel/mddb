// Tests for GitHub webhook handler: signature verification and push event processing.

package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

func TestVerifyWebhookSignature(t *testing.T) {
	t.Parallel()

	secret := "test-secret"
	body := []byte(`{"action":"push"}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	validSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		if !verifyWebhookSignature(body, validSig, secret) {
			t.Fatal("expected valid signature")
		}
	})

	t.Run("wrong_secret", func(t *testing.T) {
		t.Parallel()

		if verifyWebhookSignature(body, validSig, "wrong") {
			t.Fatal("expected invalid signature")
		}
	})

	t.Run("missing_prefix", func(t *testing.T) {
		t.Parallel()

		if verifyWebhookSignature(body, "abc123", secret) {
			t.Fatal("expected invalid without sha256= prefix")
		}
	})

	t.Run("invalid_hex", func(t *testing.T) {
		t.Parallel()

		if verifyWebhookSignature(body, "sha256=not-valid-hex!", secret) {
			t.Fatal("expected invalid for bad hex")
		}
	})

	t.Run("wrong_body", func(t *testing.T) {
		t.Parallel()

		if verifyWebhookSignature([]byte("different"), validSig, secret) {
			t.Fatal("expected invalid for different body")
		}
	})
}

func TestGitHubWebhookHandler(t *testing.T) {
	t.Parallel()

	t.Run("HandleWebhook", func(t *testing.T) {
		t.Parallel()

		t.Run("method not allowed", func(t *testing.T) {
			t.Parallel()

			h := &GitHubWebhookHandler{}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/mddb/v1/webhooks/github", http.NoBody)
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusMethodNotAllowed {
				t.Fatalf("expected 405, got %d", w.Code)
			}
		})

		t.Run("invalid signature", func(t *testing.T) {
			t.Parallel()

			h := &GitHubWebhookHandler{WebhookSecret: "secret"}
			body := `{"repository":{"full_name":"org/repo"}}`
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(body))
			req.Header.Set("X-Hub-Signature-256", "sha256=invalid")
			req.Header.Set("X-Github-Event", "push")
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", w.Code)
			}
		})

		t.Run("non push event", func(t *testing.T) {
			t.Parallel()

			h := &GitHubWebhookHandler{}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(`{}`))
			req.Header.Set("X-Github-Event", "ping")
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", w.Code)
			}
			if !strings.Contains(w.Body.String(), `"action":"ignored"`) {
				t.Fatalf("expected ignored action, got %s", w.Body.String())
			}
		})

		t.Run("invalid JSON", func(t *testing.T) {
			t.Parallel()

			h := &GitHubWebhookHandler{}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(`not json`))
			req.Header.Set("X-Github-Event", "push")
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d", w.Code)
			}
		})

		t.Run("missing repo name", func(t *testing.T) {
			t.Parallel()

			h := &GitHubWebhookHandler{}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(`{"repository":{}}`))
			req.Header.Set("X-Github-Event", "push")
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d", w.Code)
			}
		})

		t.Run("push no match", func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			h, _ := setupWebhookHandler(t, tmpDir, "")

			body := `{"repository":{"full_name":"other/repo"}}`
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(body))
			req.Header.Set("X-Github-Event", "push")
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", w.Code)
			}
			if !strings.Contains(w.Body.String(), `"matched_workspaces":0`) {
				t.Fatalf("expected 0 matches, got %s", w.Body.String())
			}
		})

		t.Run("push with signature", func(t *testing.T) {
			t.Parallel()

			tmpDir := t.TempDir()
			secret := "webhook-secret"
			h, _ := setupWebhookHandler(t, tmpDir, secret)

			body := []byte(`{"repository":{"full_name":"other/repo"}}`)
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write(body)
			sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(string(body)))
			req.Header.Set("X-Github-Event", "push")
			req.Header.Set("X-Hub-Signature-256", sig)
			w := httptest.NewRecorder()

			h.HandleWebhook(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d", w.Code)
			}
		})

		t.Run("shutting down", func(t *testing.T) {
			t.Parallel()

			h, orgID := setupWebhookHandler(t, t.TempDir(), "")
			ws, err := h.WsSvc.Create(t.Context(), orgID, "workspace", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.WsSvc.Modify(ws.ID, func(ws *identityv1.Workspace) error {
				ws.GitRemote.RepoOwner = "org"
				ws.GitRemote.RepoName = "repo"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := h.Services.StopBackground(t.Context()); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mddb/v1/webhooks/github", strings.NewReader(`{"repository":{"full_name":"org/repo"}}`))
			req.Header.Set("X-Github-Event", "push")
			w := httptest.NewRecorder()
			h.HandleWebhook(w, req)
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("got status %d, want 503", w.Code)
			}
		})
	})
}

// setupWebhookHandler creates a GitHubWebhookHandler with a real
// WorkspaceService for testing, and an organization for its workspaces.
func setupWebhookHandler(t *testing.T, tmpDir, secret string) (*GitHubWebhookHandler, ksid.ID) {
	orgSvc, err := identity.NewOrganizationService(filepath.Join(tmpDir, "organizations.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	org, err := orgSvc.Create(t.Context(), "Org", "owner@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	wsSvc, err := identity.NewWorkspaceService(filepath.Join(tmpDir, "workspaces.jsonl"), orgSvc, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &GitHubWebhookHandler{
		WebhookSecret: secret,
		WsSvc:         wsSvc,
		Services:      &Services{},
	}, org.ID
}
