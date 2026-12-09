// Tests for the SSE broker.

package sse

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

func TestEventInterest(t *testing.T) {
	t.Parallel()
	b := NewBroker()
	ws, target, foreign := ksid.NewID(), ksid.NewID(), ksid.NewID()
	ctx, stop := context.WithCancel(t.Context())
	events, err := b.Subscribe(ctx, ws, 0, &EventInterest{Nodes: []ksid.ID{target}, Catalog: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	for _, kind := range []dto.EventAspect{dto.EventAspectBody, dto.EventAspectRecords} {
		b.Publish(ws, &dto.WorkspaceEvent{NodeID: foreign, Type: dto.EventNodeUpdated, Aspects: []dto.EventAspect{kind}})
		select {
		case event := <-events.Events:
			t.Fatalf("uninterested event=%+v", event)
		default:
		}
	}
	b.Publish(ws, &dto.WorkspaceEvent{NodeID: target, Type: dto.EventNodeUpdated, Aspects: []dto.EventAspect{dto.EventAspectBody}})
	if got := <-events.Events; got.NodeID != target {
		t.Fatalf("target=%+v", got)
	}
	b.Publish(ws, &dto.WorkspaceEvent{NodeID: foreign, Type: dto.EventNodeUpdated, Aspects: []dto.EventAspect{dto.EventAspectCatalog}})
	if got := <-events.Events; got.NodeID != foreign {
		t.Fatalf("catalog=%+v", got)
	}
	// Moving the watched node changes its own ParentID; moving its child
	// only changes a child list absent from this resource.
	b.Publish(ws, &dto.WorkspaceEvent{NodeID: foreign, ParentID: target, Type: dto.EventNodeMoved, Aspects: []dto.EventAspect{dto.EventAspectHierarchy}})
	select {
	case event := <-events.Events:
		t.Fatalf("child hierarchy=%+v", event)
	default:
	}
	b.Publish(ws, &dto.WorkspaceEvent{NodeID: target, ParentID: foreign, Type: dto.EventNodeMoved, Aspects: []dto.EventAspect{dto.EventAspectHierarchy}})
	if event := <-events.Events; event.NodeID != target {
		t.Fatalf("own move=%+v", event)
	}
	// A subtree deletion carries the removed IDs, without probing each reader.
	b.Publish(ws, &dto.WorkspaceEvent{NodeID: foreign, Type: dto.EventNodeDeleted, AffectedIDs: []ksid.ID{target}})
	if got := <-events.Events; got.Type != dto.EventNodeDeleted {
		t.Fatalf("subtree=%+v", got)
	}
}

func TestBroker(t *testing.T) {
	t.Parallel()
	t.Run("Publish/OverflowResync", func(t *testing.T) {
		t.Parallel()
		b := NewBroker()
		ws, user, target := ksid.NewID(), ksid.NewID(), ksid.NewID()
		ctx, stop := context.WithCancel(t.Context())
		events, err := b.Subscribe(ctx, ws, 0, &EventInterest{Nodes: []ksid.ID{target}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stop)
		screenCtx, stopScreen := context.WithCancel(t.Context())
		screen, err := b.Subscribe(screenCtx, ws, user, &EventInterest{All: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stopScreen)
		for range 65 {
			b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated, NodeID: target, Aspects: []dto.EventAspect{dto.EventAspectBody}, ActorID: user, RequestID: "private-request"})
		}
		got := <-events.Events
		if got.Type != dto.EventResync || got.ChangeID == "" || got.NodeID != 0 || got.ActorID != 0 || got.RequestID != "" {
			t.Fatalf("gap=%+v", got)
		}
		frame, err := (<-screen.Events).SSE()
		if err != nil {
			t.Fatal(err)
		}
		_, data, ok := bytes.Cut(frame, []byte("data: "))
		if !ok {
			t.Fatalf("frame=%s", frame)
		}
		var decoded dto.WorkspaceEvent
		if err := json.Unmarshal(bytes.TrimSpace(data), &decoded); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded, got.WorkspaceEvent) {
			t.Fatalf("screen gap=%+v, MCP=%+v", decoded, got)
		}
		// Empty interests still receive scope-control events, so overflow cannot
		// hide membership revocation from a transport with no content subscriptions.
		controlCtx, stopControl := context.WithCancel(t.Context())
		control, err := b.Subscribe(controlCtx, ws, 0, &EventInterest{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stopControl)
		b.Publish(ws, &dto.WorkspaceEvent{})
		if got := <-control.Events; got.NodeID != 0 {
			t.Fatalf("control=%+v", got)
		}
	})
	t.Run("ContextAdmissionAndScope", func(t *testing.T) {
		t.Parallel()

		synctest.Test(t, func(t *testing.T) {
			broker := NewBroker()
			ws, user := ksid.NewID(), ksid.NewID()
			screens := make([]<-chan *Change, 0, maxConnsPerUser)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			for range maxConnsPerUser {
				events, err := broker.Subscribe(ctx, ws, user, &EventInterest{All: true}, nil)
				if err != nil {
					t.Fatal(err)
				}
				screens = append(screens, events.Events)
			}
			if _, err := broker.Subscribe(ctx, ws, user, &EventInterest{All: true}, nil); !errors.Is(err, ErrTooManyConnections) {
				t.Fatalf("screen admission past the cap: %v", err)
			}
			// MCP admission is owned by its authenticated transport, not screen slots.
			internal, err := broker.Subscribe(ctx, ws, 0, &EventInterest{All: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			broker.Publish(ws+1, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
			select {
			case got := <-internal.Events:
				t.Fatalf("foreign workspace: %+v", got)
			default:
			}
			broker.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
			change := <-internal.Events
			for _, screen := range screens {
				got := <-screen
				if got != change {
					t.Fatal("readers did not share immutable event")
				}
				frame, err := got.SSE()
				if err != nil {
					t.Fatal(err)
				}
				shared, err := change.SSE()
				if err != nil {
					t.Fatal(err)
				}
				if len(frame) == 0 || &frame[0] != &shared[0] {
					t.Fatal("screen encoding was not shared")
				}
			}
			cancel()
			synctest.Wait()
			for _, screen := range append(screens, internal.Events) {
				if _, ok := <-screen; ok {
					t.Fatal("cancel did not close feed")
				}
			}
			nextCtx, nextCancel := context.WithCancel(t.Context())
			t.Cleanup(nextCancel)
			if _, err := broker.Subscribe(nextCtx, ws, user, &EventInterest{All: true}, nil); err != nil {
				t.Fatalf("cancellation retained admission: %v", err)
			}
			if _, err := broker.Subscribe(ctx, ws, user, &EventInterest{}, nil); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled registration: %v", err)
			}
		})
	})
	t.Run("Subscribe/Resume", func(t *testing.T) {
		t.Parallel()
		// reader always had access, under grant.
		const reader ksid.ID = 1
		grant := Grant{OrgMembership: 2}
		continuous := func(cursor string) *Resume { return &Resume{Cursor: cursor, Grant: grant} }
		// resume subscribes reader after cursor under grant, then leaves. It
		// runs in a synctest bubble.
		resume := func(t *testing.T, b *Broker, ws ksid.ID, grant Grant, cursor string) *Feed {
			ctx, stop := context.WithCancel(t.Context())
			feed, err := b.Subscribe(ctx, ws, reader, &EventInterest{All: true}, &Resume{Cursor: cursor, Grant: grant})
			if err != nil {
				t.Fatal(err)
			}
			stop()
			synctest.Wait()
			return feed
		}
		t.Run("replays only the changes the interest selects", func(t *testing.T) {
			t.Parallel()
			b := NewBroker()
			ws, target, foreign := ksid.NewID(), ksid.NewID(), ksid.NewID()
			interest := &EventInterest{Nodes: []ksid.ID{target}}
			first, err := b.Subscribe(t.Context(), ws, reader, interest, continuous(""))
			if err != nil {
				t.Fatal(err)
			}
			body := []dto.EventAspect{dto.EventAspectBody}
			for _, id := range []ksid.ID{target, foreign, target} {
				b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated, NodeID: id, Aspects: body})
			}
			// The live feed holds what a resumed one must replay.
			want := []int64{(<-first.Events).Sequence(), (<-first.Events).Sequence()}
			feed, err := b.Subscribe(t.Context(), ws, reader, interest, continuous(first.Cursor))
			if err != nil {
				t.Fatal(err)
			}
			if !feed.Resumed || feed.Cursor != first.Cursor {
				t.Fatalf("feed resumed=%t cursor=%q, want resumed after %q", feed.Resumed, feed.Cursor, first.Cursor)
			}
			got := make([]int64, 0, len(feed.Events))
			for range len(feed.Events) {
				c := <-feed.Events
				if c.NodeID != target {
					t.Fatalf("replayed %+v", c.WorkspaceEvent)
				}
				got = append(got, c.Sequence())
			}
			if !slices.Equal(got, want) {
				t.Fatalf("replayed sequences %v, want %v", got, want)
			}
		})
		t.Run("no gap or duplicate at the replay boundary", func(t *testing.T) {
			t.Parallel()
			// Publications race the resuming registration; the feed must hold each
			// change after the cursor exactly once, in order.
			const total = 40
			b := NewBroker()
			ws := ksid.NewID()
			witness, err := b.Subscribe(t.Context(), ws, reader, &EventInterest{All: true}, continuous(""))
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			wg.Go(func() {
				for range total {
					b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				}
			})
			var cursor string
			var after, last int64
			seen := 0
			for c := range witness.Events {
				seen++
				if seen == total/4 {
					cursor, after = c.ChangeID, c.Sequence()
					break
				}
			}
			feed, err := b.Subscribe(t.Context(), ws, reader, &EventInterest{All: true}, continuous(cursor))
			if err != nil {
				t.Fatal(err)
			}
			wg.Wait()
			if last, err = feed.Position(); err != nil {
				t.Fatal(err)
			}
			if !feed.Resumed {
				t.Fatal("not resumed")
			}
			for want := after + 1; want <= last; want++ {
				if got := (<-feed.Events).Sequence(); got != want {
					t.Fatalf("sequence %d, want %d", got, want)
				}
			}
			select {
			case c := <-feed.Events:
				t.Fatalf("extra change %d", c.Sequence())
			default:
			}
		})
		t.Run("refuses cursors it cannot complete", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := NewBroker()
				ws := ksid.NewID()
				first, err := b.Subscribe(t.Context(), ws, reader, &EventInterest{All: true}, continuous(""))
				if err != nil {
					t.Fatal(err)
				}
				b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				epoch, rest, _ := strings.Cut(first.Cursor, ":")
				_, seq, _ := strings.Cut(rest, ":")
				latest, err := first.Position()
				if err != nil {
					t.Fatal(err)
				}
				prefix := epoch + ":" + ws.String() + ":"
				for name, cursor := range map[string]string{
					"empty":         "",
					"garbage":       "garbage",
					"non-canonical": prefix + "0" + seq,
					"future":        prefix + strconv.FormatInt(latest+1, 10),
					"negative":      prefix + "-1",
					"epoch":         NewBroker().epoch + ":" + ws.String() + ":" + seq,
					"workspace":     epoch + ":" + ksid.NewID().String() + ":" + seq,
				} {
					feed := resume(t, b, ws, grant, cursor)
					if feed.Resumed || len(feed.Events) != 0 || feed.Cursor != prefix+strconv.FormatInt(latest, 10) {
						t.Errorf("%s: resumed=%t, %d replayed, cursor %q", name, feed.Resumed, len(feed.Events), feed.Cursor)
					}
				}
				// The history keeps replayLimit changes; the cursor before the first
				// evicted one can no longer resume.
				for range replayLimit {
					b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				}
				if feed := resume(t, b, ws, grant, first.Cursor); feed.Resumed {
					t.Fatal("evicted cursor resumed")
				}
				oldest := prefix + strconv.FormatInt(latest, 10)
				if feed := resume(t, b, ws, grant, oldest); !feed.Resumed || len(feed.Events) != replayLimit {
					t.Fatalf("oldest retained cursor resumed=%t replayed=%d", feed.Resumed, len(feed.Events))
				}
			})
		})
		t.Run("resumes from where the reader's grant was first presented", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := NewBroker()
				ws := ksid.NewID()
				// Another reader starts the history, and a change precedes the
				// reader's first stream.
				other, err := b.Subscribe(t.Context(), ws, reader+1, &EventInterest{All: true}, continuous(""))
				if err != nil {
					t.Fatal(err)
				}
				b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				first := resume(t, b, ws, grant, "")
				b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				// The cases run in order: each grant change restarts the position.
				for _, tc := range []struct {
					name    string
					grant   Grant
					cursor  string
					resumed bool
				}{
					{"from its first stream", grant, first.Cursor, true},
					{"before its first stream", grant, other.Cursor, false},
					{"under a new role", Grant{OrgMembership: 2, OrgRoleVersion: 1}, first.Cursor, false},
					{"under the former grant again", grant, first.Cursor, false},
				} {
					if feed := resume(t, b, ws, tc.grant, tc.cursor); feed.Resumed != tc.resumed {
						t.Errorf("%s: resumed=%t", tc.name, feed.Resumed)
					}
				}
			})
		})
		t.Run("keeps the history for replayRetention without subscribers", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				b := NewBroker()
				ws := ksid.NewID()
				first := resume(t, b, ws, grant, "")
				time.Sleep(replayRetention - time.Second)
				// A change published while nobody listens still reaches the resumed feed.
				b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				if feed := resume(t, b, ws, grant, first.Cursor); !feed.Resumed || len(feed.Events) != 1 {
					t.Fatalf("resumed=%t replayed=%d", feed.Resumed, len(feed.Events))
				}
				// The latest departure restarts the period.
				time.Sleep(replayRetention - time.Second)
				if feed := resume(t, b, ws, grant, first.Cursor); !feed.Resumed {
					t.Fatal("history expired before replayRetention")
				}
				// A subscriber keeps the history, and its live feed, past the period.
				ctx, stop := context.WithCancel(t.Context())
				live, err := b.Subscribe(ctx, ws, 0, &EventInterest{All: true}, nil)
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(2 * replayRetention)
				b.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeCreated})
				if len(live.Events) != 1 {
					t.Fatal("live feed missed a change")
				}
				if feed := resume(t, b, ws, grant, first.Cursor); !feed.Resumed {
					t.Fatal("history expired under a subscriber")
				}
				stop()
				synctest.Wait()
				time.Sleep(replayRetention)
				if feed := resume(t, b, ws, grant, first.Cursor); feed.Resumed {
					t.Fatal("history outlived replayRetention")
				}
			})
		})
	})
}

func TestPublishedChangeOwnership(t *testing.T) {
	t.Parallel()
	broker := NewBroker()
	ws := ksid.NewID()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	feed, err := broker.Subscribe(ctx, ws, 0, &EventInterest{All: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	event := &dto.WorkspaceEvent{Type: dto.EventNodeDeleted, NodeID: 11, Aspects: []dto.EventAspect{dto.EventAspectHierarchy}, AffectedIDs: []ksid.ID{12}, SummaryParents: []ksid.ID{13}}
	broker.Publish(ws, event)
	// Producer buffers may be reused once publication returns. Lazy encoding and
	// typed consumers must retain the same committed contents independently.
	event.Aspects[0] = dto.EventAspectBody
	event.AffectedIDs[0] = 99
	event.SummaryParents[0] = 99
	change := <-feed.Events
	if change.Aspects[0] != dto.EventAspectHierarchy || change.AffectedIDs[0] != 12 || change.SummaryParents[0] != 13 {
		t.Fatalf("published change aliases producer: %+v", change)
	}
	frame, err := change.SSE()
	if err != nil || !bytes.Contains(frame, []byte(`"summary_parents":["`+ksid.ID(13).String()+`"]`)) {
		t.Fatalf("lazy frame changed: %s,%v", frame, err)
	}
}
