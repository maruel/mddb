// Bounds embedded voice sessions and binds their signaling routes to the mddb user.

package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/gomodedev/gomode/httpserver/ratelimit"
	"github.com/gomodedev/gomode/voicegateway"
	voiceapi "github.com/gomodedev/gomode/voicegateway/api"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
)

// voiceRoutePrefix returns the prefix of the embedded gateway routes that serve wire version v.
func voiceRoutePrefix(v voiceapi.ProtocolVersion) string {
	return "/api/voicegateway/" + v.String() + "/voice"
}

// voiceRoute returns the wire version of path and the route below its prefix.
func voiceRoute(path string) (voiceapi.ProtocolVersion, string, bool) {
	for _, v := range voiceapi.ProtocolVersions() {
		if rest, ok := strings.CutPrefix(path, voiceRoutePrefix(v)); ok {
			return v, rest, true
		}
	}
	return voiceapi.ProtocolV3, "", false
}

// Embedded gateway admission: one active session per user and eight in total;
// new offers at three a minute per user and twenty a minute in total, each
// allowing its whole minute at once. A new offer from
// the same user replaces that user's session when capacity allows.
//
// A session ends with the login that offered it: when that login is revoked,
// expires or has its credential replaced, as workspace SSE and MCP streams do,
// and at the latest after voiceSessionTTL. Losing workspace access does not end
// it: a session is not bound to one workspace, and every workspace tool call
// reauthorizes the user.
const (
	voiceMaxPerUser = 1
	voiceMaxGlobal  = 8
	voiceOffersUser = 3
	voiceOffersAll  = 20
	voiceMaxOffer   = 256 << 10
	voiceSessionTTL = 2 * time.Hour
)

type voiceSession struct {
	owner ksid.ID
	// cancel ends a text session; nil for a media session, which the bridge closes.
	cancel context.CancelFunc
	// end releases the login binding and the lifetime from reserve.
	end context.CancelFunc
}

type voiceSessionLifecycle interface {
	SetOnSessionClosed(callback func(string))
	HasSession(sessionID string) bool
}

type voicePendingSession struct {
	closed bool
}

type voiceGateway struct {
	log     *slog.Logger
	logins  *identity.SessionService
	bridge  voicegateway.MediaBridge
	handler http.Handler

	mu           sync.Mutex
	sessions     map[string]voiceSession
	pending      map[string]*voicePendingSession
	activeByUser map[ksid.ID]int
	inFlightUser map[ksid.ID]struct{}
	offersUser   *ratelimit.Limiter
	offersAll    *ratelimit.Limiter
	active       int
	inFlight     int
	tickets      map[string]voiceTextTicket
}

func newVoiceGateway(log *slog.Logger, logins *identity.SessionService, bridge voicegateway.MediaBridge) *voiceGateway {
	g := &voiceGateway{
		log:          log,
		logins:       logins,
		bridge:       bridge,
		sessions:     make(map[string]voiceSession),
		pending:      make(map[string]*voicePendingSession),
		activeByUser: make(map[ksid.ID]int),
		inFlightUser: make(map[ksid.ID]struct{}),
		offersUser:   ratelimit.New(voiceOffersUser, time.Minute, voiceOffersUser),
		offersAll:    ratelimit.New(voiceOffersAll, time.Minute, voiceOffersAll),
		tickets:      make(map[string]voiceTextTicket),
	}
	// Both transports pass through mddb admission and ownership checks.
	var media voicegateway.MediaBridge = g
	if choices, ok := bridge.(voicegateway.ChoiceMediaBridge); ok {
		media = &voiceChoiceGateway{voiceGateway: g, choices: choices}
	}
	var text voicegateway.TextSessionServer
	if backend, ok := bridge.(voiceTextBackend); ok {
		text = &voiceTextGateway{gateway: g, backend: backend}
	}
	g.handler = voicegateway.NewEmbeddedHandler(log, func() voicegateway.MediaBridge { return media }, text)
	if lifecycle, ok := bridge.(voiceSessionLifecycle); ok {
		lifecycle.SetOnSessionClosed(g.onSessionClosed)
	}
	return g
}

func (g *voiceGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u := reqctx.User(r.Context())
	if u == nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	_, route, ok := voiceRoute(r.URL.Path)
	if !ok {
		g.writeError(w, r, http.StatusNotFound, "voice route not found")
		return
	}
	switch route {
	case "/text/ticket":
		g.serveTextTicket(w, r, u)
		return
	case "/text", "/choices", "/info":
		g.handler.ServeHTTP(w, r)
		return
	case "/rtc/offer":
		// Validate before replacing an existing session. A malformed retry must
		// not evict a call that is still working.
		body, err := io.ReadAll(io.LimitReader(r.Body, voiceMaxOffer+1))
		if err != nil {
			g.writeError(w, r, http.StatusBadRequest, "cannot read voice offer")
			return
		}
		if len(body) > voiceMaxOffer {
			g.writeError(w, r, http.StatusRequestEntityTooLarge, "voice offer is too large")
			return
		}
		var offer voicev3.VoiceRTCOfferReq
		if err := json.Unmarshal(body, &offer); err != nil || offer.SDP == "" {
			g.writeError(w, r, http.StatusBadRequest, "invalid voice offer")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if wait, ok := g.admit(u.ID); !ok {
			setVoiceRetryAfter(w, wait)
			g.writeError(w, r, http.StatusTooManyRequests, "voice session limit reached")
			return
		}
		reservation, err := g.reserve(r.Context(), u.ID)
		if err != nil {
			g.writeError(w, r, http.StatusUnauthorized, "login is no longer active")
			return
		}
		defer reservation.release()
		g.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), voiceReservationKey{}, reservation)))
		return
	}
	id := r.PathValue("sessionID")
	g.mu.Lock()
	session, ok := g.sessions[id]
	g.mu.Unlock()
	if !ok || session.owner != u.ID {
		g.writeError(w, r, http.StatusNotFound, "voice session not found")
		return
	}
	g.handler.ServeHTTP(w, r)
}

func (g *voiceGateway) HandleOffer(ctx context.Context, sdp string) (answer, sessionID string, err error) {
	answer, sessionID, err = g.bridge.HandleOffer(ctx, sdp)
	return g.acceptOffer(ctx, answer, sessionID, err)
}

func (g *voiceGateway) Close(id string) {
	if session, ok := g.forget(id); ok {
		g.stop(id, session)
	}
}

func (g *voiceGateway) DiagnoseVoiceRTC(ctx context.Context, sessionID string, client *voicev3.VoiceRTCClientDiagnostics) voicev3.VoiceRTCDiagnosticsResp {
	if diagnostic, ok := g.bridge.(voicegateway.DiagnosticMediaBridge); ok {
		return diagnostic.DiagnoseVoiceRTC(ctx, sessionID, client)
	}
	return voicev3.VoiceRTCDiagnosticsResp{
		SessionID: sessionID,
		Issue:     voicev3.VoiceRTCConnectivityIssueVoiceBridgeUnavailable,
		Side:      voicev3.VoiceRTCConnectivitySideServer,
		Message:   "voice diagnostics are unavailable on this server",
		Client:    *client,
	}
}

// serveTextTicket binds a single-use browser ticket to the authenticated owner.
func (g *voiceGateway) serveTextTicket(w http.ResponseWriter, r *http.Request, u *identityv1.User) {
	_, _, status := apidto.Negotiate(w.Header(), r, jsonMediaTypes, jsonMediaTypes)
	switch status {
	case http.StatusUnsupportedMediaType:
		g.writeError(w, r, status, "request body must use application/json")
		return
	case http.StatusNotAcceptable:
		g.writeError(w, r, status, "no acceptable response media type; this route serves application/json")
		return
	}

	var in voicev3.VoiceTextTicketReq
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 64<<10), &in); err != nil {
		g.writeError(w, r, http.StatusBadRequest, "invalid text ticket request")
		return
	}
	choices, ok := g.bridge.(voicegateway.ChoiceTextSessionServer)
	if !ok {
		g.writeError(w, r, http.StatusServiceUnavailable, "text voice sessions unavailable")
		return
	}
	catalog := choices.VoiceChoices()
	choice := in.ChoiceID
	if choice == "" {
		choice = catalog.DefaultChoiceID(voicev3.VoiceTransportText)
	}
	valid := false
	for _, ch := range catalog.Choices {
		if ch.ID == choice {
			for _, transport := range ch.Transports {
				if transport == voicev3.VoiceTransportText {
					valid = true
				}
			}
		}
	}
	if !valid {
		g.writeError(w, r, http.StatusBadRequest, "choice does not support text sessions")
		return
	}
	now := time.Now()
	g.mu.Lock()
	// The earliest remaining expiry frees the next slot when the table is full.
	var wait time.Duration
	for id, entry := range g.tickets {
		if d := entry.expiry.Sub(now); d <= 0 {
			delete(g.tickets, id)
		} else if wait == 0 || d < wait {
			wait = d
		}
	}
	if len(g.tickets) >= 1024 {
		g.mu.Unlock()
		ratelimit.SetRetryAfter(w.Header(), wait)
		g.writeError(w, r, http.StatusTooManyRequests, "too many pending voice tickets")
		return
	}
	ticket := rand.Text()
	g.tickets[ticket] = voiceTextTicket{session: reqctx.Session(r.Context()), owner: u.ID, origin: r.Header.Get("Origin"), choice: choice, expiry: now.Add(30 * time.Second)}
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.MarshalWrite(w, voicev3.VoiceTextTicketResp{Ticket: ticket}); err != nil {
		g.log.WarnContext(r.Context(), "write voice ticket", "err", err)
	}
}

// setVoiceRetryAfter sends wait when admission knows it; a concurrency rejection leaves the client's
// own backoff in charge.
func setVoiceRetryAfter(w http.ResponseWriter, wait time.Duration) {
	if wait > 0 {
		ratelimit.SetRetryAfter(w.Header(), wait)
	}
}

// serveBrowserText redeems an owner-bound ticket without a login bearer in the URL.
func (g *voiceGateway) serveBrowserText(w http.ResponseWriter, r *http.Request) {
	version, _, ok := voiceRoute(r.URL.Path)
	if !ok {
		g.writeError(w, r, http.StatusNotFound, "voice route not found")
		return
	}
	subprotocol := version.TextSubprotocol()
	ticket := ""
	valid := false
	for _, header := range r.Header.Values("Sec-WebSocket-Protocol") {
		for protocol := range strings.SplitSeq(header, ",") {
			protocol = strings.TrimSpace(protocol)
			if protocol == subprotocol {
				valid = true
			}
			if value, ok := strings.CutPrefix(protocol, "gomode.ticket."); ok {
				if ticket != "" {
					g.writeError(w, r, http.StatusUnauthorized, "invalid voice ticket")
					return
				}
				ticket = value
			}
		}
	}
	g.mu.Lock()
	entry, ok := g.tickets[ticket]
	delete(g.tickets, ticket)
	g.mu.Unlock()
	if !valid || !ok || !time.Now().Before(entry.expiry) || entry.origin != r.Header.Get("Origin") {
		g.writeError(w, r, http.StatusUnauthorized, "invalid or expired voice ticket")
		return
	}
	ctx := reqctx.WithUser(r.Context(), &identityv1.User{ID: entry.owner})
	ctx = reqctx.WithSession(ctx, entry.session)
	ctx = reqctx.WithSessionID(ctx, entry.session.ID)
	r = r.Clone(ctx)
	r.URL.Path = voiceRoutePrefix(version) + "/text"
	q := r.URL.Query()
	q.Set("choiceID", entry.choice)
	r.URL.RawQuery = q.Encode()
	r.Header.Del("Origin")
	r.Header.Set("Sec-WebSocket-Protocol", subprotocol)
	g.handler.ServeHTTP(w, r)
}

// writeError writes a gateway error, with the request ID of r, whose code
// names status.
func (g *voiceGateway) writeError(w http.ResponseWriter, r *http.Request, status int, message string) {
	var code voiceapi.ErrorCode
	switch status {
	case http.StatusUnauthorized:
		code = voiceapi.CodeUnauthorized
	case http.StatusNotFound:
		code = voiceapi.CodeNotFound
	case http.StatusTooManyRequests:
		code = voiceapi.CodeRateLimited
	case http.StatusServiceUnavailable:
		code = voiceapi.CodeVoiceBridgeUnavailable
	default:
		code = voiceapi.CodeBadRequest
	}
	voiceapi.WriteError(g.log, w, r, &voiceapi.Error{Status: status, Code: code, Message: message})
}

// admit reserves an offer for id. A rejection over an offer rate reports when that rate allows the
// next offer; a rejection at a concurrency limit reports 0, since no wait is known.
func (g *voiceGateway) admit(id ksid.ID) (time.Duration, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, busy := g.inFlightUser[id]; busy || g.active+g.inFlight >= voiceMaxGlobal {
		return 0, false
	}
	// The user's rate goes first, so a global rejection spends only that user's offer.
	if r := g.offersUser.Allow(id.String()); !r.Allowed {
		return r.RetryAfter, false
	}
	if r := g.offersAll.Allow(""); !r.Allowed {
		return r.RetryAfter, false
	}
	g.inFlight++
	g.inFlightUser[id] = struct{}{}
	return 0, true
}

// reserve binds an admitted offer to the login session in ctx; the session the
// offer becomes ends when lifetime does. On failure it returns the admission.
func (g *voiceGateway) reserve(ctx context.Context, owner ksid.ID) (*voiceReservation, error) {
	login := reqctx.Session(ctx)
	if login == nil {
		g.release(owner)
		return nil, errors.New("voice requires a login session")
	}
	bound, unbind, err := g.logins.Context(context.WithoutCancel(ctx), login)
	if err != nil {
		g.release(owner)
		return nil, err
	}
	lifetime, expire := context.WithTimeout(bound, voiceSessionTTL)
	return &voiceReservation{gateway: g, owner: owner, lifetime: lifetime, end: func() { expire(); unbind() }}, nil
}

func (g *voiceGateway) release(id ksid.ID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inFlight--
	delete(g.inFlightUser, id)
}

func (g *voiceGateway) acceptOffer(ctx context.Context, answer, sessionID string, err error) (sdpAnswer, id string, offerErr error) {
	if err != nil {
		return "", "", err
	}
	r, ok := ctx.Value(voiceReservationKey{}).(*voiceReservation)
	if !ok {
		return "", "", errors.New("voice offer has no admission reservation")
	}
	// A peer may close while HandleOffer is returning. Track this ID before
	// probing bridge state so a concurrent callback cannot be missed.
	g.mu.Lock()
	g.pending[sessionID] = &voicePendingSession{}
	g.mu.Unlock()
	textCancel, text := ctx.Value(voiceTextCancelKey{}).(context.CancelFunc)
	if lifecycle, ok := g.bridge.(voiceSessionLifecycle); ok && !text && !lifecycle.HasSession(sessionID) {
		g.mu.Lock()
		g.pending[sessionID].closed = true
		g.mu.Unlock()
	}
	g.mu.Lock()
	pending := g.pending[sessionID]
	delete(g.pending, sessionID)
	if pending.closed {
		g.mu.Unlock()
		return "", "", errors.New("voice session closed during offer")
	}
	var oldID string
	var old voiceSession
	if g.activeByUser[r.owner] >= voiceMaxPerUser {
		for id, session := range g.sessions {
			if session.owner != r.owner {
				continue
			}
			oldID = id
			old = session
			delete(g.sessions, id)
			g.active--
			g.activeByUser[r.owner]--
			break
		}
	}
	r.used = true
	g.sessions[sessionID] = voiceSession{owner: r.owner, cancel: textCancel, end: r.end}
	g.active++
	g.activeByUser[r.owner]++
	g.mu.Unlock()
	context.AfterFunc(r.lifetime, func() { g.Close(sessionID) }) //nolint:contextcheck // The session outlives the offer request; reserve derives lifetime from the login.
	if oldID != "" {
		g.stop(oldID, old)
	}
	g.release(r.owner)
	return answer, sessionID, nil
}

func (g *voiceGateway) onSessionClosed(id string) {
	g.mu.Lock()
	if pending, ok := g.pending[id]; ok {
		pending.closed = true
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	if session, ok := g.forget(id); ok {
		session.end()
	}
}

// forget removes session id from the admission counts and returns it for stop.
func (g *voiceGateway) forget(id string) (voiceSession, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	session, ok := g.sessions[id]
	if ok {
		delete(g.sessions, id)
		g.active--
		g.activeByUser[session.owner]--
		if g.activeByUser[session.owner] == 0 {
			delete(g.activeByUser, session.owner)
		}
	}
	return session, ok
}

// stop ends a session that forget or a replacement removed. It runs without
// g.mu, since releasing the login binding takes the session service's lock.
func (g *voiceGateway) stop(id string, session voiceSession) {
	session.end()
	if session.cancel != nil {
		session.cancel()
	} else {
		g.bridge.Close(id)
	}
}

type voiceReservationKey struct{}

// voiceChoiceGateway preserves optional choice routing through session admission.
type voiceChoiceGateway struct {
	*voiceGateway

	choices voicegateway.ChoiceMediaBridge
}

func (g *voiceChoiceGateway) VoiceChoices() voicev3.VoiceChoicesResp {
	return g.choices.VoiceChoices()
}

func (g *voiceChoiceGateway) HandleChoiceOffer(ctx context.Context, sdp, choiceID string) (answer, sessionID string, err error) {
	answer, sessionID, err = g.choices.HandleChoiceOffer(ctx, sdp, choiceID)
	return g.acceptOffer(ctx, answer, sessionID, err)
}

type voiceReservation struct {
	gateway  *voiceGateway
	owner    ksid.ID
	lifetime context.Context
	end      context.CancelFunc
	used     bool
}

// release returns an admission that never became a session.
func (r *voiceReservation) release() {
	if !r.used {
		r.gateway.release(r.owner)
		r.end()
		r.used = true
	}
}

var _ voicegateway.MediaBridge = (*voiceGateway)(nil)
var _ voicegateway.DiagnosticMediaBridge = (*voiceGateway)(nil)

type voiceTextTicket struct {
	session *identityv1.Session
	owner   ksid.ID
	origin  string
	choice  string
	expiry  time.Time
}

type voiceTextCancelKey struct{}

// voiceTextGateway applies the shared capacity and replacement limits to text sessions.
type voiceTextGateway struct {
	gateway *voiceGateway
	backend voiceTextBackend
}

func (g *voiceTextGateway) VoiceChoices() voicev3.VoiceChoicesResp {
	return g.backend.VoiceChoices()
}

func (g *voiceTextGateway) ServeTextSession(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	return g.ServeTextChoice(ctx, w, r, "")
}

func (g *voiceTextGateway) ServeTextChoice(ctx context.Context, w http.ResponseWriter, r *http.Request, choice string) error {
	// Reject malformed upgrade requests before admission can replace a live call.
	upgrade := false
	for _, header := range r.Header.Values("Connection") {
		for token := range strings.SplitSeq(header, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				upgrade = true
			}
		}
	}
	protocol := false
	for _, header := range r.Header.Values("Sec-WebSocket-Protocol") {
		for token := range strings.SplitSeq(header, ",") {
			if strings.TrimSpace(token) == voiceapi.ProtocolVersionFromContext(ctx).TextSubprotocol() {
				protocol = true
			}
		}
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key")))
	origin, originErr := url.Parse(r.Header.Get("Origin"))
	originAllowed := r.Header.Get("Origin") == "" || (originErr == nil && strings.EqualFold(origin.Host, r.Host))
	if !r.ProtoAtLeast(1, 1) || !originAllowed || len(r.Header.Values("Sec-WebSocket-Key")) != 1 || r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !upgrade || r.Header.Get("Sec-WebSocket-Version") != "13" || err != nil || len(key) != 16 || !protocol {
		g.gateway.writeError(w, r, http.StatusBadRequest, "invalid text WebSocket upgrade")
		return nil
	}
	owner := reqctx.User(ctx).ID
	if wait, ok := g.gateway.admit(owner); !ok {
		setVoiceRetryAfter(w, wait)
		g.gateway.writeError(w, r, http.StatusTooManyRequests, "voice session limit reached")
		return nil
	}
	reservation, err := g.gateway.reserve(ctx, owner)
	if err != nil {
		g.gateway.writeError(w, r, http.StatusUnauthorized, "login is no longer active")
		return nil
	}
	defer reservation.release()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx = context.WithValue(ctx, voiceReservationKey{}, reservation)
	ctx = context.WithValue(ctx, voiceTextCancelKey{}, cancel)
	id := rand.Text()
	if _, _, err := g.gateway.acceptOffer(ctx, "", id, nil); err != nil {
		// The gateway skips its own log line for a returned 5xx *voiceapi.Error
		// that WriteError already logged with its cause.
		e := &voiceapi.Error{Status: http.StatusServiceUnavailable, Code: voiceapi.CodeVoiceBridgeUnavailable, Message: "text session unavailable", Cause: err}
		voiceapi.WriteError(g.gateway.log, w, r, e)
		return e
	}
	defer g.gateway.Close(id)
	return g.backend.ServeTextChoice(ctx, w, r, choice)
}

// voiceTextBackend supports named text sessions and the default text session.
type voiceTextBackend interface {
	voicegateway.TextSessionServer
	voicegateway.ChoiceTextSessionServer
}
