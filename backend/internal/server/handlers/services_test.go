// Tests workspace creation that releases its slot on failure, and the lifecycle of background work owned by handler services.

package handlers

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SherClockHolmes/webpush-go"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/storage"
	"github.com/maruel/mddb/backend/internal/storage/content"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
)

//nolint:paralleltest,tparallel // Subtests share one fixture and run as ordered steps.
func TestServices(t *testing.T) {
	t.Parallel()

	t.Run("createWorkspace", func(t *testing.T) {
		dir := t.TempDir()
		orgs, err := identity.NewOrganizationService(filepath.Join(dir, "organizations.jsonl"), nil)
		if err != nil {
			t.Fatal(err)
		}
		workspaces, err := identity.NewWorkspaceService(filepath.Join(dir, "workspaces.jsonl"), orgs, nil)
		if err != nil {
			t.Fatal(err)
		}
		members, err := identity.NewWorkspaceMembershipService(filepath.Join(dir, "ws_memberships.jsonl"), workspaces, orgs, nil)
		if err != nil {
			t.Fatal(err)
		}
		settings := storage.NewServerSettings(&storagev1.ServerConfig{Quotas: storage.DefaultServerQuotas(false)})
		fs, err := content.NewFileStoreService(dir, git.NewManager(dir, "test", "test@test.com"), workspaces, orgs, settings, func(err error) { t.Errorf("server shutdown: %v", err) })
		if err != nil {
			t.Fatal(err)
		}
		svc := &Services{FileStore: fs, Organization: orgs, Workspace: workspaces, WSMembership: members}
		cfg := &Config{ServerSettings: settings}
		org, err := orgs.Create(t.Context(), "Org", "owner@example.com", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := orgs.Modify(org.ID, func(o *identityv1.Organization) error { o.Quotas.MaxWorkspacesPerOrg = 1; return nil }); err != nil {
			t.Fatal(err)
		}
		owner := &identityv1.User{ID: ksid.NewID()}
		// A failure after admission deletes the row and storage, releasing the slot.
		released := func(t *testing.T) {
			if n := workspaces.CountByOrg(org.ID); n != 0 {
				t.Fatalf("failed creation kept %d workspaces", n)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if _, err := ksid.Parse(e.Name()); err == nil && e.IsDir() {
					t.Fatalf("failed creation kept storage %s", e.Name())
				}
			}
		}
		t.Run("canceled initialization releases its slot", func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := svc.createWorkspace(ctx, cfg, org.ID, owner, "Canceled"); err == nil {
				t.Fatal("canceled creation succeeded")
			}
			released(t)
		})
		t.Run("refused membership releases its slot", func(t *testing.T) {
			if _, err := svc.createWorkspace(t.Context(), cfg, org.ID, &identityv1.User{}, "Ownerless"); err == nil {
				t.Fatal("ownerless creation succeeded")
			}
			released(t)
		})
		t.Run("the released slot admits a workspace", func(t *testing.T) {
			ws, err := svc.createWorkspace(t.Context(), cfg, org.ID, owner, "Kept")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := members.Get(owner.ID, ws.ID); err != nil {
				t.Fatal(err)
			}
			_, err = svc.createWorkspace(t.Context(), cfg, org.ID, owner, "Over")
			if q, ok := errors.AsType[*identity.QuotaError](err); !ok || *q != (identity.QuotaError{Resource: identity.QuotaResourceWorkspacesPerOrg, Limit: 1}) {
				t.Fatalf("full organization: %v", err)
			}
		})
	})
	t.Run("Emit", func(t *testing.T) {
		t.Run("pushes only to subscriptions of active logins", func(t *testing.T) {
			dir := t.TempDir()
			users, err := identity.NewUserService(filepath.Join(dir, "users.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := identity.NewSessionService(filepath.Join(dir, "sessions.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			notifications, err := identity.NewNotificationService(filepath.Join(dir, "notifications.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			push, err := identity.NewPushSubscriptionService(filepath.Join(dir, "push.jsonl"), nil)
			if err != nil {
				t.Fatal(err)
			}
			svc := &Services{User: users, Session: sessions, Notification: notifications, PushSubscription: push}
			user, err := users.Create("member@example.com", "member-password", "Member", 0)
			if err != nil {
				t.Fatal(err)
			}
			login := func(t *testing.T) ksid.ID {
				session, err := sessions.Create(user.ID, ksid.NewID().String(), "", "", "", apidto.FromTime(time.Now().Add(time.Hour)), 0)
				if err != nil {
					t.Fatal(err)
				}
				return session.ID
			}
			delivered := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				delivered <- r.URL.Path
				w.WriteHeader(http.StatusCreated)
			}))
			t.Cleanup(server.Close)
			key, err := ecdh.P256().GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			p256dh := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
			auth := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef"))
			if _, err := push.Create(user.ID, login(t), server.URL+"/active", p256dh, auth); err != nil {
				t.Fatal(err)
			}
			revoked := login(t)
			if _, err := push.Create(user.ID, revoked, server.URL+"/revoked", p256dh, auth); err != nil {
				t.Fatal(err)
			}
			if err := sessions.Revoke(revoked); err != nil {
				t.Fatal(err)
			}
			private, public, err := webpush.GenerateVAPIDKeys()
			if err != nil {
				t.Fatal(err)
			}

			svc.Emit(t.Context(), &vapidKeys{Public: public, Private: private}, user.ID, identityv1.NotifMemberRemoved, "Removed", "", "", 0)
			select {
			case path := <-delivered:
				if path != "/active" {
					t.Fatalf("delivered to %s, want the active login's browser", path)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no delivery")
			}
			// StopBackground cancels, then waits for the delivery loop to finish.
			if err := svc.StopBackground(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(delivered) != 0 {
				t.Fatalf("also delivered to %s", <-delivered)
			}
			var kept []string
			for sub := range push.ListByUser(user.ID) {
				kept = append(kept, strings.TrimPrefix(sub.Endpoint, server.URL))
			}
			if !slices.Equal(kept, []string{"/active"}) {
				t.Fatalf("kept %v, want the revoked login's subscription deleted", kept)
			}
		})
	})
	t.Run("StopBackground", func(t *testing.T) {
		t.Run("valid", func(t *testing.T) {
			var svc Services
			started := make(chan struct{})
			finished := make(chan struct{})
			if !svc.StartBackground(t.Context(), time.Minute, func(ctx context.Context) {
				close(started)
				<-ctx.Done()
				close(finished)
			}) {
				t.Fatal("work rejected before shutdown")
			}
			<-started
			if err := svc.StopBackground(t.Context()); err != nil {
				t.Fatal(err)
			}
			select {
			case <-finished:
			default:
				t.Fatal("shutdown returned before work finished")
			}
			if svc.StartBackground(t.Context(), time.Minute, func(context.Context) {}) {
				t.Fatal("work accepted after shutdown")
			}
		})
		t.Run("error", func(t *testing.T) {
			var svc Services
			release := make(chan struct{})
			if !svc.StartBackground(t.Context(), time.Minute, func(context.Context) { <-release }) {
				t.Fatal("work rejected before shutdown")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := svc.StopBackground(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("StopBackground: got %v, want context.Canceled", err)
			}
			close(release)
			if err := svc.StopBackground(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	})
}
