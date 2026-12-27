// Tests for authentication handlers.

package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"

	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	"golang.org/x/crypto/bcrypt"
)

func TestAuthHandler(t *testing.T) {
	t.Parallel()

	t.Run("VerifyEmailRedirect", func(t *testing.T) {
		t.Parallel()

		// newEnv returns a handler with email verification and a token for the
		// caller.
		newEnv := func(t *testing.T) (*oauthTestEnv, *AuthHandler, *identityv1.EmailVerification) {
			e := newOAuthTestEnv(t, "http://localhost:8080")
			var err error
			e.svc.EmailVerif, err = identity.NewEmailVerificationService(filepath.Join(e.dir, "db", "email_verifications.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			verification, err := e.svc.EmailVerif.Create(e.caller.ID, e.caller.Email)
			if err != nil {
				t.Fatal(err)
			}
			return e, NewAuthHandler(e.svc, e.h.cfg), verification
		}
		verify := func(t *testing.T, h *AuthHandler, query string) string {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/mddb/v1/auth/email/verify"+query, http.NoBody)
			w := httptest.NewRecorder()
			h.VerifyEmailRedirect(w, r)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want %d", w.Code, http.StatusSeeOther)
			}
			return w.Header().Get("Location")
		}
		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			e, h, verification := newEnv(t)
			if err := os.WriteFile(filepath.Join(e.dir, ".git", "index.lock"), []byte("test owns lock"), 0o600); err != nil {
				t.Fatal(err)
			}
			// The redirect names the verified account, which need not be the
			// browser's session.
			if got, want := verify(t, h, "?token="+verification.Token), "/verify-email?email_verified="+e.caller.ID.String(); got != want {
				t.Fatalf("Location = %q, want %q", got, want)
			}
			if u := e.get(t, e.caller); !u.EmailVerified {
				t.Fatal("email was not persisted as verified")
			}
			if _, err := e.svc.EmailVerif.GetByToken(verification.Token); err == nil {
				t.Fatal("verification token remains usable")
			}
		})
		t.Run("error", func(t *testing.T) {
			t.Parallel()

			const prefix = "/verify-email?error="
			t.Run("missing token", func(t *testing.T) {
				t.Parallel()

				_, h, _ := newEnv(t)
				if got, want := verify(t, h, ""), prefix+"MISSING_FIELD"; got != want {
					t.Fatalf("Location = %q, want %q", got, want)
				}
			})
			t.Run("unknown token", func(t *testing.T) {
				t.Parallel()

				_, h, _ := newEnv(t)
				if got, want := verify(t, h, "?token=guess"), prefix+"NOT_FOUND"; got != want {
					t.Fatalf("Location = %q, want %q", got, want)
				}
			})
			t.Run("used token", func(t *testing.T) {
				t.Parallel()

				_, h, verification := newEnv(t)
				verify(t, h, "?token="+verification.Token)
				if got, want := verify(t, h, "?token="+verification.Token), prefix+"NOT_FOUND"; got != want {
					t.Fatalf("Location = %q, want %q", got, want)
				}
			})
			t.Run("expired token", func(t *testing.T) {
				t.Parallel()

				e, h, _ := newEnv(t)
				// A token created in a synctest bubble expires 24 hours after
				// the bubble's epoch in 2000, long before the real clock.
				var verification *identityv1.EmailVerification
				synctest.Test(t, func(t *testing.T) {
					var err error
					if verification, err = e.svc.EmailVerif.Create(e.caller.ID, e.caller.Email); err != nil {
						t.Fatal(err)
					}
				})
				if got, want := verify(t, h, "?token="+verification.Token), prefix+"EXPIRED"; got != want {
					t.Fatalf("Location = %q, want %q", got, want)
				}
				if u := e.get(t, e.caller); u.EmailVerified {
					t.Fatal("expired token verified the email")
				}
			})
			t.Run("changed email", func(t *testing.T) {
				t.Parallel()

				e, h, verification := newEnv(t)
				if _, err := e.svc.User.Modify(e.caller.ID, func(u *identityv1.User) error {
					u.Email = "changed@example.com"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if got, want := verify(t, h, "?token="+verification.Token), prefix+"CONFLICT"; got != want {
					t.Fatalf("Location = %q, want %q", got, want)
				}
				if u := e.get(t, e.caller); u.EmailVerified {
					t.Fatal("token verified a changed email")
				}
			})
			t.Run("not configured", func(t *testing.T) {
				t.Parallel()

				e := newOAuthTestEnv(t, "http://localhost:8080")
				if got, want := verify(t, NewAuthHandler(e.svc, e.h.cfg), "?token=guess"), prefix+"NOT_IMPLEMENTED"; got != want {
					t.Fatalf("Location = %q, want %q", got, want)
				}
			})
		})
	})
	t.Run("RejectVerifyEmail", func(t *testing.T) {
		t.Parallel()

		e := newOAuthTestEnv(t, "http://localhost:8080")
		h := NewAuthHandler(e.svc, e.h.cfg)
		for _, tc := range []struct {
			err  error
			want string
		}{
			{dto.RateLimited(12), "RATE_LIMITED"},
			{errors.New("not a dto.Error"), "INTERNAL_ERROR"},
		} {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/mddb/v1/auth/email/verify?token=guess", http.NoBody)
			w := httptest.NewRecorder()
			h.RejectVerifyEmail(w, r, tc.err)
			if want := "/verify-email?error=" + tc.want; w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
				t.Errorf("%v: %d %q, want %q", tc.err, w.Code, w.Header().Get("Location"), want)
			}
		}
	})
	t.Run("Register", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		tempDir := t.TempDir()

		userService, err := identity.NewUserService(filepath.Join(tempDir, "users.jsonl"), nil)
		if err != nil {
			t.Fatalf("NewUserService failed: %v", err)
		}
		userService.SetBcryptCostForTesting(bcrypt.MinCost)

		orgService, err := identity.NewOrganizationService(filepath.Join(tempDir, "organizations.jsonl"), nil)
		if err != nil {
			t.Fatalf("NewOrganizationService failed: %v", err)
		}

		wsService, err := identity.NewWorkspaceService(filepath.Join(tempDir, "workspaces.jsonl"), orgService, nil)
		if err != nil {
			t.Fatalf("NewWorkspaceService failed: %v", err)
		}

		orgMemService, err := identity.NewOrganizationMembershipService(filepath.Join(tempDir, "org_memberships.jsonl"), userService, orgService, nil)
		if err != nil {
			t.Fatalf("NewOrganizationMembershipService failed: %v", err)
		}

		wsMemService, err := identity.NewWorkspaceMembershipService(filepath.Join(tempDir, "ws_memberships.jsonl"), wsService, orgService, nil)
		if err != nil {
			t.Fatalf("NewWorkspaceMembershipService failed: %v", err)
		}

		sessionService, err := identity.NewSessionService(filepath.Join(tempDir, "sessions.jsonl"), nil)
		if err != nil {
			t.Fatalf("NewSessionService failed: %v", err)
		}

		gitMgr := git.NewManager(tempDir, "test", "test@test.com")

		serverQuotas := storage.DefaultResourceQuotas()
		fileStore, err := content.NewFileStoreService(tempDir, gitMgr, wsService, orgService, storage.NewServerSettings(&storagev1.ServerConfig{Quotas: storagev1.ServerQuotas{ResourceQuotas: serverQuotas}}), func(err error) { t.Errorf("server shutdown: %v", err) })
		if err != nil {
			t.Fatalf("NewFileStore failed: %v", err)
		}

		svc := &Services{
			FileStore:     fileStore,
			User:          userService,
			Organization:  orgService,
			Workspace:     wsService,
			OrgMembership: orgMemService,
			WSMembership:  wsMemService,
			Session:       sessionService,
			EmailVerif:    nil,
			Email:         nil,
		}

		cfg := &Config{
			ServerSettings: storage.NewServerSettings(&storagev1.ServerConfig{
				JWTSecret: []byte("test-secret-key-32-bytes-long!!!"),
			}),
			BaseURL: "http://localhost:8080",
		}
		authHandler := NewAuthHandler(svc, cfg)

		// Register Joe - should not create organization (frontend handles that)
		req1 := &dto.RegisterRequest{
			Email:    "joe@example.com",
			Password: "password",
			Name:     "Joe",
		}
		resp1, err := authHandler.Register(ctx, req1)
		if err != nil {
			t.Fatalf("Failed to register Joe: %v", err)
		}

		if resp1.User.Name != "Joe" {
			t.Errorf("Expected name Joe, got %s", resp1.User.Name)
		}

		// New users should have no org/workspace memberships
		if len(resp1.User.Organizations) != 0 {
			t.Errorf("Expected Joe to have no org memberships after registration, got %d", len(resp1.User.Organizations))
		}
		if len(resp1.User.Workspaces) != 0 {
			t.Errorf("Expected Joe to have no workspace memberships after registration, got %d", len(resp1.User.Workspaces))
		}

		// Register Alice
		req2 := &dto.RegisterRequest{
			Email:    "alice@example.com",
			Password: "password",
			Name:     "Alice",
		}
		resp2, err := authHandler.Register(ctx, req2)
		if err != nil {
			t.Fatalf("Failed to register Alice: %v", err)
		}

		if resp2.User.Name != "Alice" {
			t.Errorf("Expected name Alice, got %s", resp2.User.Name)
		}

		// Alice should also have no memberships
		if len(resp2.User.Organizations) != 0 {
			t.Errorf("Expected Alice to have no org memberships after registration, got %d", len(resp2.User.Organizations))
		}

		// Verify token is returned
		if resp1.Token == "" {
			t.Error("Expected Joe to receive a token")
		}
		if resp2.Token == "" {
			t.Error("Expected Alice to receive a token")
		}
	})
}
