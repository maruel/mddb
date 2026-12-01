// Tests workspace event frames, heartbeats, write bounds, the connection cap, and the end of streams whose access changed.

package handlers

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/mddb/backend/internal/storage/identity"
	"golang.org/x/crypto/bcrypt"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/server/sse"
)

func TestSSEHandler(t *testing.T) {
	t.Run("ServeHTTP", func(t *testing.T) {
		t.Run("no user", func(t *testing.T) {
			h := &SSEHandler{
				Svc: &Services{Broker: sse.NewBroker()},
			}
			r := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/abc/events", http.NoBody)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("want 401, got %d", w.Code)
			}
		})

		t.Run("invalid workspace ID", func(t *testing.T) {
			f := newSSEFixture(t)
			r := f.request(t.Context())
			r.SetPathValue("wsID", "!")
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, r)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("want 400, got %d", w.Code)
			}
		})

		t.Run("connection cap asks to retry after a keep-alive", func(t *testing.T) {
			f := newSSEFixture(t)
			for {
				if _, err := f.svc.Broker.Subscribe(t.Context(), f.wsID, f.user.ID, &sse.EventInterest{All: true}); err != nil {
					break
				}
			}
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, f.request(t.Context()))
			if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "30" {
				t.Fatalf("status %d, Retry-After %q; want 429 with 30", w.Code, w.Header().Get("Retry-After"))
			}
		})

		t.Run("inactive session", func(t *testing.T) {
			f := newSSEFixture(t)
			if err := f.svc.Session.Revoke(f.session.ID); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, f.request(t.Context()))
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("want 401, got %d", w.Code)
			}
		})

		t.Run("streams event", func(t *testing.T) {
			f := newSSEFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			w, done := f.serve(t, ctx)
			f.waitFlush(t, w, "initial server frame")
			want := dto.WorkspaceEvent{
				Type:     dto.EventNodeUpdated,
				NodeID:   ksid.NewID(),
				ActorID:  ksid.NewID(),
				Modified: apitime.Now(),
			}
			f.svc.Broker.Publish(f.wsID, &want)
			f.waitFlush(t, w, "workspace frame")
			cancel()
			waitDone(t, done)

			// A client disconnect writes no access frame: the stream holds the
			// server event, then the workspace change as an unnamed message.
			frames := strings.Split(strings.TrimSuffix(w.Body(), "\n\n"), "\n\n")
			if len(frames) != 2 || frames[0] != "event: server\ndata: {\"revision\":\"test-revision\",\"heartbeat_interval\":30}" {
				t.Fatalf("frames = %q, want the server event and one message", frames)
			}
			id, data, ok := strings.Cut(frames[1], "\ndata: ")
			if !ok || !strings.HasPrefix(id, "id: ") || strings.Contains(id, "\n") {
				t.Fatalf("message frame = %q, want an id and data only", frames[1])
			}
			var got dto.WorkspaceEvent
			if err := json.Unmarshal([]byte(data), &got); err != nil {
				t.Fatal(err)
			}
			if got.Type != want.Type || got.NodeID != want.NodeID || got.ActorID != want.ActorID {
				t.Fatalf("event = %+v, want %+v", got, want)
			}
			ct := w.Header().Get("Content-Type")
			if ct != "text/event-stream" {
				t.Fatalf("want Content-Type text/event-stream, got %s", ct)
			}
		})

		t.Run("observable heartbeat", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newSSEFixture(t)
				ctx, cancel := context.WithCancel(t.Context())
				w, done := f.serve(t, ctx)
				synctest.Wait()
				time.Sleep(30 * time.Second)
				synctest.Wait()
				cancel()
				<-done
				synctest.Wait()
				want := "event: server\ndata: {\"revision\":\"test-revision\",\"heartbeat_interval\":30}\n\nevent: heartbeat\ndata: {}\n\n"
				if got := w.Body(); got != want {
					t.Fatalf("frames = %q, want %q", got, want)
				}
				// Reclaim every screen admission slot before cleanup cancels the
				// replacement feeds. A retained heartbeat subscription consumes one.
				admission, stop := context.WithCancel(t.Context())
				t.Cleanup(stop)
				for range 5 {
					if _, err := f.svc.Broker.Subscribe(admission, f.wsID, f.user.ID, &sse.EventInterest{All: true}); err != nil {
						t.Fatalf("heartbeat retained screen admission: %v", err)
					}
				}
			})
		})

		t.Run("revocation", func(t *testing.T) {
			// Each change ends the stream with an access frame and no later event.
			for _, change := range []string{"workspace membership", "organization membership", "role", "session"} {
				t.Run(change, func(t *testing.T) {
					for _, idle := range []bool{false, true} {
						name := "event"
						if idle {
							name = "idle"
						}
						t.Run(name, func(t *testing.T) {
							synctest.Test(t, func(t *testing.T) {
								f := newSSEFixture(t)
								w, done := f.serve(t, t.Context())
								synctest.Wait()
								f.change(t, change)
								synctest.Wait()
								if !idle {
									f.svc.Broker.Publish(f.wsID, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated, NodeID: ksid.NewID(), Modified: apitime.Now()})
								}
								// A session ends at once; memberships at the next delivery.
								if change != "session" && idle {
									time.Sleep(heartbeatInterval)
								}
								<-done
								want := "event: server\ndata: {\"revision\":\"test-revision\",\"heartbeat_interval\":30}\n\nevent: access\ndata: {}\n\n"
								if got := w.Body(); got != want {
									t.Fatalf("frames = %q, want %q", got, want)
								}
							})
						})
					}
				})
			}
		})

		t.Run("login expiry", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The stream stays open, one heartbeat per interval, until the login
				// expires, then ends with access.
				f := newSSEFixture(t)
				life := time.Until(f.session.ExpiresAt.AsTime())
				w, done := f.serve(t, t.Context())
				time.Sleep(life)
				<-done
				var events []string
				for frame := range strings.SplitSeq(strings.TrimSuffix(w.Body(), "\n\n"), "\n\n") {
					name, _, _ := strings.Cut(frame, "\n")
					events = append(events, strings.TrimPrefix(name, "event: "))
				}
				// A tick that ties with the expiry instant may not be written.
				heartbeats := int(life/heartbeatInterval) - 1
				if len(events) < heartbeats+2 || events[0] != "server" || events[len(events)-1] != "access" {
					t.Fatalf("events = %q, want server, at least %d heartbeats, then access", events, heartbeats)
				}
				for i, name := range events[1 : len(events)-1] {
					if name != "heartbeat" {
						t.Fatalf("event %d = %q, want heartbeat", i+1, name)
					}
				}
			})
		})

		t.Run("bounds writes", func(t *testing.T) {
			f := newSSEFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			r := f.request(ctx)
			w := &deadlineRecorder{flushRecorder: newFlushRecorder()}

			done := make(chan struct{})
			var wg sync.WaitGroup
			t.Cleanup(func() { cancel(); wg.Wait() })
			wg.Go(func() {
				f.handler.ServeHTTP(w, r)
				close(done)
			})
			f.waitFlush(t, w.flushRecorder, "initial server frame")
			cancel()
			waitDone(t, done)

			got := w.Deadlines()
			if len(got) < 2 {
				t.Fatalf("got %d write deadlines, want a bounded write followed by a clear", len(got))
			}
			if got[0].IsZero() {
				t.Error("the revision write has no deadline")
			}
			if !got[len(got)-1].IsZero() {
				t.Error("the write deadline is not cleared after the flush")
			}
		})
	})
}

// sseFixture is a viewer of one workspace through organization membership,
// with a live login session, as the router admits a workspace stream.
type sseFixture struct {
	handler *SSEHandler
	svc     *Services
	wsID    ksid.ID
	user    *identityv1.User
	session *identityv1.Session
}

func newSSEFixture(t *testing.T) *sseFixture {
	tables := t.TempDir()
	users, err := identity.NewUserService(filepath.Join(tables, "users.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	users.SetBcryptCostForTesting(bcrypt.MinCost)
	orgs, err := identity.NewOrganizationService(filepath.Join(tables, "orgs.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	workspaces, err := identity.NewWorkspaceService(filepath.Join(tables, "workspaces.jsonl"), orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	orgMembers, err := identity.NewOrganizationMembershipService(filepath.Join(tables, "org_memberships.jsonl"), users, orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	wsMembers, err := identity.NewWorkspaceMembershipService(filepath.Join(tables, "ws_memberships.jsonl"), workspaces, orgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := identity.NewSessionService(filepath.Join(tables, "sessions.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	user, err := users.Create("viewer@example.com", "Pass1234", "Viewer", 0)
	if err != nil {
		t.Fatal(err)
	}
	org, err := orgs.Create(ctx, "Org", "billing@example.com", 0)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.Create(ctx, org.ID, "Workspace", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orgMembers.Create(user.ID, org.ID, identityv1.OrgRoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := wsMembers.Create(user.ID, ws.ID, identityv1.WSRoleViewer); err != nil {
		t.Fatal(err)
	}
	session, err := sessions.Create(user.ID, "token-hash", "test", "127.0.0.1", "", apitime.FromTime(time.Now().Add(time.Hour)), 0)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Services{User: users, Organization: orgs, Workspace: workspaces, OrgMembership: orgMembers, WSMembership: wsMembers, Session: sessions, Broker: sse.NewBroker()}
	return &sseFixture{handler: &SSEHandler{Svc: svc, Cfg: &Config{Revision: "test-revision"}}, svc: svc, wsID: ws.ID, user: user, session: session}
}

// request builds the authenticated workspace stream request that the router's
// raw wrapper hands to the handler.
func (f *sseFixture) request(ctx context.Context) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/workspaces/"+f.wsID.String()+"/events", http.NoBody)
	r.SetPathValue("wsID", f.wsID.String())
	return r.WithContext(reqctx.WithSession(reqctx.WithUser(ctx, f.user), f.session))
}

// serve runs the stream until ctx ends or the server ends it; done closes
// when the handler returns.
func (f *sseFixture) serve(t *testing.T, ctx context.Context) (w *flushRecorder, done <-chan struct{}) {
	w = newFlushRecorder()
	r := f.request(ctx)
	returned := make(chan struct{})
	var wg sync.WaitGroup
	t.Cleanup(wg.Wait)
	wg.Go(func() {
		defer close(returned)
		f.handler.ServeHTTP(w, r)
	})
	return w, returned
}

func (f *sseFixture) waitFlush(t *testing.T, w *flushRecorder, frame string) {
	select {
	case <-w.flushed:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s missing", frame)
	}
}

// change removes the access named by change, or downgrades the role.
func (f *sseFixture) change(t *testing.T, change string) {
	ws, err := f.svc.Workspace.Get(f.wsID)
	if err != nil {
		t.Fatal(err)
	}
	switch change {
	case "workspace membership":
		m, err := f.svc.WSMembership.Get(f.user.ID, f.wsID)
		if err == nil {
			err = f.svc.WSMembership.Delete(m.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
	case "organization membership":
		m, err := f.svc.OrgMembership.Get(f.user.ID, ws.OrganizationID)
		if err == nil {
			err = f.svc.OrgMembership.Delete(m.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
	case "role":
		m, err := f.svc.WSMembership.Get(f.user.ID, f.wsID)
		if err == nil {
			_, err = f.svc.WSMembership.Modify(m.ID, func(m *identityv1.WorkspaceMembership) error { m.Role = identityv1.WSRoleEditor; return nil })
		}
		if err != nil {
			t.Fatal(err)
		}
	case "session":
		if err := f.svc.Session.Revoke(f.session.ID); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown change %q", change)
	}
}

func waitDone(t *testing.T, done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE handler did not stop")
	}
}

// deadlineRecorder records the write deadlines the handler sets.
type deadlineRecorder struct {
	*flushRecorder

	deadlines []time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deadlines = append(d.deadlines, t)
	return nil
}

func (d *deadlineRecorder) Deadlines() []time.Time {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return append([]time.Time(nil), d.deadlines...)
}

// flushRecorder implements http.ResponseWriter and http.Flusher for testing SSE.
type flushRecorder struct {
	*httptest.ResponseRecorder

	mu      sync.RWMutex
	flushed chan struct{}
}

func newFlushRecorder() *flushRecorder {
	return &flushRecorder{ResponseRecorder: httptest.NewRecorder(), flushed: make(chan struct{}, 2)}
}

func (f *flushRecorder) Flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ResponseRecorder.Flush()
	select {
	case f.flushed <- struct{}{}:
	default:
	}
}

func (f *flushRecorder) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ResponseRecorder.Write(p)
}

func (f *flushRecorder) Body() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.ResponseRecorder.Body.String()
}
