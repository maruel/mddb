// Routes immutable workspace changes through one context-owned feed with shared screen framing and scoped gap recovery.

package sse

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

// ErrTooManyConnections rejects a subscription past the per-user, per-workspace connection cap.
var ErrTooManyConnections = errors.New("too many SSE connections")

const (
	// subscriberBufSize is the channel buffer for each subscriber.
	subscriberBufSize = 64
	// maxConnsPerUser is the maximum concurrent SSE connections per user per workspace.
	maxConnsPerUser = 5
	// replayLimit bounds the recent changes each workspace keeps for resumption.
	// A replay must fit the empty buffer of a new subscriber, and a live
	// subscriber that falls further behind receives a resync anyway, so a longer
	// history would not let more streams resume.
	replayLimit = subscriberBufSize
	// replayRetention keeps the recent changes of a workspace after its last
	// subscriber leaves. It covers a native reconnect, a watchdog replacement
	// after three missed 30 s heartbeats, and a short network outage. A client
	// away for longer refreshes over REST.
	replayRetention = 5 * time.Minute
)

// Change is an immutable workspace invalidation shared by all interested readers.
// WorkspaceEvent and the frame returned by SSE must not be modified. ChangeID
// is the stream cursor after this change, not a resource revision.
type Change struct {
	dto.WorkspaceEvent

	id        int64
	frameOnce sync.Once
	frame     []byte
	frameErr  error
}

// Sequence orders invalidations within this broker lifetime. It is used only
// for a registered read's handoff, never as a resource or cross-process revision.
func (c *Change) Sequence() int64 { return c.id }

// SSE returns the shared screen frame, encoding it only when a screen consumes
// the change. MCP readers use the typed effects without JSON encoding.
func (c *Change) SSE() ([]byte, error) {
	c.frameOnce.Do(func() {
		data, err := json.Marshal(&c.WorkspaceEvent)
		if err != nil {
			c.frameErr = err
			return
		}
		c.frame = fmt.Appendf(nil, "id: %s\ndata: %s\n\n", c.ChangeID, data)
	})
	return c.frame, c.frameErr
}

// EventInterest routes committed effects to consumers of the affected projections.
// All is reserved for screen consumers that maintain the complete workspace.
type EventInterest struct {
	All      bool
	Catalog  bool
	Summary  bool
	Children []ksid.ID
	Nodes    []ksid.ID
	Records  []ksid.ID
}

type subscriber struct {
	userID   ksid.ID
	ch       chan *Change
	interest EventInterest
	wake     chan struct{}
}

// setInterest freezes caller-owned target buffers at registration/replacement.
func (s *subscriber) setInterest(interest *EventInterest) {
	s.interest = *interest
	s.interest.Nodes = slices.Clone(interest.Nodes)
	s.interest.Records = slices.Clone(interest.Records)
	s.interest.Children = slices.Clone(interest.Children)
}

func (s *subscriber) matches(event *dto.WorkspaceEvent) bool {
	return s.interest.All || event.NodeID.IsZero() || event.Type == dto.EventResync ||
		slices.ContainsFunc(s.interest.Nodes, func(id ksid.ID) bool { return NodeResourceChanged(event, id) }) ||
		slices.ContainsFunc(s.interest.Records, func(id ksid.ID) bool { return RecordResourceChanged(event, id, 0) }) ||
		(s.interest.Catalog && slices.Contains(event.Aspects, dto.EventAspectCatalog)) ||
		(s.interest.Summary && slices.Contains(event.Aspects, dto.EventAspectSummary)) ||
		slices.ContainsFunc(s.interest.Children, func(id ksid.ID) bool { return ChildrenResourceChanged(event, id, nil) })
}

// RecordResourceChanged identifies changes to a table's data/query projection,
// independently of the node's schema-only resource.
func RecordResourceChanged(event *dto.WorkspaceEvent, id, record ksid.ID) bool {
	return event.Type == dto.EventResync ||
		(event.Type == dto.EventNodeDeleted && (event.NodeID == id || slices.Contains(event.AffectedIDs, id))) ||
		(event.NodeID == id &&
			((slices.Contains(event.Aspects, dto.EventAspectRecords) && (record == 0 || event.RecordID == record)) ||
				(record == 0 && slices.Contains(event.Aspects, dto.EventAspectSchema))))
}

// Feed is a context-owned typed broker registration. Events are immutable;
// UpdateInterest atomically installs dependencies before their snapshot read.
type Feed struct {
	Events <-chan *Change
	Wake   <-chan struct{}
	// Cursor is the position Events starts after: the requested cursor when
	// Resumed, otherwise the publication position at registration.
	Cursor string
	// Resumed reports that Events first replays every interesting change after
	// the requested cursor. Otherwise the reader has missed an unknown set.
	Resumed bool

	broker *Broker
	sub    *subscriber
	ctx    context.Context
}

// Position synchronizes a synchronous reader with complete publication to all
// subscribers. Wake is a coalesced hint; it never consumes an Events value.
func (f *Feed) Position() (int64, error) {
	f.broker.mu.Lock()
	defer f.broker.mu.Unlock()
	return f.broker.eventID, f.ctx.Err()
}

// UpdateInterest replaces this registration's targets and returns the read-start
// sequence under the publisher lock. Events after it cannot pass registration.
// No consumer or I/O runs under the broker lock.
func (f *Feed) UpdateInterest(interest *EventInterest) (int64, error) {
	f.broker.mu.Lock()
	defer f.broker.mu.Unlock()
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	f.sub.setInterest(interest)
	return f.broker.eventID, nil
}

// NodeResourceChanged projects committed effects onto a node resource: its own
// page/schema/metadata and ParentID, without records, assets or child listings.
func NodeResourceChanged(event *dto.WorkspaceEvent, id ksid.ID) bool {
	if event.Type == dto.EventResync {
		return true
	}
	if event.Type == dto.EventNodeDeleted {
		return id == event.NodeID || slices.Contains(event.AffectedIDs, id)
	}
	if id != event.NodeID {
		return false
	}
	return event.Type == dto.EventNodeMoved || slices.ContainsFunc(event.Aspects, func(aspect dto.EventAspect) bool {
		return aspect == dto.EventAspectBody || aspect == dto.EventAspectMetadata || aspect == dto.EventAspectSchema || aspect == dto.EventAspectSummary
	})
}

// Broker fans out typed workspace invalidations without blocking publishers.
//
// Cursors have the form "<epoch>:<workspace>:<sequence>". The per-process
// epoch keeps a restarted server from reading a cursor of its predecessor,
// whose sequences restart at zero.
type Broker struct {
	mu         sync.Mutex
	workspaces map[ksid.ID]*workspaceFeed
	// idle lists workspaces in the order their last subscriber left. Every
	// registration, departure and publication forgets those idle for
	// replayRetention, so the history needs no timer.
	idle    []idleWorkspace
	epoch   string
	eventID int64
}

// NewBroker creates a ready-to-use Broker.
func NewBroker() *Broker {
	return &Broker{workspaces: make(map[ksid.ID]*workspaceFeed), epoch: ksid.NewID().String()}
}

// Subscribe registers before returning and closes the feed when ctx ends. A
// nonzero screenUser applies the per-user screen connection limit; internal MCP
// streams use zero and retain their transport-owned session admission. Overflow discards queued effects
// and delivers a scope-local resync without actor, request or target identities.
//
// A non-nil resume needs a nonzero screenUser, the reader it identifies. For
// each reader of the retained history, the broker remembers the position at
// which a subscription first presented the reader's current resume.Grant. The
// caller read the grant before subscribing, so the access it names began
// before that position. The feed resumes when its cursor comes from this
// process and workspace, the retained history still covers it, and it is at
// or after that position: every change after the cursor was then published
// after the grant's access began. The broker does not know whether that
// access stayed in effect: the grant may have ended between the caller's read
// and the subscription. The caller must therefore reread the access before it
// delivers each change and end the feed once the grant is no longer current,
// as the SSE handler does. Another grant restarts the position, so a cursor
// from an earlier access does not resume. The decision compares positions,
// never wall-clock times, so a clock step cannot misorder it. A resumed feed's
// Events then receives, under the publisher lock, the retained changes after
// the cursor that interest selects, then every later publication, without a
// gap or a duplicate. Otherwise the feed is not Resumed and the reader must
// resync.
func (b *Broker) Subscribe(ctx context.Context, wsID, screenUser ksid.ID, interest *EventInterest, resume *Resume) (*Feed, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.forgetIdleLocked()
	w := b.workspaces[wsID]
	if w == nil {
		// A new history starts at a position of its own, so a cursor issued for
		// a forgotten history of this workspace is older than its floor.
		b.eventID++
		w = &workspaceFeed{subs: make(map[*subscriber]struct{}), admitted: make(map[ksid.ID]admission), floor: b.eventID}
		b.workspaces[wsID] = w
	}
	if screenUser != 0 {
		var count int
		for sub := range w.subs {
			if sub.userID == screenUser {
				count++
			}
		}
		if count >= maxConnsPerUser {
			return nil, fmt.Errorf("%w (max %d per user per workspace)", ErrTooManyConnections, maxConnsPerUser)
		}
	}
	sub := &subscriber{userID: screenUser, ch: make(chan *Change, subscriberBufSize), wake: make(chan struct{}, 1)}
	sub.setInterest(interest)
	feed := &Feed{Events: sub.ch, Wake: sub.wake, Cursor: b.cursorLocked(wsID, b.eventID), broker: b, sub: sub, ctx: ctx}
	if resume != nil {
		a, ok := w.admitted[screenUser]
		if !ok || a.grant != resume.Grant {
			a = admission{grant: resume.Grant, at: b.eventID}
			w.admitted[screenUser] = a
		}
		if after, ok := b.parseCursorLocked(wsID, resume.Cursor); ok && after >= w.floor && after >= a.at {
			for _, c := range w.recent {
				if c.id > after && sub.matches(&c.WorkspaceEvent) {
					sub.ch <- c
				}
			}
			feed.Cursor = resume.Cursor
			feed.Resumed = true
		}
	}
	w.subs[sub] = struct{}{}
	context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(w.subs, sub)
		if len(w.subs) == 0 {
			w.idleSince = time.Now()
			b.idle = append(b.idle, idleWorkspace{id: wsID, since: w.idleSince})
		}
		b.forgetIdleLocked()
		close(sub.ch)
		close(sub.wake)
	})
	return feed, nil
}

// Publish shares one immutable typed change and one lazy screen encoding across
// all interested consumers. Slow readers receive a sanitized resync marker.
func (b *Broker) Publish(wsID ksid.ID, event *dto.WorkspaceEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.eventID++
	b.forgetIdleLocked()
	w := b.workspaces[wsID]
	if w == nil {
		// Nobody receives this change, and a later history starts after it.
		return
	}
	change := &Change{WorkspaceEvent: *event, id: b.eventID}
	change.Aspects = slices.Clone(event.Aspects)
	change.AffectedIDs = slices.Clone(event.AffectedIDs)
	change.SummaryParents = slices.Clone(event.SummaryParents)
	change.ChangeID = b.cursorLocked(wsID, b.eventID)
	w.record(change)
	var gap *Change
	for sub := range w.subs {
		if !sub.matches(event) {
			continue
		}
		select {
		case sub.ch <- change:
		default:
			drain(sub.ch)
			if gap == nil {
				gap = &Change{WorkspaceEvent: dto.WorkspaceEvent{Type: dto.EventResync, ChangeID: change.ChangeID}, id: change.id}
			}
			sub.ch <- gap
		}
		select {
		case sub.wake <- struct{}{}:
		default:
		}
	}
}

// forgetIdleLocked deletes the workspaces whose last subscriber left at least
// replayRetention ago and that nobody subscribed to since.
func (b *Broker) forgetIdleLocked() {
	now := time.Now()
	n := 0
	for _, e := range b.idle {
		if now.Sub(e.since) < replayRetention {
			break
		}
		n++
		if w := b.workspaces[e.id]; w != nil && len(w.subs) == 0 && w.idleSince.Equal(e.since) {
			delete(b.workspaces, e.id)
		}
	}
	b.idle = slices.Delete(b.idle, 0, n)
}

func (b *Broker) cursorLocked(wsID ksid.ID, seq int64) string {
	return b.epoch + ":" + wsID.String() + ":" + strconv.FormatInt(seq, 10)
}

// parseCursorLocked returns the sequence of a canonical cursor that this broker
// issued for wsID.
func (b *Broker) parseCursorLocked(wsID ksid.ID, cursor string) (int64, bool) {
	epoch, rest, _ := strings.Cut(cursor, ":")
	ws, digits, _ := strings.Cut(rest, ":")
	if epoch != b.epoch || ws != wsID.String() {
		return 0, false
	}
	seq, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || seq < 0 || seq > b.eventID || strconv.FormatInt(seq, 10) != digits {
		return 0, false
	}
	return seq, true
}

// Resume asks Subscribe to continue a reader's feed after Cursor.
type Resume struct {
	// Cursor is the latest change_id the reader handled.
	Cursor string
	// Grant is the reader's current access to the workspace, from the
	// admission that the caller performed.
	Grant Grant
}

// Grant identifies one uninterrupted access of a reader to a workspace: the
// memberships that admit it and the version of its organization role. Every
// field changes when that access ends and begins again: a recreated membership
// gets a new ID, and a role change increments the version.
type Grant struct {
	OrgMembership  ksid.ID
	OrgRoleVersion uint64
	// WSMembership is zero when the organization role alone admits the reader.
	WSMembership ksid.ID
}

// workspaceFeed holds the subscribers of a workspace and its recent changes.
type workspaceFeed struct {
	subs map[*subscriber]struct{}
	// admitted holds, for each resuming reader of this history, its latest
	// grant and the position at which a subscription first presented it.
	admitted map[ksid.ID]admission
	// recent holds the latest changes, oldest first. It holds every change of
	// the workspace published after floor.
	recent []*Change
	floor  int64
	// idleSince is when the latest departure left subs empty.
	idleSince time.Time
}

func (w *workspaceFeed) record(c *Change) {
	if len(w.recent) < replayLimit {
		w.recent = append(w.recent, c)
		return
	}
	w.floor = w.recent[0].id
	copy(w.recent, w.recent[1:])
	w.recent[len(w.recent)-1] = c
}

// admission is the position at which a subscription first presented a
// reader's grant.
type admission struct {
	grant Grant
	at    int64
}

// idleWorkspace records the departure of the last subscriber of a workspace.
type idleWorkspace struct {
	id    ksid.ID
	since time.Time
}

func drain[T any](ch <-chan T) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// ChildrenResourceChanged routes a bounded listing's membership and represented
// summaries, including HasChildren under its returned members, never page bodies.
func ChildrenResourceChanged(event *dto.WorkspaceEvent, parent ksid.ID, members []ksid.ID) bool {
	if event.Type == dto.EventResync {
		return true
	}
	if event.Type == dto.EventNodeDeleted && parent != 0 && (event.NodeID == parent || slices.Contains(event.AffectedIDs, parent)) {
		return true
	}
	if slices.Contains(event.Aspects, dto.EventAspectHierarchy) {
		if members == nil && slices.Contains(event.SummaryParents, parent) {
			return true
		}
		if event.ParentID == parent || (event.Type == dto.EventNodeMoved && event.OldParentID == parent) {
			return true
		}
		if slices.Contains(members, event.ParentID) || (event.Type == dto.EventNodeMoved && slices.Contains(members, event.OldParentID)) {
			return true
		}
	}
	return event.ParentID == parent && slices.Contains(event.Aspects, dto.EventAspectSummary) && (members == nil || slices.Contains(members, event.NodeID))
}
