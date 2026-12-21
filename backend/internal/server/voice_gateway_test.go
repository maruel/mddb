// Tests voice gateway admission limits and reservation cleanup.

package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"

	"github.com/gomodedev/gomode/voicegateway"
	voiceapi "github.com/gomodedev/gomode/voicegateway/api"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
)

type blockingVoiceBridge struct {
	mu      sync.Mutex
	next    int
	started chan struct{}
	proceed chan struct{}
}

func (b *blockingVoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{}
}

func (b *blockingVoiceBridge) ServeSession(context.Context, http.ResponseWriter, *http.Request, voicegateway.SessionStart) error {
	return nil
}

func (b *blockingVoiceBridge) HandleChoiceOffer(ctx context.Context, _, _ string) (answer, sessionID string, err error) {
	b.mu.Lock()
	b.next++
	next := b.next
	b.mu.Unlock()
	if next == 2 {
		close(b.started)
		select {
		case <-b.proceed:
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	return "answer", fmt.Sprintf("session-%d", next), nil
}

func (b *blockingVoiceBridge) Close(string) {}

type lifecycleVoiceBridge struct {
	mu                sync.Mutex
	next              int
	sessions          map[string]struct{}
	onClosed          func(string)
	closeBeforeReturn bool
}

func (b *lifecycleVoiceBridge) SetOnSessionClosed(fn func(string)) {
	b.mu.Lock()
	b.onClosed = fn
	b.mu.Unlock()
}

func (b *lifecycleVoiceBridge) HasSession(id string) bool {
	b.mu.Lock()
	_, ok := b.sessions[id]
	b.mu.Unlock()
	return ok
}

func (b *lifecycleVoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{}
}

func (b *lifecycleVoiceBridge) ServeSession(context.Context, http.ResponseWriter, *http.Request, voicegateway.SessionStart) error {
	return nil
}

func (b *lifecycleVoiceBridge) HandleChoiceOffer(_ context.Context, _, _ string) (answer, sessionID string, err error) {
	b.mu.Lock()
	b.next++
	id := fmt.Sprintf("session-%d", b.next)
	b.sessions[id] = struct{}{}
	closeBeforeReturn := b.closeBeforeReturn
	b.mu.Unlock()
	if closeBeforeReturn {
		b.Close(id)
	}
	return "answer", id, nil
}

func (b *lifecycleVoiceBridge) Close(id string) {
	b.mu.Lock()
	_, ok := b.sessions[id]
	if ok {
		delete(b.sessions, id)
	}
	callback := b.onClosed
	b.mu.Unlock()
	if ok && callback != nil {
		callback(id)
	}
}

func admitVoice(g *voiceGateway, id ksid.ID) bool {
	_, ok := g.admit(id)
	return ok
}

func newTestVoiceGateway(t *testing.T, bridge voicegateway.Server) *voiceGateway {
	logins, err := identity.NewSessionService(filepath.Join(t.TempDir(), "sessions.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return newVoiceGateway(testlog.New(t), logins, bridge)
}

// voiceLogin returns a request context authenticated by a new login of owner.
func voiceLogin(t *testing.T, g *voiceGateway, owner ksid.ID) context.Context {
	login, err := g.logins.Create(owner, ksid.NewID().String(), "test", "", "", apidto.FromTime(time.Now().Add(24*time.Hour)), 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := reqctx.WithUser(t.Context(), &identityv1.User{ID: owner})
	return reqctx.WithSessionID(reqctx.WithSession(ctx, login), login.ID)
}

// reserveVoice binds an admitted offer of owner to a new login, as ServeHTTP does.
func reserveVoice(t *testing.T, g *voiceGateway, owner ksid.ID) (context.Context, *voiceReservation) {
	ctx := voiceLogin(t, g, owner)
	r, err := g.reserve(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	return context.WithValue(ctx, voiceReservationKey{}, r), r
}

type testTextVoiceBridge struct {
	testVoiceBridge

	started chan ksid.ID
}

func (b *testTextVoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{Defaults: []voicev3.VoiceChoiceDefault{{Transport: voicev3.VoiceTransportText, ID: "text"}}, Choices: []voicev3.VoiceChoice{{ID: "text", Label: "Local text", Transports: []voicev3.VoiceTransport{voicev3.VoiceTransportText}}}}
}

func (b *testTextVoiceBridge) ServeSession(ctx context.Context, _ http.ResponseWriter, _ *http.Request, start voicegateway.SessionStart) error {
	if start.ChoiceID != "text" || start.Transport != voicev3.VoiceTransportText {
		return fmt.Errorf("unexpected start %+v", start)
	}
	b.started <- reqctx.User(ctx).ID
	<-ctx.Done()
	return nil
}

func (b *testTextVoiceBridge) ServeTextChoice(ctx context.Context, _ http.ResponseWriter, _ *http.Request, id string) error {
	if id != "text" {
		return fmt.Errorf("unexpected choice %s", id)
	}
	b.started <- reqctx.User(ctx).ID
	<-ctx.Done()
	return nil
}

func TestVoiceGateway(t *testing.T) {
	t.Parallel()

	t.Run("admission", func(t *testing.T) {
		t.Parallel()
		g := newTestVoiceGateway(t, &testVoiceBridge{})
		for i := 1; i <= voiceMaxGlobal; i++ {
			if !admitVoice(g, ksid.ID(i)) {
				t.Fatalf("user %d denied before global cap", i)
			}
		}
		if admitVoice(g, ksid.ID(voiceMaxGlobal+1)) {
			t.Fatal("global cap admitted another session")
		}
		if admitVoice(g, 1) {
			t.Fatal("per-user cap admitted another session")
		}
		g.release(1)
		if !admitVoice(g, ksid.ID(voiceMaxGlobal+1)) {
			t.Fatal("global slot was not released")
		}
		for i := 2; i <= voiceMaxGlobal+1; i++ {
			g.release(ksid.ID(i))
		}
		if g.active != 0 || g.inFlight != 0 {
			t.Fatalf("active/in-flight sessions = %d/%d, want zero", g.active, g.inFlight)
		}
	})

	t.Run("concurrent offers", func(t *testing.T) {
		t.Parallel()
		g := newTestVoiceGateway(t, &testVoiceBridge{})
		var accepted atomic.Int32
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				if admitVoice(g, 1) {
					accepted.Add(1)
				}
			})
		}
		wg.Wait()
		if accepted.Load() != 1 || g.inFlight != 1 {
			t.Fatalf("accepted = %d, in-flight = %d; want one reservation", accepted.Load(), g.inFlight)
		}
		g.release(1)
	})

	t.Run("close during replacement", func(t *testing.T) {
		t.Parallel()
		bridge := &blockingVoiceBridge{started: make(chan struct{}), proceed: make(chan struct{})}
		g := newTestVoiceGateway(t, bridge)
		if !admitVoice(g, 1) {
			t.Fatal("initial offer denied")
		}
		ctx, _ := reserveVoice(t, g, 1)
		_, oldID, err := g.HandleChoiceOffer(ctx, "m=audio 9", "")
		if err != nil {
			t.Fatalf("initial offer: %v", err)
		}
		if !admitVoice(g, 1) {
			t.Fatal("replacement offer denied")
		}
		ctx, _ = reserveVoice(t, g, 1)
		type offerResult struct {
			id  string
			err error
		}
		result := make(chan offerResult, 1)
		var wg sync.WaitGroup
		wg.Go(func() {
			_, id, err := g.HandleChoiceOffer(ctx, "m=audio 9", "")
			result <- offerResult{id: id, err: err}
		})
		select {
		case <-bridge.started:
		case <-time.After(3 * time.Second):
			t.Fatal("replacement did not reach bridge")
		}
		if admitVoice(g, 1) {
			t.Fatal("concurrent offer admitted during replacement")
		}
		g.Close(oldID)
		close(bridge.proceed)
		select {
		case got := <-result:
			wg.Wait()
			if got.err != nil || got.id != "session-2" {
				t.Fatalf("replacement result = %q, %v", got.id, got.err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("replacement did not finish")
		}
		g.mu.Lock()
		active, inFlight, ownerCount := g.active, g.inFlight, g.activeByUser[1]
		g.mu.Unlock()
		if active != 1 || inFlight != 0 || ownerCount != 1 {
			t.Fatalf("active/in-flight/owner = %d/%d/%d, want 1/0/1", active, inFlight, ownerCount)
		}
		g.Close("session-2")
	})

	t.Run("offer rates", func(t *testing.T) {
		t.Parallel()
		t.Run("per user", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				g := newTestVoiceGateway(t, &testVoiceBridge{})
				for range voiceOffersUser {
					if !admitVoice(g, 1) {
						t.Fatal("offer denied within the per-user burst")
					}
					g.release(1)
				}
				wait, ok := g.admit(1)
				if ok || wait != time.Minute/voiceOffersUser {
					t.Fatalf("got wait %v, ok %v; want a rejection until the next per-user offer", wait, ok)
				}
				time.Sleep(wait)
				if !admitVoice(g, 1) {
					t.Fatal("offer denied after the reported wait")
				}
			})
		})
		t.Run("global", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				g := newTestVoiceGateway(t, &testVoiceBridge{})
				for i := 1; i <= voiceOffersAll; i++ {
					if !admitVoice(g, ksid.ID(i)) {
						t.Fatalf("offer %d denied within the global burst", i)
					}
					g.release(ksid.ID(i))
				}
				next := ksid.ID(voiceOffersAll + 1)
				wait, ok := g.admit(next)
				if ok || wait != time.Minute/voiceOffersAll {
					t.Fatalf("got wait %v, ok %v; want a rejection until the next global offer", wait, ok)
				}
				time.Sleep(wait)
				if !admitVoice(g, next) {
					t.Fatal("offer denied after the reported wait")
				}
			})
		})
	})

	t.Run("media hangup", func(t *testing.T) {
		t.Parallel()
		bridge := &lifecycleVoiceBridge{sessions: make(map[string]struct{})}
		g := newTestVoiceGateway(t, bridge)
		// Each hangup must free the user's session before the next offer; the offer rate allows
		// voiceOffersUser of them at once.
		for i := range voiceOffersUser {
			if !admitVoice(g, 1) {
				t.Fatalf("offer %d denied after previous media hangup", i)
			}
			ctx, _ := reserveVoice(t, g, 1)
			_, id, err := g.HandleChoiceOffer(ctx, "m=audio 9", "")
			if err != nil {
				t.Fatalf("offer %d: %v", i, err)
			}
			bridge.Close(id)
			g.mu.Lock()
			active, inFlight, ownerCount := g.active, g.inFlight, g.activeByUser[1]
			g.mu.Unlock()
			if active != 0 || inFlight != 0 || ownerCount != 0 {
				t.Fatalf("after hangup %d: active/in-flight/owner = %d/%d/%d", i, active, inFlight, ownerCount)
			}
		}
	})

	t.Run("early media close", func(t *testing.T) {
		t.Parallel()
		bridge := &lifecycleVoiceBridge{sessions: make(map[string]struct{})}
		g := newTestVoiceGateway(t, bridge)
		if !admitVoice(g, 1) {
			t.Fatal("initial offer denied")
		}
		ctx, _ := reserveVoice(t, g, 1)
		_, oldID, err := g.HandleChoiceOffer(ctx, "m=audio 9", "")
		if err != nil {
			t.Fatalf("initial offer: %v", err)
		}
		bridge.mu.Lock()
		bridge.closeBeforeReturn = true
		bridge.mu.Unlock()
		if !admitVoice(g, 1) {
			t.Fatal("replacement offer denied")
		}
		ctx, second := reserveVoice(t, g, 1)
		if _, _, err := g.HandleChoiceOffer(ctx, "m=audio 9", ""); err == nil {
			t.Fatal("early closed replacement returned success")
		}
		second.release()
		if !bridge.HasSession(oldID) {
			t.Fatal("early replacement close destroyed original bridge session")
		}
		g.mu.Lock()
		active, inFlight, ownerCount := g.active, g.inFlight, g.activeByUser[1]
		g.mu.Unlock()
		if active != 1 || inFlight != 0 || ownerCount != 1 {
			t.Fatalf("active/in-flight/owner = %d/%d/%d, want 1/0/1", active, inFlight, ownerCount)
		}
		bridge.Close(oldID)
	})

	t.Run("capacity after hangup", func(t *testing.T) {
		t.Parallel()
		bridge := &lifecycleVoiceBridge{sessions: make(map[string]struct{})}
		g := newTestVoiceGateway(t, bridge)
		var firstID string
		for i := 1; i <= voiceMaxGlobal; i++ {
			owner := ksid.ID(i)
			if !admitVoice(g, owner) {
				t.Fatalf("user %d denied before capacity", i)
			}
			ctx, _ := reserveVoice(t, g, owner)
			_, id, err := g.HandleChoiceOffer(ctx, "m=audio 9", "")
			if err != nil {
				t.Fatalf("user %d offer: %v", i, err)
			}
			if i == 1 {
				firstID = id
			}
		}
		if admitVoice(g, ksid.ID(voiceMaxGlobal+1)) {
			t.Fatal("offer admitted at full capacity")
		}
		bridge.Close(firstID)
		if !admitVoice(g, ksid.ID(voiceMaxGlobal+1)) {
			t.Fatal("offer denied after media hangup freed capacity")
		}
		g.release(ksid.ID(voiceMaxGlobal + 1))
	})

	t.Run("media refusals leave tickets untouched", func(t *testing.T) {
		t.Parallel()

		g := newTestVoiceGateway(t, &testTextVoiceBridge{})
		ctx := reqctx.WithUser(t.Context(), &identityv1.User{ID: ksid.NewID()})
		for _, tc := range []struct {
			contentType, accept string
			status              int
		}{
			{"text/plain", "application/json", http.StatusUnsupportedMediaType},
			{"application/json", "text/plain", http.StatusNotAcceptable},
		} {
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/voicegateway/v3/voice/session/ticket", strings.NewReader(`{"transport":"text","choiceID":"text"}`))
			r.Header.Set("Content-Type", tc.contentType)
			r.Header.Set("Accept", tc.accept)
			r.Header.Set("X-Request-ID", "ticket-media")
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			var body voiceapi.ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || body.Error.Code != voiceapi.CodeBadRequest || body.Error.RequestID != "ticket-media" || w.Header().Get("Vary") != "Accept" {
				t.Fatalf("expected %d with JSON error and Vary Accept, got %d %s %+v", tc.status, w.Code, w.Body.String(), w.Header())
			}
		}
		if len(g.tickets) != 0 {
			t.Fatalf("rejected request created %d tickets", len(g.tickets))
		}
	})

	t.Run("a full ticket table reports when the earliest ticket expires", func(t *testing.T) {
		t.Parallel()
		g := newTestVoiceGateway(t, &testTextVoiceBridge{})
		now := time.Now()
		for i := range 1024 {
			g.tickets[strconv.Itoa(i)] = voiceTicket{expiry: now.Add(30 * time.Second)}
		}
		g.tickets["0"] = voiceTicket{expiry: now.Add(5 * time.Second)}
		r := httptest.NewRequestWithContext(reqctx.WithUser(t.Context(), &identityv1.User{ID: ksid.NewID()}), http.MethodPost, "/api/voicegateway/v3/voice/session/ticket", strings.NewReader(`{"transport":"text","choiceID":"text"}`))
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		var body voiceapi.ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusTooManyRequests || body.Error.Code != voiceapi.CodeRateLimited || w.Header().Get("Retry-After") != "5" {
			t.Fatalf("got %d %s Retry-After %q, want 429 RATE_LIMITED after 5 s", w.Code, body.Error.Code, w.Header().Get("Retry-After"))
		}
	})

	//nolint:paralleltest // Later statements of this test depend on its subtests having finished.
	t.Run("text sessions", func(t *testing.T) {
		t.Parallel()
		b := &testTextVoiceBridge{started: make(chan ksid.ID, 2)}
		g := newTestVoiceGateway(t, b)
		owner := &identityv1.User{ID: ksid.NewID()}
		login := voiceLogin(t, g, owner.ID)
		ticket := func() string {
			r := httptest.NewRequestWithContext(login, http.MethodPost, "/api/voicegateway/v3/voice/session/ticket", strings.NewReader(`{"transport":"text","choiceID":"text"}`))
			r.Header.Set("Origin", "https://mddb.example.com")
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("ticket: %d %s", w.Code, w.Body.String())
			}
			var out voicev3.VoiceSessionTicketResp
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			return out.Ticket
		}
		browser := func(token, origin string) *http.Request {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/voicegateway/v3/voice/session/browser", http.NoBody)
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Sec-WebSocket-Version", "13")
			r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			r.Header.Set("Sec-WebSocket-Protocol", "gomode.session.v3, gomode.ticket."+token)
			r.Header.Set("Origin", origin)
			return r
		}
		wrong := ticket()
		w := httptest.NewRecorder()
		g.serveBrowserTicket(w, browser(wrong, "https://evil.example.com"))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong origin accepted: %d", w.Code)
		}
		t.Run("ticket rejects mismatched subprotocol", func(t *testing.T) {
			token := ticket()
			r := browser(token, "https://mddb.example.com")
			r.Header.Set("Sec-WebSocket-Protocol", "gomode.session.v1, gomode.ticket."+token)
			w := httptest.NewRecorder()
			g.serveBrowserTicket(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("mismatched subprotocol accepted: %d", w.Code)
			}
		})
		first := ticket()
		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			g.serveBrowserTicket(httptest.NewRecorder(), browser(first, "https://mddb.example.com"))
			close(done)
		})
		select {
		case id := <-b.started:
			if id != owner.ID {
				t.Fatal("ticket owner lost")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("text session did not start")
		}
		g.mu.Lock()
		active := g.active
		var id string
		for sid := range g.sessions {
			id = sid
		}
		g.mu.Unlock()
		if active != 1 {
			t.Fatalf("active sessions: %d", active)
		}
		w = httptest.NewRecorder()
		g.serveBrowserTicket(w, browser(first, "https://mddb.example.com"))
		if w.Code != http.StatusUnauthorized {
			t.Fatal("ticket replay accepted")
		}
		stranger := &identityv1.User{ID: ksid.NewID()}
		r := httptest.NewRequestWithContext(reqctx.WithUser(t.Context(), stranger), http.MethodPost, "/api/voicegateway/v2/voice/rtc/"+id, http.NoBody)
		r.SetPathValue("sessionID", id)
		w = httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatal("another user accessed text session")
		}

		for _, protocol := range []string{"", "unexpected.protocol"} {
			badCtx, cancel := context.WithTimeout(t.Context(), time.Second)
			malformed := browser("unused", "")
			malformed = malformed.WithContext(reqctx.WithUser(badCtx, owner))
			malformed.URL.Path = "/api/voicegateway/v3/voice/session"
			malformed.URL.RawQuery = "transport=text&choiceID=text"
			if protocol == "" {
				malformed.Header.Del("Upgrade")
			} else {
				malformed.Header.Set("Sec-WebSocket-Protocol", protocol)
			}
			w = httptest.NewRecorder()
			g.ServeHTTP(w, malformed)
			cancel()
			if w.Code != http.StatusBadRequest {
				t.Fatalf("malformed upgrade accepted: %d", w.Code)
			}
			g.mu.Lock()
			_, stillActive := g.sessions[id]
			g.mu.Unlock()
			if !stillActive {
				t.Fatal("malformed upgrade evicted the live session")
			}
		}

		g.Close(id)
		select {
		case <-done:
			wg.Wait()
		case <-time.After(5 * time.Second):
			t.Fatal("text session did not close")
		}
		g.mu.Lock()
		leaked := g.active != 0 || g.inFlight != 0 || g.activeByUser[owner.ID] != 0
		g.mu.Unlock()
		if leaked {
			t.Fatal("text session reservation leaked")
		}
	})

	t.Run("login lifetime", func(t *testing.T) {
		t.Parallel()
		// offer opens a media session for a new login of user 1 and returns its ID.
		offer := func(t *testing.T, g *voiceGateway) (context.Context, string) {
			if !admitVoice(g, 1) {
				t.Fatal("offer denied")
			}
			ctx, r := reserveVoice(t, g, 1)
			t.Cleanup(r.release)
			_, id, err := g.HandleChoiceOffer(ctx, "m=audio 9", "")
			if err != nil {
				t.Fatal(err)
			}
			return ctx, id
		}
		ended := func(t *testing.T, g *voiceGateway, bridge *testVoiceBridge, id string) {
			bridge.mu.Lock()
			closed := slices.Contains(bridge.closed, id)
			bridge.mu.Unlock()
			g.mu.Lock()
			_, active := g.sessions[id]
			g.mu.Unlock()
			if !closed || active {
				t.Fatalf("bridge closed %v, still tracked %v; want the session ended", closed, active)
			}
		}
		t.Run("revocation ends a media session", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				bridge := &testVoiceBridge{}
				g := newTestVoiceGateway(t, bridge)
				ctx, id := offer(t, g)
				if err := g.logins.Revoke(reqctx.Session(ctx).ID); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				ended(t, g, bridge, id)
				if !admitVoice(g, 1) {
					t.Fatal("ended session kept its admission slot")
				}
			})
		})
		t.Run("a session ends after voiceSessionTTL", func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				bridge := &testVoiceBridge{}
				g := newTestVoiceGateway(t, bridge)
				_, id := offer(t, g)
				time.Sleep(voiceSessionTTL - time.Second)
				synctest.Wait()
				g.mu.Lock()
				_, active := g.sessions[id]
				g.mu.Unlock()
				if !active {
					t.Fatal("session ended before voiceSessionTTL")
				}
				time.Sleep(time.Second)
				synctest.Wait()
				ended(t, g, bridge, id)
			})
		})
		t.Run("revocation ends a text session", func(t *testing.T) {
			t.Parallel()

			b := &testTextVoiceBridge{started: make(chan ksid.ID, 1)}
			g := newTestVoiceGateway(t, b)
			ctx := voiceLogin(t, g, ksid.NewID())
			r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/voicegateway/v3/voice/session?transport=text&choiceID=text", http.NoBody)
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Sec-WebSocket-Version", "13")
			r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			r.Header.Set("Sec-WebSocket-Protocol", "gomode.session.v3")
			done := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				g.ServeHTTP(httptest.NewRecorder(), r)
				close(done)
			})
			select {
			case <-b.started:
			case <-time.After(5 * time.Second):
				t.Fatal("text session did not start")
			}
			if err := g.logins.Revoke(reqctx.Session(ctx).ID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
				wg.Wait()
			case <-time.After(5 * time.Second):
				t.Fatal("revocation did not end the text session")
			}
		})
		t.Run("an inactive login cannot offer", func(t *testing.T) {
			t.Parallel()

			bridge := &testVoiceBridge{}
			g := newTestVoiceGateway(t, bridge)
			ctx := voiceLogin(t, g, 1)
			if err := g.logins.Revoke(reqctx.Session(ctx).ID); err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/voicegateway/v2/voice/rtc/offer", strings.NewReader(`{"sdp":"m=audio 9"}`))
			w := httptest.NewRecorder()
			g.ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("got %d %s, want 401", w.Code, w.Body.String())
			}
			bridge.mu.Lock()
			offers := bridge.next
			bridge.mu.Unlock()
			if offers != 0 || !admitVoice(g, 1) {
				t.Fatalf("bridge offers %d; want none and the admission returned", offers)
			}
		})
	})
	t.Run("writeError", func(t *testing.T) {
		t.Parallel()
		g := newTestVoiceGateway(t, nil)
		for _, tc := range []struct {
			status int
			code   voiceapi.ErrorCode
		}{
			{http.StatusBadRequest, voiceapi.CodeBadRequest},
			{http.StatusUnauthorized, voiceapi.CodeUnauthorized},
			{http.StatusNotFound, voiceapi.CodeNotFound},
			{http.StatusRequestEntityTooLarge, voiceapi.CodeBadRequest},
			{http.StatusTooManyRequests, voiceapi.CodeRateLimited},
			{http.StatusServiceUnavailable, voiceapi.CodeVoiceBridgeUnavailable},
		} {
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", http.NoBody)
			r.Header.Set("X-Request-ID", "rid-1")
			w := httptest.NewRecorder()
			g.writeError(w, r, tc.status, "message")
			var body voiceapi.ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tc.status || body.Error.Code != tc.code || body.Error.RequestID != "rid-1" {
				t.Errorf("%d: got %d %+v, want %s with rid-1", tc.status, w.Code, body.Error, tc.code)
			}
		}
	})
}
