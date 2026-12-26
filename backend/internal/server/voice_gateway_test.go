// Tests mddb embedded voice gateway binding to mddb users, tickets, and revocable login lifetimes.

package server

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gomodedev/gomode/voicegateway"
	voiceapi "github.com/gomodedev/gomode/voicegateway/api"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/storage/identity"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"
)

type testTextVoiceBridge struct {
	started chan ksid.ID
}

func (b *testTextVoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{
		Defaults: []voicev3.VoiceChoiceDefault{{Transport: voicev3.VoiceTransportText, ID: "text"}},
		Choices:  []voicev3.VoiceChoice{{ID: "text", Label: "Local text", Transports: []voicev3.VoiceTransport{voicev3.VoiceTransportText}}},
	}
}

func (b *testTextVoiceBridge) ServeSession(ctx context.Context, _ http.ResponseWriter, _ *http.Request, start voicegateway.SessionStart) error {
	if start.ChoiceID != "text" || start.Transport != voicev3.VoiceTransportText {
		return fmt.Errorf("unexpected start %+v", start)
	}
	b.started <- reqctx.User(ctx).ID
	<-ctx.Done()
	return nil
}

func newTestVoiceGateway(t *testing.T, bridge voicegateway.Server) (http.Handler, *identity.SessionService) {
	logins, err := identity.NewSessionService(filepath.Join(t.TempDir(), "sessions.jsonl"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return newVoiceGateway(testlog.New(t), logins, bridge), logins
}

func voiceLogin(t *testing.T, logins *identity.SessionService, owner ksid.ID) context.Context {
	login, err := logins.Create(owner, ksid.NewID().String(), "test", "", "", apidto.FromTime(time.Now().Add(24*time.Hour)), 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx := reqctx.WithUser(t.Context(), &identityv1.User{ID: owner})
	return reqctx.WithSessionID(reqctx.WithSession(ctx, login), login.ID)
}

func TestVoiceGateway(t *testing.T) {
	t.Parallel()

	t.Run("ticket redemption restores mddb owner and login revocation ends session", func(t *testing.T) {
		t.Parallel()
		b := &testTextVoiceBridge{started: make(chan ksid.ID, 1)}
		h, logins := newTestVoiceGateway(t, b)
		owner := ksid.NewID()
		loginCtx := voiceLogin(t, logins, owner)

		ticketReq := httptest.NewRequestWithContext(loginCtx, http.MethodPost, "/api/voicegateway/v3/voice/session/ticket", strings.NewReader(`{"transport":"text","choiceID":"text"}`))
		ticketReq.Header.Set("Origin", "https://mddb.example.com")
		ticketW := httptest.NewRecorder()
		h.ServeHTTP(ticketW, ticketReq)
		if ticketW.Code != http.StatusOK {
			t.Fatalf("ticket: %d %s", ticketW.Code, ticketW.Body.String())
		}
		var out voicev3.VoiceSessionTicketResp
		if err := json.Unmarshal(ticketW.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}

		wsReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/voicegateway/v3/voice/session/browser", http.NoBody)
		wsReq.Header.Set("Connection", "Upgrade")
		wsReq.Header.Set("Upgrade", "websocket")
		wsReq.Header.Set("Sec-WebSocket-Version", "13")
		wsReq.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		wsReq.Header.Set("Sec-WebSocket-Protocol", voiceapi.ProtocolV3.SessionSubprotocol()+", gomode.ticket."+out.Ticket)
		wsReq.Header.Set("Origin", "https://mddb.example.com")

		done := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			h.ServeHTTP(httptest.NewRecorder(), wsReq)
			close(done)
		})
		select {
		case got := <-b.started:
			if got != owner {
				t.Fatalf("ticket owner = %v, want %v", got, owner)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("session did not start")
		}

		if err := logins.Revoke(reqctx.Session(loginCtx).ID); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
			wg.Wait()
		case <-time.After(5 * time.Second):
			t.Fatal("revocation did not end session")
		}
	})

	t.Run("inactive login cannot start a session", func(t *testing.T) {
		t.Parallel()
		h, logins := newTestVoiceGateway(t, &testVoiceBridge{})
		ctx := voiceLogin(t, logins, 1)
		if err := logins.Revoke(reqctx.Session(ctx).ID); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/voicegateway/v3/voice/session?transport=webrtc", http.NoBody)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		req.Header.Set("Sec-WebSocket-Protocol", voiceapi.ProtocolV3.SessionSubprotocol())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("got %d %s, want 401", w.Code, w.Body.String())
		}
	})
}
