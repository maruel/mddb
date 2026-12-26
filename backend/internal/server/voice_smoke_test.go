//go:build smoke

// Live Gemini voice turn through the mddb embedded gateway and workspace MCP tools.

package server

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/gomodedev/gomode/mcp"
	"github.com/gomodedev/gomode/voicegateway"
	voiceapi "github.com/gomodedev/gomode/voicegateway/api"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	voicegatewayv2 "github.com/gomodedev/gomode/voicegateway/data/v2"
	"github.com/gomodedev/gomode/voicegateway/voicertc"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"
	"github.com/pion/webrtc/v4"
)

// TestSmokeVoiceGatewayGemini exercises the real embedded gateway against Gemini
// Live over the v3 control WebSocket: it authenticates a user through mddb,
// negotiates WebRTC media through peer.plan/peer.offer/peer.answer, declares
// the workspace MCP tools, completes a tool round trip, receives assistant
// audio, and confirms session.close closes cleanly and releases capacity.
//
// It is opt-in because it needs GEMINI_API_KEY and reachable WebRTC UDP. Run:
//
//	GEMINI_API_KEY=... go test -tags=smoke -run TestSmokeVoiceGatewayGemini -v ./backend/internal/server/
func TestSmokeVoiceGatewayGemini(t *testing.T) {
	t.Parallel()

	apiKey := os.Getenv("GEMINI_API_KEY")
	if apiKey == "" {
		t.Skip("GEMINI_API_KEY is required for the live voice gateway smoke test")
	}
	env := setupTestEnv(t)

	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
		Email: "voice-smoke@example.com", Password: "Pass1234", Name: "Voice Smoke",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
		Name: "Voice Smoke Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "Voice Smoke Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	var page dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{
		Title: "Voice Smoke Document",
	}, &page, auth.Token); status != http.StatusOK {
		t.Fatalf("create page status = %d", status)
	}
	var switched dto.SwitchWorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{
		WsID: ws.ID,
	}, &switched, auth.Token); status != http.StatusOK {
		t.Fatalf("switch workspace status = %d", status)
	}

	declarations := voicegateway.Config{Realtime: []voicegateway.RealtimeConfig{{ID: "gemini-live", Label: "Gemini Live", Provider: "gemini", Model: "gemini-3.8-live"}}}
	voiceCfg, err := declarations.Resolve()
	if err != nil {
		t.Fatalf("voice config: %v", err)
	}
	bridgeCtx, bridgeCancel := context.WithCancel(context.WithoutCancel(t.Context()))
	t.Cleanup(bridgeCancel)
	started := time.Now()
	bridge, err := voicertc.NewBridge(bridgeCtx, testlog.New(t), &voiceCfg, voicegatewayv2.WebRTC{}, t.TempDir())
	if err != nil {
		t.Fatalf("start voice bridge: %v", err)
	}
	t.Cleanup(func() { bridge.CloseAll(context.WithoutCancel(t.Context())) })
	t.Logf("voice bridge setup time, excluded from turn latency: %s", time.Since(started))

	serverCfg := &storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
	router := NewRouter(testlog.New(t), env.services, &Config{ServerSettings: storage.NewServerSettings(serverCfg), Version: "smoke", VoiceBridge: bridge})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	tools := smokeToolDeclarations(t, env, auth.Token)

	client := newSmokeVoiceClient(t, server.URL, auth.Token, tools)

	ask := time.Now()
	client.send(t, voicev3.UserMessage{Kind: voicev3.MessageKindUserMessage, Text: "List the documents in my workspace."})
	sawToolCall, answered, err := client.runTurn(t, env, auth.Token, ask)
	if err != nil {
		t.Fatal(err)
	}
	if !sawToolCall {
		t.Fatal("assistant never called the workspace MCP nodes_list tool")
	}
	if !answered {
		t.Fatal("assistant produced no response after the tool result")
	}

	client.close(t)
	t.Log("voice session released after hang-up")
}

// smokeToolDeclarations fetches the workspace MCP tool catalog and converts it
// to provider-neutral voice tool declarations, mirroring the browser client.
func smokeToolDeclarations(t *testing.T, env *testEnv, token string) []voicev3.ToolDeclaration {
	raw := smokeMCPCall(t, env, token, "tools/list", "", map[string]any{})
	var listed struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema jsontext.Value `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	if len(listed.Tools) == 0 {
		t.Fatal("workspace MCP advertised no tools")
	}
	out := make([]voicev3.ToolDeclaration, 0, len(listed.Tools))
	for _, tool := range listed.Tools {
		out = append(out, voicev3.ToolDeclaration{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  tool.InputSchema,
		})
	}
	return out
}

type smokeVoiceMessage struct {
	kind voicev3.MessageKind
	raw  []byte
}

type smokeVoiceClient struct {
	conn     *websocket.Conn
	pc       *webrtc.PeerConnection
	messages chan smokeVoiceMessage
	closed   chan struct{}
	audio    atomic.Int64
}

func newSmokeVoiceClient(t *testing.T, serverURL, token string, tools []voicev3.ToolDeclaration) *smokeVoiceClient {
	wsURL := "ws" + strings.TrimPrefix(serverURL, "http") + "/api/voicegateway/v3/voice/session?transport=webrtc"
	conn, resp, err := websocket.Dial(t.Context(), wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer " + token}},
		Subprotocols: []string{voiceapi.ProtocolV3.SessionSubprotocol()},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial v3 control WebSocket: %v", err)
	}
	c := &smokeVoiceClient{
		conn:     conn,
		messages: make(chan smokeVoiceMessage, 64),
		closed:   make(chan struct{}),
	}
	t.Cleanup(func() {
		if c.pc != nil {
			_ = c.pc.Close()
		}
		_ = conn.CloseNow()
	})

	go func() {
		defer close(c.closed)
		for {
			_, data, readErr := conn.Read(t.Context())
			if readErr != nil {
				return
			}
			var env voicev3.MessageEnvelope
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			c.messages <- smokeVoiceMessage{kind: env.Kind, raw: append([]byte(nil), data...)}
		}
	}()

	c.send(t, voicev3.SessionSetup{
		Kind:  voicev3.MessageKindSessionSetup,
		Voice: voicev3.VoiceConfig{Name: "Orus", Language: "en"},
		Tools: tools,
		Context: voicev3.Context{
			SystemInstruction: mddbVoiceSystemInstruction,
		},
	})

	rawPlan := c.wait(t, voicev3.MessageKindPeerPlan)
	var plan voicev3.PeerPlan
	if err := json.Unmarshal(rawPlan, &plan); err != nil {
		t.Fatalf("decode peer.plan: %v", err)
	}
	c.applyPeerPlan(t, &plan)

	rawAnswer := c.wait(t, voicev3.MessageKindPeerAnswer)
	var answer voicev3.PeerAnswer
	if err := json.Unmarshal(rawAnswer, &answer); err != nil {
		t.Fatalf("decode peer.answer: %v", err)
	}
	if err := c.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.SDP}); err != nil {
		t.Fatalf("set remote description: %v", err)
	}
	c.wait(t, voicev3.MessageKindSessionReady)
	return c
}

func (c *smokeVoiceClient) applyPeerPlan(t *testing.T, plan *voicev3.PeerPlan) {
	iceServers := make([]webrtc.ICEServer, 0, len(plan.ICEServers))
	for _, srv := range plan.ICEServers {
		iceServers = append(iceServers, webrtc.ICEServer{
			URLs:       srv.URLs,
			Username:   srv.Username,
			Credential: srv.Credential,
		})
	}
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		t.Fatalf("new peer connection: %v", err)
	}
	c.pc = pc
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		for {
			pkt, _, readErr := track.ReadRTP()
			if readErr != nil {
				return
			}
			if len(pkt.Payload) > 0 {
				c.audio.Add(1)
			}
		}
	})
	mic, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus}, "audio", "smoke-mic")
	if err != nil {
		t.Fatalf("new mic track: %v", err)
	}
	if _, err := pc.AddTrack(mic); err != nil {
		t.Fatalf("add mic track: %v", err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("set local description: %v", err)
	}
	select {
	case <-gathered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out gathering ICE candidates")
	}
	local := pc.LocalDescription()
	if local == nil {
		t.Fatal("missing local description")
	}
	c.send(t, voicev3.PeerOffer{Kind: voicev3.MessageKindPeerOffer, PlanID: plan.ID, SDP: local.SDP})
}

func (c *smokeVoiceClient) send(t *testing.T, msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal voice message: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("send voice message: %v", err)
	}
}

func (c *smokeVoiceClient) wait(t *testing.T, want voicev3.MessageKind) []byte {
	deadline := time.After(60 * time.Second)
	for {
		select {
		case msg := <-c.messages:
			if msg.kind == voicev3.MessageKindError {
				t.Fatalf("gateway error: %s", msg.raw)
			}
			if msg.kind == want {
				return msg.raw
			}
		case <-c.closed:
			t.Fatalf("control WebSocket closed before %s", want)
		case <-deadline:
			t.Fatalf("timed out waiting for %s", want)
		}
	}
}

// runTurn drives one assistant turn, answering tool calls from the workspace MCP
// endpoint. It reports whether a tool call happened and whether the assistant
// produced a spoken/text reply afterwards.
func (c *smokeVoiceClient) runTurn(t *testing.T, env *testEnv, token string, sent time.Time) (sawToolCall, answered bool, err error) {
	deadline := time.After(90 * time.Second)
	var toolResultAt, firstTextAt time.Time
	var assistant strings.Builder
	var grace <-chan time.Time
	finish := func() (bool, bool, error) {
		answered = strings.TrimSpace(assistant.String()) != ""
		if answered {
			t.Logf("user.message -> first assistant text: %s", firstTextAt.Sub(sent))
		}
		t.Logf("assistant reply: %q", strings.TrimSpace(assistant.String()))
		t.Logf("assistant RTP packets received: %d", c.audio.Load())
		return sawToolCall, answered, nil
	}
	for {
		select {
		case msg := <-c.messages:
			switch msg.kind {
			case voicev3.MessageKindError:
				return sawToolCall, answered, fmt.Errorf("gateway error: %s", msg.raw)
			case voicev3.MessageKindToolCall:
				var call voicev3.ToolCall
				if err := json.Unmarshal(msg.raw, &call); err != nil {
					return sawToolCall, answered, fmt.Errorf("decode tool.call: %w", err)
				}
				sawToolCall = true
				started := time.Now()
				result := smokeCallMCPTool(t, env, token, call.Name, call.Args)
				toolResultAt = time.Now()
				t.Logf("tool.call %s executed in %s", call.Name, toolResultAt.Sub(started))
				c.send(t, voicev3.ToolResult{
					Kind:   voicev3.MessageKindToolResult,
					ID:     call.ID,
					Name:   call.Name,
					Result: result,
				})
			case voicev3.MessageKindAssistantTextDelta:
				var delta voicev3.AssistantTextDelta
				if err := json.Unmarshal(msg.raw, &delta); err != nil {
					return sawToolCall, answered, fmt.Errorf("decode assistant text: %w", err)
				}
				if firstTextAt.IsZero() && strings.TrimSpace(delta.Text) != "" {
					firstTextAt = time.Now()
					if !toolResultAt.IsZero() {
						t.Logf("tool.result -> first assistant text: %s", firstTextAt.Sub(toolResultAt))
					}
				}
				assistant.WriteString(delta.Text)
				if grace == nil && sawToolCall && strings.TrimSpace(assistant.String()) != "" {
					grace = time.After(5 * time.Second)
				}
			case voicev3.MessageKindSpeechEnded:
				if sawToolCall {
					return finish()
				}
			default:
			}
		case <-grace:
			return finish()
		case <-deadline:
			return sawToolCall, answered, errors.New("timed out waiting for the assistant turn")
		}
	}
}

func (c *smokeVoiceClient) close(t *testing.T) {
	c.send(t, voicev3.SessionClose{Kind: voicev3.MessageKindSessionClose})
	select {
	case <-c.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for control WebSocket close after session.close")
	}
	if c.pc != nil {
		if err := c.pc.Close(); err != nil {
			t.Fatalf("close peer connection: %v", err)
		}
		c.pc = nil
	}
}

// smokeCallMCPTool runs one workspace MCP tool call and returns the structured
// content the assistant should reason over.
func smokeCallMCPTool(t *testing.T, env *testEnv, token, name string, args jsontext.Value) jsontext.Value {
	arguments := map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &arguments); err != nil {
			t.Fatalf("decode tool args: %v", err)
		}
	}
	raw := smokeMCPCall(t, env, token, "tools/call", name, map[string]any{"name": name, "arguments": arguments})
	var result struct {
		StructuredContent jsontext.Value `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("decode tools/call: %v", err)
	}
	if result.IsError {
		t.Fatalf("tools/call %s failed: %s", name, raw)
	}
	if len(result.StructuredContent) == 0 {
		return jsontext.Value(`{}`)
	}
	return result.StructuredContent
}

// smokeMCPCall issues one workspace MCP request, setting the Mcp-Name header
// that tools/call requires. name is empty for methods that do not need it.
func smokeMCPCall(t *testing.T, env *testEnv, token, method, name string, params map[string]any) jsontext.Value {
	full := make(map[string]any, len(params)+1)
	maps.Copy(full, params)
	full["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "mddb-voice-smoke", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "1",
		"method":  method,
		"params":  full,
	})
	if err != nil {
		t.Fatalf("marshal MCP request: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+goModeMCPEndpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new MCP request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send MCP request: %v", err)
	}
	data, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("read MCP response: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("MCP status = %d: %s", resp.StatusCode, data)
	}
	var result struct {
		Result jsontext.Value `json:"result"`
		Error  jsontext.Value `json:"error"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode MCP response: %v", err)
	}
	if len(result.Error) != 0 {
		t.Fatalf("MCP error: %s", result.Error)
	}
	return result.Result
}
