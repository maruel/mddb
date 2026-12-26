// Tests workspace event frames, heartbeats, write bounds, the connection cap, and the end of streams whose access changed.

package handlers

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/mddb/backend/internal/storage/identity"
	"golang.org/x/crypto/bcrypt"

	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/server/sse"
)

func TestSSEHandler(t *testing.T) {
	t.Parallel()

	t.Run("ServeHTTP", func(t *testing.T) {
		t.Parallel()

		t.Run("no user", func(t *testing.T) {
			t.Parallel()

			h := &SSEHandler{
				Svc: &Services{Broker: sse.NewBroker()},
			}
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/mddb/v1/workspaces/abc/events", http.NoBody)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("want 401, got %d", w.Code)
			}
		})

		t.Run("invalid workspace ID", func(t *testing.T) {
			t.Parallel()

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
			t.Parallel()

			f := newSSEFixture(t)
			for {
				if _, err := f.svc.Broker.Subscribe(t.Context(), f.wsID, f.user.ID, &sse.EventInterest{All: true}, nil); err != nil {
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
			t.Parallel()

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
			t.Parallel()

			f := newSSEFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			w, done := f.serve(t, f.request(ctx))
			f.waitFlush(t, w, "initial server frame")
			want := dto.WorkspaceEvent{
				Type:     dto.EventNodeUpdated,
				NodeID:   ksid.NewID(),
				ActorID:  ksid.NewID(),
				Modified: apidto.Now(),
			}
			f.svc.Broker.Publish(f.wsID, &want)
			f.waitFlush(t, w, "workspace frame")
			cancel()
			waitDone(t, done)

			// A client disconnect writes no access frame: the stream holds the
			// retry field, the server event, then the workspace change as an
			// unnamed message whose id is its cursor.
			frames := parseFrames(t, w.Body())
			if got := frameNames(frames); !slices.Equal(got, []string{"retry", "server", "message"}) {
				t.Fatalf("frames = %q, want retry, server and one message", got)
			}
			if frames[0].retry != "1000" {
				t.Fatalf("retry = %q, want 1000", frames[0].retry)
			}
			server := decodeServer(t, frames[1])
			if server.Revision != "test-revision" || server.HeartbeatInterval.AsDuration() != heartbeatInterval || server.Resumed {
				t.Fatalf("server event = %+v", server)
			}
			var got dto.WorkspaceEvent
			if err := json.Unmarshal([]byte(frames[2].data), &got); err != nil {
				t.Fatal(err)
			}
			if got.Type != want.Type || got.NodeID != want.NodeID || got.ActorID != want.ActorID || got.ChangeID != frames[2].id || got.ChangeID == server.ChangeID {
				t.Fatalf("event = %+v with id %q, want %+v", got, frames[2].id, want)
			}
			ct := w.Header().Get("Content-Type")
			if ct != "text/event-stream" {
				t.Fatalf("want Content-Type text/event-stream, got %s", ct)
			}
		})

		t.Run("observable heartbeat", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				f := newSSEFixture(t)
				ctx, cancel := context.WithCancel(t.Context())
				w, done := f.serve(t, f.request(ctx))
				synctest.Wait()
				time.Sleep(30 * time.Second)
				synctest.Wait()
				cancel()
				<-done
				synctest.Wait()
				frames := parseFrames(t, w.Body())
				if got := frameNames(frames); !slices.Equal(got, []string{"retry", "server", "heartbeat"}) || frames[2].data != "{}" {
					t.Fatalf("frames = %+v, want retry, server and one heartbeat", frames)
				}
				// Reclaim every screen admission slot before cleanup cancels the
				// replacement feeds. A retained heartbeat subscription consumes one.
				admission, stop := context.WithCancel(t.Context())
				t.Cleanup(stop)
				for range 5 {
					if _, err := f.svc.Broker.Subscribe(admission, f.wsID, f.user.ID, &sse.EventInterest{All: true}, nil); err != nil {
						t.Fatalf("heartbeat retained screen admission: %v", err)
					}
				}
			})
		})

		t.Run("revocation", func(t *testing.T) {
			t.Parallel()

			// Each change ends the stream with an access frame and no later event.
			for _, change := range []string{"workspace membership", "organization membership", "re-admission", "role", "session"} {
				t.Run(change, func(t *testing.T) {
					t.Parallel()

					for _, idle := range []bool{false, true} {
						name := "event"
						if idle {
							name = "idle"
						}
						t.Run(name, func(t *testing.T) {
							t.Parallel()

							synctest.Test(t, func(t *testing.T) {
								f := newSSEFixture(t)
								w, done := f.serve(t, f.request(t.Context()))
								synctest.Wait()
								f.change(t, change)
								synctest.Wait()
								if !idle {
									f.svc.Broker.Publish(f.wsID, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated, NodeID: ksid.NewID(), Modified: apidto.Now()})
								}
								// A session ends at once; memberships at the next delivery.
								if change != "session" && idle {
									time.Sleep(heartbeatInterval)
								}
								<-done
								frames := parseFrames(t, w.Body())
								if got := frameNames(frames); !slices.Equal(got, []string{"retry", "server", "access"}) || frames[2].data != "{}" {
									t.Fatalf("frames = %+v, want retry, server and access", frames)
								}
							})
						})
					}
				})
			}
		})

		t.Run("login expiry", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				// The stream stays open, one heartbeat per interval, until the login
				// expires, then ends with access.
				f := newSSEFixture(t)
				life := time.Until(f.session.ExpiresAt.AsTime())
				w, done := f.serve(t, f.request(t.Context()))
				time.Sleep(life)
				<-done
				events := frameNames(parseFrames(t, w.Body()))
				// A tick that ties with the expiry instant may not be written.
				heartbeats := int(life/heartbeatInterval) - 1
				if len(events) < heartbeats+3 || events[0] != "retry" || events[1] != "server" || events[len(events)-1] != "access" {
					t.Fatalf("events = %q, want retry, server, at least %d heartbeats, then access", events, heartbeats)
				}
				for i, name := range events[2 : len(events)-1] {
					if name != "heartbeat" {
						t.Fatalf("event %d = %q, want heartbeat", i+2, name)
					}
				}
			})
		})

		t.Run("resumption", func(t *testing.T) {
			t.Parallel()

			publish := func(f *sseFixture, n int) []string {
				nodes := make([]string, 0, n)
				for range n {
					id := ksid.NewID()
					f.svc.Broker.Publish(f.wsID, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated, NodeID: id, Modified: apidto.Now()})
					nodes = append(nodes, id.String())
				}
				return nodes
			}
			t.Run("replays the missed changes, then continues live", func(t *testing.T) {
				t.Parallel()

				for _, via := range []string{"Last-Event-ID", "cursor", "Last-Event-ID over cursor"} {
					t.Run(via, func(t *testing.T) {
						t.Parallel()

						synctest.Test(t, func(t *testing.T) {
							f := newSSEFixture(t)
							first := f.open(t, "", "")
							seen := publish(f, 2)
							if got, _ := first.read(t); !slices.Equal(got, seen) {
								t.Fatalf("live = %q, want %q", got, seen)
							}
							_, cursor := first.read(t)
							first.stop()
							synctest.Wait()
							missed := publish(f, 3)
							header, query := "", ""
							switch via {
							case "Last-Event-ID":
								header = cursor
							case "cursor":
								query = cursor
							default:
								header, query = cursor, "garbage"
							}
							next := f.open(t, header, query)
							if !next.server.Resumed || next.server.ChangeID != cursor {
								t.Fatalf("server event = %+v, want resumed after %q", next.server, cursor)
							}
							live := publish(f, 1)
							if got, _ := next.read(t); !slices.Equal(got, append(missed, live...)) {
								t.Fatalf("changes = %q, want %q then %q", got, missed, live)
							}
						})
					})
				}
			})
			t.Run("a native reconnect before any change resumes", func(t *testing.T) {
				t.Parallel()

				synctest.Test(t, func(t *testing.T) {
					f := newSSEFixture(t)
					first := f.open(t, "", "")
					first.stop()
					synctest.Wait()
					missed := publish(f, 1)
					next := f.open(t, first.server.ChangeID, "")
					if got, _ := next.read(t); !next.server.Resumed || !slices.Equal(got, missed) {
						t.Fatalf("server event = %+v, changes %q, want resumed with %q", next.server, got, missed)
					}
				})
			})
			t.Run("a stream that cannot resume replays nothing", func(t *testing.T) {
				t.Parallel()

				for _, name := range []string{"none", "garbage", "another process", "older than the history", "another workspace"} {
					t.Run(name, func(t *testing.T) {
						t.Parallel()

						synctest.Test(t, func(t *testing.T) {
							f := newSSEFixture(t)
							first := f.open(t, "", "")
							cursor := first.server.ChangeID
							first.stop()
							synctest.Wait()
							epoch, rest, _ := strings.Cut(cursor, ":")
							_, seq, _ := strings.Cut(rest, ":")
							switch name {
							case "none":
								cursor = ""
							case "garbage":
								cursor = "garbage"
							case "another process":
								// A restarted server draws another epoch and restarts its
								// sequences, so the same position is foreign.
								f.svc.Broker = sse.NewBroker()
							case "older than the history":
								publish(f, 65)
							case "another workspace":
								cursor = epoch + ":" + ksid.NewID().String() + ":" + seq
							}
							publish(f, 1)
							next := f.open(t, cursor, "")
							if next.server.Resumed || next.server.ChangeID == cursor {
								t.Fatalf("server event = %+v, want a fresh stream", next.server)
							}
							if got, _ := next.read(t); len(got) != 0 {
								t.Fatalf("replayed %q", got)
							}
						})
					})
				}
			})
			t.Run("a cursor resumes only within the current admission", func(t *testing.T) {
				t.Parallel()

				// Each case replaces the membership that admits the viewer after
				// the cursor, so a live stream would not have delivered the
				// change published in between.
				for _, change := range []string{"workspace membership", "organization membership", "new member", "promotion to admin"} {
					t.Run(change, func(t *testing.T) {
						t.Parallel()

						synctest.Test(t, func(t *testing.T) {
							f := newSSEFixture(t)
							first := f.open(t, "", "")
							first.stop()
							synctest.Wait()
							publish(f, 1)
							switch change {
							case "new member":
								f.admitUser(t, "newcomer@example.com")
							case "promotion to admin":
								// Without a workspace membership, only the organization
								// role admits the viewer, from its promotion on.
								f.dropWorkspaceMembership(t)
								f.setOrgRole(t, identityv1.OrgRoleAdmin)
							default:
								f.readmit(t, change)
							}
							publish(f, 1)
							next := f.open(t, first.server.ChangeID, "")
							if got, _ := next.read(t); next.server.Resumed || len(got) != 0 {
								t.Fatalf("server event = %+v, replayed %q", next.server, got)
							}
						})
					})
				}
			})
			t.Run("a member admitted after the last change resumes from its first server event", func(t *testing.T) {
				t.Parallel()

				synctest.Test(t, func(t *testing.T) {
					f := newSSEFixture(t)
					// The first viewer's stream starts the history the change enters.
					f.open(t, "", "")
					publish(f, 1)
					f.admitUser(t, "newcomer@example.com")
					first := f.open(t, "", "")
					first.stop()
					synctest.Wait()
					missed := publish(f, 1)
					next := f.open(t, first.server.ChangeID, "")
					if got, _ := next.read(t); !next.server.Resumed || !slices.Equal(got, missed) {
						t.Fatalf("server event = %+v, changes %q, want resumed with %q", next.server, got, missed)
					}
				})
			})
			t.Run("a clock stepped backwards", func(t *testing.T) {
				t.Parallel()

				t.Run("between admission and publication still resumes", func(t *testing.T) {
					t.Parallel()

					synctest.Test(t, func(t *testing.T) {
						// The membership was written an hour before the clock
						// stepped back by an hour, so it dates after every change.
						f := newSSEFixture(t)
						f.shiftAdmission(t, time.Hour)
						first := f.open(t, "", "")
						live := publish(f, 1)
						got, cursor := first.read(t)
						if !slices.Equal(got, live) {
							t.Fatalf("live = %q, want %q", got, live)
						}
						first.stop()
						synctest.Wait()
						missed := publish(f, 1)
						next := f.open(t, cursor, "")
						if got, _ := next.read(t); !next.server.Resumed || !slices.Equal(got, missed) {
							t.Fatalf("server event = %+v, changes %q, want resumed with %q", next.server, got, missed)
						}
					})
				})
				t.Run("between publication and re-admission replays nothing", func(t *testing.T) {
					t.Parallel()

					synctest.Test(t, func(t *testing.T) {
						// The change is published while the viewer has no access; the
						// clock then steps back an hour and the viewer is admitted
						// again, so the new membership dates before the change.
						f := newSSEFixture(t)
						first := f.open(t, "", "")
						first.stop()
						synctest.Wait()
						f.dropWorkspaceMembership(t)
						publish(f, 1)
						if _, err := f.svc.WSMembership.Create(f.user.ID, f.wsID, identityv1.WSRoleViewer); err != nil {
							t.Fatal(err)
						}
						f.shiftAdmission(t, -time.Hour)
						next := f.open(t, first.server.ChangeID, "")
						if got, _ := next.read(t); next.server.Resumed || len(got) != 0 {
							t.Fatalf("server event = %+v, replayed %q", next.server, got)
						}
					})
				})
			})
			t.Run("an admin's access rests on the organization membership only", func(t *testing.T) {
				t.Parallel()

				synctest.Test(t, func(t *testing.T) {
					// A role set at creation leaves RoleVersion zero.
					f := newSSEFixture(t)
					ws, err := f.svc.Workspace.Get(f.wsID)
					if err != nil {
						t.Fatal(err)
					}
					f.admitUser(t, "admin@example.com")
					m, err := f.svc.OrgMembership.Get(f.user.ID, ws.OrganizationID)
					if err == nil {
						err = f.svc.OrgMembership.Delete(m.ID)
					}
					if err != nil {
						t.Fatal(err)
					}
					if m, err = f.svc.OrgMembership.Create(f.user.ID, ws.OrganizationID, identityv1.OrgRoleAdmin); err != nil {
						t.Fatal(err)
					}
					f.dropWorkspaceMembership(t)
					want := WorkspaceAccess{Role: identityv1.WSRoleAdmin, Grant: sse.Grant{OrgMembership: m.ID}}
					if access, apiErr := f.svc.WorkspaceAccess(f.user, f.wsID); apiErr != nil || m.RoleVersion != 0 || access != want {
						t.Fatalf("access %+v, %v; membership %+v", access, apiErr, m)
					}
					first := f.open(t, "", "")
					// A workspace membership does not admit an admin: adding one
					// neither changes Grant nor ends the open stream.
					if _, err := f.svc.WSMembership.Create(f.user.ID, f.wsID, identityv1.WSRoleViewer); err != nil {
						t.Fatal(err)
					}
					if access, apiErr := f.svc.WorkspaceAccess(f.user, f.wsID); apiErr != nil || access != want {
						t.Fatalf("access %+v, %v, want %+v", access, apiErr, want)
					}
					live := publish(f, 1)
					got, cursor := first.read(t)
					if !slices.Equal(got, live) {
						t.Fatalf("live = %q, want %q", got, live)
					}
					first.stop()
					synctest.Wait()
					missed := publish(f, 1)
					next := f.open(t, cursor, "")
					if got, _ := next.read(t); !next.server.Resumed || !slices.Equal(got, missed) {
						t.Fatalf("server event = %+v, changes %q, want resumed with %q", next.server, got, missed)
					}
				})
			})
			t.Run("a cursor does not bypass admission", func(t *testing.T) {
				t.Parallel()

				synctest.Test(t, func(t *testing.T) {
					f := newSSEFixture(t)
					first := f.open(t, "", "")
					first.stop()
					synctest.Wait()
					publish(f, 1)
					f.change(t, "organization membership")
					w := httptest.NewRecorder()
					r := f.request(t.Context())
					r.Header.Set("Last-Event-ID", first.server.ChangeID)
					f.handler.ServeHTTP(w, r)
					if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "data:") {
						t.Fatalf("status %d, body %q", w.Code, w.Body.String())
					}
				})
			})
		})

		t.Run("bounds writes", func(t *testing.T) {
			t.Parallel()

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
	session, err := sessions.Create(user.ID, "token-hash", "test", "127.0.0.1", "", apidto.FromTime(time.Now().Add(time.Hour)), 0)
	if err != nil {
		t.Fatal(err)
	}
	svc := &Services{User: users, Organization: orgs, Workspace: workspaces, OrgMembership: orgMembers, WSMembership: wsMembers, Session: sessions, Broker: sse.NewBroker()}
	return &sseFixture{handler: &SSEHandler{Svc: svc, Cfg: &Config{Revision: "test-revision"}}, svc: svc, wsID: ws.ID, user: user, session: session}
}

// request builds the authenticated workspace stream request that the router's
// raw wrapper hands to the handler.
func (f *sseFixture) request(ctx context.Context) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/mddb/v1/workspaces/"+f.wsID.String()+"/events", http.NoBody)
	r.SetPathValue("wsID", f.wsID.String())
	return r.WithContext(reqctx.WithSession(reqctx.WithUser(ctx, f.user), f.session))
}

// serve runs the stream of r until its context ends or the server ends it;
// done closes when the handler returns.
func (f *sseFixture) serve(t *testing.T, r *http.Request) (w *flushRecorder, done <-chan struct{}) {
	w = newFlushRecorder()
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

// change removes the access named by change, replaces it, or downgrades the
// role.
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
	case "re-admission":
		f.readmit(t, "workspace membership")
	case "session":
		if err := f.svc.Session.Revoke(f.session.ID); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown change %q", change)
	}
}

// readmit removes the membership named by change and creates it again with
// its role, as a removal followed by a new invitation does.
func (f *sseFixture) readmit(t *testing.T, change string) {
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
		if err == nil {
			_, err = f.svc.WSMembership.Create(f.user.ID, f.wsID, m.Role)
		}
		if err != nil {
			t.Fatal(err)
		}
	case "organization membership":
		m, err := f.svc.OrgMembership.Get(f.user.ID, ws.OrganizationID)
		if err == nil {
			err = f.svc.OrgMembership.Delete(m.ID)
		}
		if err == nil {
			_, err = f.svc.OrgMembership.Create(f.user.ID, ws.OrganizationID, m.Role)
		}
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown change %q", change)
	}
}

// dropWorkspaceMembership removes the viewer's workspace membership.
func (f *sseFixture) dropWorkspaceMembership(t *testing.T) {
	m, err := f.svc.WSMembership.Get(f.user.ID, f.wsID)
	if err == nil {
		err = f.svc.WSMembership.Delete(m.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// shiftAdmission moves the recorded creation of the viewer's workspace
// membership by d, as a wall clock stepped by -d after the write would.
func (f *sseFixture) shiftAdmission(t *testing.T, d time.Duration) {
	m, err := f.svc.WSMembership.Get(f.user.ID, f.wsID)
	if err == nil {
		_, err = f.svc.WSMembership.Modify(m.ID, func(m *identityv1.WorkspaceMembership) error {
			m.Created = apidto.FromTime(m.Created.AsTime().Add(d))
			return nil
		})
	}
	if err != nil {
		t.Fatal(err)
	}
}

// setOrgRole changes the viewer's organization role.
func (f *sseFixture) setOrgRole(t *testing.T, role identityv1.OrganizationRole) {
	ws, err := f.svc.Workspace.Get(f.wsID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := f.svc.OrgMembership.Get(f.user.ID, ws.OrganizationID)
	if err == nil {
		_, err = f.svc.OrgMembership.SetRole(m.ID, role)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// admitUser makes the fixture's streams belong to a new viewer of the
// workspace, admitted now, with its own login session.
func (f *sseFixture) admitUser(t *testing.T, email string) {
	ws, err := f.svc.Workspace.Get(f.wsID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.svc.User.Create(email, "Pass1234", "Newcomer", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.OrgMembership.Create(user.ID, ws.OrganizationID, identityv1.OrgRoleMember); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.WSMembership.Create(user.ID, f.wsID, identityv1.WSRoleViewer); err != nil {
		t.Fatal(err)
	}
	session, err := f.svc.Session.Create(user.ID, "newcomer-token-hash", "test", "127.0.0.1", "", apidto.FromTime(time.Now().Add(time.Hour)), 0)
	if err != nil {
		t.Fatal(err)
	}
	f.user, f.session = user, session
}

// open starts a stream with the given Last-Event-ID header and cursor query,
// waits for its opening frames, and decodes its server event.
func (f *sseFixture) open(t *testing.T, header, cursor string) *sseStream {
	ctx, stop := context.WithCancel(t.Context())
	t.Cleanup(stop)
	r := f.request(ctx)
	if header != "" {
		r.Header.Set("Last-Event-ID", header)
	}
	if cursor != "" {
		r.URL.RawQuery = url.Values{"cursor": {cursor}}.Encode()
	}
	w, _ := f.serve(t, r)
	s := &sseStream{stop: stop, w: w}
	s.read(t)
	return s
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

// sseStream is an open stream of a synctest bubble.
type sseStream struct {
	server dto.ServerEvent
	stop   context.CancelFunc
	w      *flushRecorder
}

// read waits for the stream to write what is pending and returns the nodes of
// its workspace changes and the last frame id.
func (s *sseStream) read(t *testing.T) (nodes []string, last string) {
	synctest.Wait()
	frames := parseFrames(t, s.w.Body())
	if names := frameNames(frames); len(names) < 2 || names[0] != "retry" || names[1] != "server" {
		t.Fatalf("frames = %q, want retry and server first", names)
	}
	s.server = decodeServer(t, frames[1])
	if frames[1].id != s.server.ChangeID {
		t.Fatalf("server id %q, change_id %q", frames[1].id, s.server.ChangeID)
	}
	for _, fr := range frames[2:] {
		var event dto.WorkspaceEvent
		if err := json.Unmarshal([]byte(fr.data), &event); err != nil {
			t.Fatal(err)
		}
		if fr.event != "" || fr.id != event.ChangeID {
			t.Fatalf("frame %+v", fr)
		}
		nodes = append(nodes, event.NodeID.String())
	}
	return nodes, frames[len(frames)-1].id
}

// sseFrame holds the fields of one SSE frame.
type sseFrame struct {
	retry, id, event, data string
}

// parseFrames splits a stream body into frames of single-line fields.
func parseFrames(t *testing.T, body string) []sseFrame {
	var frames []sseFrame
	for block := range strings.SplitSeq(strings.TrimSuffix(body, "\n\n"), "\n\n") {
		var fr sseFrame
		for line := range strings.SplitSeq(block, "\n") {
			name, value, ok := strings.Cut(line, ": ")
			if !ok {
				t.Fatalf("line %q of %q", line, body)
			}
			switch name {
			case "retry":
				fr.retry = value
			case "id":
				fr.id = value
			case "event":
				fr.event = value
			case "data":
				fr.data = value
			default:
				t.Fatalf("field %q of %q", name, body)
			}
		}
		frames = append(frames, fr)
	}
	return frames
}

// frameNames names each frame by its event, "message" for an unnamed event,
// or "retry" for a frame that only sets the reconnection delay.
func frameNames(frames []sseFrame) []string {
	names := make([]string, 0, len(frames))
	for _, fr := range frames {
		switch {
		case fr.event != "":
			names = append(names, fr.event)
		case fr.retry != "" && fr.data == "":
			names = append(names, "retry")
		default:
			names = append(names, "message")
		}
	}
	return names
}

func decodeServer(t *testing.T, fr sseFrame) dto.ServerEvent {
	var server dto.ServerEvent
	if err := json.Unmarshal([]byte(fr.data), &server); err != nil {
		t.Fatal(err)
	}
	return server
}
