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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"

	"github.com/gomodedev/gomode/httpserver/ratelimit"
	"github.com/gomodedev/gomode/voicegateway"
	voiceapi "github.com/gomodedev/gomode/voicegateway/api"
	voicev2 "github.com/gomodedev/gomode/voicegateway/api/v2"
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
	// cancel ends a WebSocket session; nil for a v2 media session, which the bridge closes.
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
	bridge  voicegateway.Server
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
	tickets      map[string]voiceTicket
}

func newVoiceGateway(log *slog.Logger, logins *identity.SessionService, bridge voicegateway.Server) *voiceGateway {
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
		tickets:      make(map[string]voiceTicket),
	}
	g.handler = voicegateway.NewEmbeddedHandler(log, g)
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
	case "/session/ticket":
		g.serveTicket(w, r, u, "")
		return
	case "/text/ticket":
		g.serveTicket(w, r, u, voicev3.VoiceTransportText)
		return
	case "/session", "/text", "/choices", "/info":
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
		var offer voicev2.VoiceRTCOfferReq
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

func (g *voiceGateway) VoiceChoices() voicev3.VoiceChoicesResp {
	if g.bridge == nil {
		return voicev3.VoiceChoicesResp{}
	}
	return g.bridge.VoiceChoices()
}

func (g *voiceGateway) STUNServers() []string {
	if provider, ok := g.bridge.(voicegateway.STUNServerProvider); ok {
		return provider.STUNServers()
	}
	return nil
}

func (g *voiceGateway) HandleChoiceOffer(ctx context.Context, sdp, choiceID string) (answer, sessionID string, err error) {
	media, ok := g.bridge.(voicegateway.MediaBridge)
	if !ok {
		return "", "", errors.New("voice bridge unavailable")
	}
	answer, sessionID, err = media.HandleChoiceOffer(ctx, sdp, choiceID)
	return g.acceptOffer(ctx, answer, sessionID, err)
}

func (g *voiceGateway) Close(id string) {
	if session, ok := g.forget(id); ok {
		g.stop(id, session)
	}
}

func (g *voiceGateway) DiagnoseVoiceRTC(ctx context.Context, sessionID string, client *voicev2.VoiceRTCClientDiagnostics) voicev2.VoiceRTCDiagnosticsResp {
	if diagnostic, ok := g.bridge.(voicegateway.DiagnosticMediaBridge); ok {
		return diagnostic.DiagnoseVoiceRTC(ctx, sessionID, client)
	}
	return voicev2.VoiceRTCDiagnosticsResp{
		SessionID: sessionID,
		Issue:     voicev2.VoiceRTCConnectivityIssueVoiceBridgeUnavailable,
		Side:      voicev2.VoiceRTCConnectivitySideServer,
		Message:   "voice diagnostics are unavailable on this server",
		Client:    *client,
	}
}

func (g *voiceGateway) ServeSession(ctx context.Context, w http.ResponseWriter, r *http.Request, start voicegateway.SessionStart) error {
	subprotocol := voiceapi.ProtocolVersionFromContext(ctx).SessionSubprotocol()
	return g.serveWebSocket(ctx, w, r, subprotocol, func(sessionCtx context.Context, owner ksid.ID) error {
		start.Owner = owner.String()
		return g.bridge.ServeSession(sessionCtx, w, r, start)
	})
}

func (g *voiceGateway) ServeTextChoice(ctx context.Context, w http.ResponseWriter, r *http.Request, choice string) error {
	text, ok := g.bridge.(voicegateway.TextSessionServer)
	if !ok {
		g.writeError(w, r, http.StatusServiceUnavailable, "text voice sessions unavailable")
		return nil
	}
	subprotocol := voiceapi.ProtocolVersionFromContext(ctx).TextSubprotocol()
	return g.serveWebSocket(ctx, w, r, subprotocol, func(sessionCtx context.Context, _ ksid.ID) error {
		return text.ServeTextChoice(sessionCtx, w, r, choice)
	})
}

func (g *voiceGateway) serveWebSocket(ctx context.Context, w http.ResponseWriter, r *http.Request, subprotocol string, run func(context.Context, ksid.ID) error) error {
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
			if strings.TrimSpace(token) == subprotocol {
				protocol = true
			}
		}
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key")))
	origin, originErr := url.Parse(r.Header.Get("Origin"))
	originAllowed := r.Header.Get("Origin") == "" || (originErr == nil && strings.EqualFold(origin.Host, r.Host))
	if !r.ProtoAtLeast(1, 1) || !originAllowed || len(r.Header.Values("Sec-WebSocket-Key")) != 1 || r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || !upgrade || r.Header.Get("Sec-WebSocket-Version") != "13" || err != nil || len(key) != 16 || !protocol {
		g.writeError(w, r, http.StatusBadRequest, "invalid voice WebSocket upgrade")
		return nil
	}
	owner := reqctx.User(ctx).ID
	if wait, ok := g.admit(owner); !ok {
		setVoiceRetryAfter(w, wait)
		g.writeError(w, r, http.StatusTooManyRequests, "voice session limit reached")
		return nil
	}
	reservation, err := g.reserve(ctx, owner)
	if err != nil {
		g.writeError(w, r, http.StatusUnauthorized, "login is no longer active")
		return nil
	}
	defer reservation.release()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx = context.WithValue(ctx, voiceReservationKey{}, reservation)
	ctx = context.WithValue(ctx, voiceTextCancelKey{}, cancel)
	id := rand.Text()
	if _, _, err := g.acceptOffer(ctx, "", id, nil); err != nil {
		// The gateway skips its own log line for a returned 5xx *voiceapi.Error
		// that WriteError already logged with its cause.
		e := &voiceapi.Error{Status: http.StatusServiceUnavailable, Code: voiceapi.CodeVoiceBridgeUnavailable, Message: "voice session unavailable", Cause: err}
		voiceapi.WriteError(g.log, w, r, e)
		return e
	}
	defer g.Close(id)
	return run(ctx, owner)
}

// serveTicket binds a single-use browser ticket to the authenticated owner.
// fixedTransport is set for the v2 text ticket route and empty for v3 session tickets.
func (g *voiceGateway) serveTicket(w http.ResponseWriter, r *http.Request, u *identityv1.User, fixedTransport voicev3.VoiceTransport) {
	_, _, status := apidto.Negotiate(w.Header(), r, jsonMediaTypes, jsonMediaTypes)
	switch status {
	case http.StatusUnsupportedMediaType:
		g.writeError(w, r, status, "request body must use application/json")
		return
	case http.StatusNotAcceptable:
		g.writeError(w, r, status, "no acceptable response media type; this route serves application/json")
		return
	}

	var in voicev3.VoiceSessionTicketReq
	if err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 64<<10), &in); err != nil {
		g.writeError(w, r, http.StatusBadRequest, "invalid voice ticket request")
		return
	}
	transport := in.Transport
	if fixedTransport != "" {
		if _, ok := g.bridge.(voicegateway.TextSessionServer); !ok {
			g.writeError(w, r, http.StatusServiceUnavailable, "text voice sessions unavailable")
			return
		}
		transport = fixedTransport
	}
	if transport == "" {
		g.writeError(w, r, http.StatusBadRequest, "transport is required")
		return
	}
	catalog := g.VoiceChoices()
	if len(catalog.Choices) == 0 {
		g.writeError(w, r, http.StatusServiceUnavailable, "voice sessions unavailable")
		return
	}
	choice := in.ChoiceID
	if choice == "" {
		choice = catalog.DefaultChoiceID(transport)
	}
	valid := false
	for i := range catalog.Choices {
		if catalog.Choices[i].ID == choice && slices.Contains(catalog.Choices[i].Transports, transport) {
			valid = true
			break
		}
	}
	if !valid {
		g.writeError(w, r, http.StatusBadRequest, "choice does not support the requested transport")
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
	g.tickets[ticket] = voiceTicket{
		session:   reqctx.Session(r.Context()),
		owner:     u.ID,
		origin:    r.Header.Get("Origin"),
		transport: transport,
		choice:    choice,
		expiry:    now.Add(30 * time.Second),
	}
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.MarshalWrite(w, voicev3.VoiceSessionTicketResp{Ticket: ticket}); err != nil {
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

// serveBrowserTicket redeems an owner-bound ticket without a login bearer in the URL.
func (g *voiceGateway) serveBrowserTicket(w http.ResponseWriter, r *http.Request) {
	version, route, ok := voiceRoute(r.URL.Path)
	if !ok {
		g.writeError(w, r, http.StatusNotFound, "voice route not found")
		return
	}
	var subprotocol, targetPath string
	var requireTransport voicev3.VoiceTransport
	switch route {
	case "/session/browser":
		subprotocol = version.SessionSubprotocol()
		targetPath = voiceRoutePrefix(version) + "/session"
	case "/text/browser":
		subprotocol = version.TextSubprotocol()
		targetPath = voiceRoutePrefix(version) + "/text"
		requireTransport = voicev3.VoiceTransportText
	default:
		g.writeError(w, r, http.StatusNotFound, "voice route not found")
		return
	}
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
	if !valid || !ok || !time.Now().Before(entry.expiry) || entry.origin != r.Header.Get("Origin") || (requireTransport != "" && entry.transport != requireTransport) {
		g.writeError(w, r, http.StatusUnauthorized, "invalid or expired voice ticket")
		return
	}
	ctx := reqctx.WithUser(r.Context(), &identityv1.User{ID: entry.owner})
	ctx = reqctx.WithSession(ctx, entry.session)
	ctx = reqctx.WithSessionID(ctx, entry.session.ID)
	r = r.Clone(ctx)
	r.URL.Path = targetPath
	q := r.URL.Query()
	if route == "/session/browser" {
		q.Set("transport", string(entry.transport))
	}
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
	// A peer may close while HandleChoiceOffer is returning. Track this ID before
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
	} else if media, ok := g.bridge.(voicegateway.MediaBridge); ok {
		media.Close(id)
	}
}

type voiceReservationKey struct{}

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

var _ voicegateway.Server = (*voiceGateway)(nil)
var _ voicegateway.MediaBridge = (*voiceGateway)(nil)
var _ voicegateway.DiagnosticMediaBridge = (*voiceGateway)(nil)
var _ voicegateway.STUNServerProvider = (*voiceGateway)(nil)
var _ voicegateway.TextSessionServer = (*voiceGateway)(nil)

type voiceTicket struct {
	session   *identityv1.Session
	owner     ksid.ID
	origin    string
	transport voicev3.VoiceTransport
	choice    string
	expiry    time.Time
}

type voiceTextCancelKey struct{}
