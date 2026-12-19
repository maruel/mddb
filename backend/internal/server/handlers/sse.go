// Streams workspace events to a client while its login, membership and role stay as admitted.

package handlers

import (
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gomodedev/gomode/httpserver/ratelimit"
	"github.com/gomodedev/gomode/sse"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	workspacefeed "github.com/maruel/mddb/backend/internal/server/sse"
)

const (
	// heartbeatInterval is the heartbeat period that the server event announces.
	heartbeatInterval = 30 * time.Second
	// reconnectDelay is the retry field of every stream: the delay before a
	// native EventSource reconnects after a dropped connection. Browsers default
	// to about 3 s. A drop that resumes costs only the replay of the missed
	// changes, so the stream recovers sooner. It does not apply to deliberate
	// ends: the client closes a stream ended with "access", and a refused
	// connection stays closed. heartbeatInterval, not this delay, is the
	// Retry-After of a refused connection, because a slot frees when a write to
	// a departed client fails.
	reconnectDelay = time.Second
)

// SSEHandler serves the Server-Sent Events endpoint for workspace events.
type SSEHandler struct {
	Svc *Services
	Cfg *Config
}

// ServeHTTP streams SSE events for a workspace to an authenticated client.
// Browser EventSource authenticates with the host session cookie; API clients
// may supply an Authorization header. Credentials never travel in query strings.
//
// Frames follow the workspaceEvents route of [dto.SDKAPI]. A retry field and
// "server" open the stream; "server" announces heartbeatInterval, the period at
// which "heartbeat" repeats, and whether the stream resumed. "access" is the
// last frame of a stream the server ended.
//
// Resumption. Each workspace change carries its cursor as the SSE id. A
// reconnect resumes after the cursor in the Last-Event-ID header, which a
// native EventSource reconnect sends, or else in the cursor query parameter,
// which a client that opens a new EventSource passes. A resumed stream first
// replays the changes after the cursor that the broker still retains, then
// continues live. A missing, malformed, foreign or expired cursor starts a
// stream that is not resumed: the client must refresh over REST. So does a
// cursor older than the first stream the user opened under the memberships and
// organization role that admit it now, as after a removal and re-admission: a live stream would
// not have delivered the changes in between. The server event's id is the
// position the stream starts after, so a reconnect from it resumes, even
// before the first change and for a user admitted after the latest one.
//
// Revocation contract. Admission binds a stream to its login session, its
// workspace and the user's effective role there; switching the account's
// active workspace or signing in again never retargets it. Login revocation,
// expiry, row removal or credential replacement ends the stream at once
// through SessionService.Context. Removing the workspace or organization
// membership, recreating one, or changing the effective role, takes effect at
// the stream's next delivery: before it writes each workspace event and each heartbeat, the stream
// rereads the memberships, and after a read that observes the change it writes
// no workspace event. An event whose read completed before a concurrent change
// can still be written, so at most that frame follows the change; an idle
// stream observes the change within one heartbeat interval. A response already
// being written completes.
//
// When the server ends a stream for any of these reasons while the client is
// still connected, it writes "access". The client re-reads its identity before
// reconnecting: a reconnect admits only the access that remains, and a changed
// role reconnects with the new role.
func (h *SSEHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user := reqctx.User(r.Context())
	session := reqctx.Session(r.Context())
	if user == nil || session == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	wsIDStr := r.PathValue("wsID")
	wsID, err := ksid.Parse(wsIDStr)
	if err != nil {
		http.Error(w, "invalid workspace ID", http.StatusBadRequest)
		return
	}
	access, apiErr := h.Svc.WorkspaceAccess(user, wsID)
	if apiErr != nil {
		http.Error(w, apiErr.Message, apiErr.Status)
		return
	}
	if !NegotiateContent(w, r, nil, []string{apidto.MediaTypeSSE}) {
		return
	}
	authorized := func() bool {
		current, err := h.Svc.WorkspaceAccess(user, wsID)
		return err == nil && current == access
	}

	ctx, release, err := h.Svc.Session.Context(r.Context(), session)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	defer release()
	resume := &workspacefeed.Resume{Cursor: r.Header.Get("Last-Event-ID"), Grant: access.Grant}
	if resume.Cursor == "" {
		resume.Cursor = r.URL.Query().Get("cursor")
	}
	events, err := h.Svc.Broker.Subscribe(ctx, wsID, user.ID, &workspacefeed.EventInterest{All: true}, resume)
	if errors.Is(err, workspacefeed.ErrTooManyConnections) {
		slog.WarnContext(r.Context(), "SSE subscribe failed", "ws", wsID, "user", user.ID, "err", err)
		// A connection whose client left frees its slot when the next keep-alive write fails.
		ratelimit.SetRetryAfter(w.Header(), heartbeatInterval)
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	if err != nil {
		// Subscribe fails otherwise only when the request is already canceled.
		return
	}

	// Every write is deadline-bounded so a client that stops reading cannot pin
	// this handler and its subscription.
	stream := sse.New(w)
	revoked := func() {
		if r.Context().Err() != nil {
			return
		}
		if err := stream.Writef("event: access\ndata: {}\n\n"); err == nil {
			_ = stream.Flush()
		}
	}

	// The server event carries the revision so clients detect binary upgrades,
	// the heartbeat period so they detect a silent stream, and the resumption
	// outcome so they know whether to refresh. It goes out with the retry field
	// in the same flush as the response headers. Replayed changes follow it.
	server, err := json.Marshal(&dto.ServerEvent{
		Revision:          h.Cfg.Revision,
		HeartbeatInterval: apidto.FromDuration(heartbeatInterval),
		ChangeID:          events.Cursor,
		Resumed:           events.Resumed,
	})
	if err != nil {
		slog.ErrorContext(ctx, "encode server event", "err", err)
		return
	}
	if err := stream.Writef("retry: %d\n\nid: %s\nevent: server\ndata: %s\n\n", reconnectDelay.Milliseconds(), events.Cursor, server); err != nil {
		return
	}
	if err := stream.Flush(); err != nil {
		return
	}

	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			revoked()
			return
		case change, ok := <-events.Events:
			if !ok {
				revoked()
				return
			}
			if !authorized() {
				revoked()
				return
			}
			msg, err := change.SSE()
			if err != nil {
				slog.ErrorContext(ctx, "encode workspace event", "err", err)
				return
			}
			if err := stream.Writef("%s", msg); err != nil {
				return
			}
			if err := stream.Flush(); err != nil {
				return
			}
		case <-ticker.C:
			if !authorized() {
				revoked()
				return
			}
			if err := stream.Writef("event: heartbeat\ndata: {}\n\n"); err != nil {
				return
			}
			if err := stream.Flush(); err != nil {
				return
			}
		}
	}
}
