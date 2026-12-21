// Tests authenticated Go Mode MCP reads and writes and embedded voice gateway access.

package server

import (
	"bufio"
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
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maruel/mddb/backend/internal/server/handlers"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"

	"github.com/coder/websocket"
	"github.com/gomodedev/gomode"
	"github.com/gomodedev/gomode/mcp"
	"github.com/gomodedev/gomode/voicegateway"
	voiceapi "github.com/gomodedev/gomode/voicegateway/api"
	voicev3 "github.com/gomodedev/gomode/voicegateway/api/v3"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/mcpschema"
	"github.com/maruel/mddb/backend/internal/server/reqctx"
	"github.com/maruel/mddb/backend/internal/server/sse"
	"github.com/maruel/mddb/backend/internal/storage"
)

type testVoiceBridge struct {
	mu     sync.Mutex
	next   int
	closed []string
}

func (b *testVoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{
		Defaults: []voicev3.VoiceChoiceDefault{{Transport: voicev3.VoiceTransportWebRTC, ID: "default"}},
		Choices:  []voicev3.VoiceChoice{{ID: "default", Label: "Default", Transports: []voicev3.VoiceTransport{voicev3.VoiceTransportWebRTC}}},
	}
}

func (b *testVoiceBridge) ServeSession(context.Context, http.ResponseWriter, *http.Request, voicegateway.SessionStart) error {
	return nil
}

func (b *testVoiceBridge) HandleChoiceOffer(_ context.Context, sdp, _ string) (answer, sessionID string, err error) {
	if sdp == "invalid" {
		return "", "", errors.New("invalid SDP")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	return "answer", fmt.Sprintf("session-%d", b.next), nil
}

func (b *testVoiceBridge) Close(id string) {
	b.mu.Lock()
	b.closed = append(b.closed, id)
	b.mu.Unlock()
}

type testVoiceChoiceBridge struct {
	testVoiceBridge
}

func (b *testVoiceChoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{
		Defaults: []voicev3.VoiceChoiceDefault{{Transport: voicev3.VoiceTransportWebRTC, ID: "live"}},
		Choices:  []voicev3.VoiceChoice{{ID: "live", Label: "Live", Transports: []voicev3.VoiceTransport{voicev3.VoiceTransportWebRTC}}},
	}
}

func (b *testVoiceChoiceBridge) HandleChoiceOffer(ctx context.Context, sdp, choiceID string) (answer, sessionID string, err error) {
	if choiceID != "live" {
		return "", "", fmt.Errorf("unexpected voice choice %q", choiceID)
	}
	return b.testVoiceBridge.HandleChoiceOffer(ctx, sdp, choiceID)
}

//nolint:paralleltest,tparallel // Later statements of this test depend on its subtests having finished.
func TestGoModeVoiceGateway(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{
		Email: "voice@example.com", Password: "Pass1234", Name: "Voice",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	serverCfg := &storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
	bridge := &testVoiceChoiceBridge{}
	router := NewRouter(testlog.New(t), env.services, &Config{ServerSettings: storage.NewServerSettings(serverCfg), Version: "test", VoiceBridge: bridge})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	discoveryReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/.well-known/gomode.json", http.NoBody)
	if err != nil {
		t.Fatalf("new discovery request: %v", err)
	}
	resp, err := http.DefaultClient.Do(discoveryReq)
	if err != nil {
		t.Fatalf("get discovery: %v", err)
	}
	var settings gomode.Settings
	if err := json.UnmarshalRead(resp.Body, &settings); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close discovery: %v", err)
	}
	if settings.WebShell.BridgeVersion != 3 {
		t.Fatalf("bridge version = %d, want 3", settings.WebShell.BridgeVersion)
	}
	if settings.WebShell.VoiceGateway.URL != "/" || !settings.WebShell.VoiceGateway.AuthRequired {
		t.Fatalf("voice discovery = %+v", settings.WebShell.VoiceGateway)
	}

	type voiceRouteCase struct {
		name, method, path, body string
		want                     int
	}
	routes := []voiceRouteCase{
		{name: "v2/choices", method: http.MethodGet, path: "/api/voicegateway/v2/voice/choices", want: http.StatusOK},
		{name: "v2/info", method: http.MethodGet, path: "/api/voicegateway/v2/voice/info", want: http.StatusOK},
		{name: "v2/offer", method: http.MethodPost, path: "/api/voicegateway/v2/voice/rtc/offer", body: `{}`, want: http.StatusBadRequest},
		{name: "v2/diagnostics", method: http.MethodPost, path: "/api/voicegateway/v2/voice/rtc/session/diagnostics", body: `{}`, want: http.StatusNotFound},
		{name: "v2/close", method: http.MethodPost, path: "/api/voicegateway/v2/voice/rtc/session", want: http.StatusNotFound},
		{name: "v3/choices", method: http.MethodGet, path: "/api/voicegateway/v3/voice/choices", want: http.StatusOK},
		{name: "v3/info", method: http.MethodGet, path: "/api/voicegateway/v3/voice/info", want: http.StatusOK},
		{name: "v3/ticket", method: http.MethodPost, path: "/api/voicegateway/v3/voice/session/ticket", body: `{}`, want: http.StatusBadRequest},
		{name: "v3/session", method: http.MethodGet, path: "/api/voicegateway/v3/voice/session", want: http.StatusBadRequest},
	}
	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			for _, authCase := range []struct {
				name, token string
				want        int
			}{
				{name: "anonymous", want: http.StatusUnauthorized},
				{name: "authenticated", token: auth.Token, want: tc.want},
			} {
				t.Run(authCase.name, func(t *testing.T) {
					req, err := http.NewRequestWithContext(t.Context(), tc.method, server.URL+tc.path, strings.NewReader(tc.body))
					if err != nil {
						t.Fatalf("new request: %v", err)
					}
					if authCase.token != "" {
						req.Header.Set("Authorization", "Bearer "+authCase.token)
					}
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Fatalf("voice request: %v", err)
					}
					if strings.HasSuffix(tc.name, "/choices") && authCase.token != "" {
						var choices voicev3.VoiceChoicesResp
						if err := json.UnmarshalRead(resp.Body, &choices); err != nil {
							t.Errorf("decode voice choices: %v", err)
						} else if choices.DefaultChoiceID(voicev3.VoiceTransportWebRTC) != "live" || len(choices.Choices) != 1 || choices.Choices[0].ID != "live" {
							t.Errorf("voice choices = %+v", choices)
						}
					}
					if err := resp.Body.Close(); err != nil {
						t.Fatalf("close voice response: %v", err)
					}
					if resp.StatusCode != authCase.want {
						t.Fatalf("voice status = %d, want %d", resp.StatusCode, authCase.want)
					}
				})
			}
		})
	}

	var other dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{
		Email: "other-voice@example.com", Password: "Pass1234", Name: "Other Voice",
	}, &other, ""); status != http.StatusOK {
		t.Fatalf("register second user status = %d", status)
	}
	voiceRequest := func(path, body, token string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("new voice request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("voice request: %v", err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatalf("close voice response: %v", err)
		}
		return resp.StatusCode
	}
	offer := "/api/voicegateway/v2/voice/rtc/offer"
	if status := voiceRequest(offer, `{"sdp":"m=audio 9"}`, auth.Token); status != http.StatusOK {
		t.Fatalf("valid offer status = %d", status)
	}
	if status := voiceRequest(offer, `{}`, auth.Token); status != http.StatusBadRequest {
		t.Fatalf("malformed reconnect status = %d", status)
	}
	if status := voiceRequest(offer, `{"sdp":"invalid"}`, auth.Token); status != http.StatusInternalServerError {
		t.Fatalf("bridge-rejected reconnect status = %d", status)
	}
	bridge.mu.Lock()
	closed := append([]string(nil), bridge.closed...)
	bridge.mu.Unlock()
	if len(closed) != 0 {
		t.Fatalf("rejected reconnect closed active session: %v", closed)
	}
	if status := voiceRequest("/api/voicegateway/v2/voice/rtc/session-1/diagnostics", `{}`, auth.Token); status != http.StatusOK {
		t.Fatalf("original session after rejected reconnect status = %d", status)
	}
	if status := voiceRequest(offer, `{"sdp":"m=audio 9"}`, auth.Token); status != http.StatusOK {
		t.Fatalf("replacement offer status = %d", status)
	}
	bridge.mu.Lock()
	if len(bridge.closed) != 1 || bridge.closed[0] != "session-1" {
		t.Fatalf("replaced session closes = %v", bridge.closed)
	}
	bridge.mu.Unlock()
	if status := voiceRequest("/api/voicegateway/v2/voice/rtc/session-1/diagnostics", `{}`, auth.Token); status != http.StatusNotFound {
		t.Fatalf("replaced session diagnostics status = %d", status)
	}
	diagnostics := "/api/voicegateway/v2/voice/rtc/session-2/diagnostics"
	closeSession := "/api/voicegateway/v2/voice/rtc/session-2"
	for _, path := range []string{diagnostics, closeSession} {
		if status := voiceRequest(path, `{}`, other.Token); status != http.StatusNotFound {
			t.Fatalf("cross-user request %s status = %d", path, status)
		}
	}
	if status := voiceRequest(diagnostics, `{}`, auth.Token); status != http.StatusOK {
		t.Fatalf("owner diagnostics status = %d", status)
	}
	if status := voiceRequest(closeSession, `{}`, auth.Token); status != http.StatusOK {
		t.Fatalf("owner close status = %d", status)
	}
	if status := voiceRequest(diagnostics, `{}`, auth.Token); status != http.StatusNotFound {
		t.Fatalf("closed session diagnostics status = %d", status)
	}
	if status := voiceRequest(offer, `{"sdp":"m=audio 9"}`, auth.Token); status != http.StatusTooManyRequests {
		t.Fatalf("offer rate limit status = %d", status)
	}
	for _, tc := range []struct {
		path, token string
		status      int
		code        voiceapi.ErrorCode
	}{
		{path: offer, token: auth.Token, status: http.StatusTooManyRequests, code: voiceapi.CodeRateLimited},
		{path: diagnostics, token: other.Token, status: http.StatusNotFound, code: voiceapi.CodeNotFound},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+tc.path, strings.NewReader(`{"sdp":"m=audio 9"}`))
		if err != nil {
			t.Fatalf("new error request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+tc.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("voice error request: %v", err)
		}
		if resp.StatusCode != tc.status || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("error response status/content-type = %d/%q", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		// The user spent its burst, so the next offer waits for one token: a third of a minute.
		if retry, err := strconv.Atoi(resp.Header.Get("Retry-After")); tc.status == http.StatusTooManyRequests && (err != nil || retry < 1 || retry > 20) {
			t.Fatalf("offer Retry-After = %q, want at most the 20 s until the next offer", resp.Header.Get("Retry-After"))
		}
		var got voiceapi.ErrorResponse
		if err := json.UnmarshalRead(resp.Body, &got); err != nil {
			t.Fatalf("decode voice error: %v", err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatalf("close error response: %v", err)
		}
		if got.Error.Code != tc.code || got.Error.Message == "" {
			t.Fatalf("voice error = %+v, want code %s", got.Error, tc.code)
		}
	}
}

// TestGoModeMCPUsesDefaultWorkspaceAfterLRUClear guards that the MCP surface
// resolves the same default workspace the UI shows when the account has not
// recorded a recent workspace yet, instead of rejecting the request.
func TestGoModeMCPUsesDefaultWorkspaceAfterLRUClear(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{
		Email: "gomode-no-lru@example.com", Password: "Pass1234", Name: "No LRU",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/organizations", dto.CreateOrganizationRequest{
		Name: "No LRU Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "No LRU Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	var page dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "No LRU page"}, &page, auth.Token); status != http.StatusOK {
		t.Fatalf("create page status = %d", status)
	}

	// An account that never switched a workspace has no recorded recent one.
	if _, err := env.services.User.Modify(auth.User.ID, func(u *identityv1.User) error {
		u.Settings.LastActiveWorkspaces = nil
		return nil
	}); err != nil {
		t.Fatalf("clear active workspaces: %v", err)
	}

	result := callMCPNamedAt(t, env, auth.Token, goModeMCPEndpoint+"?workspaceId="+ws.ID.String(), "resources/list", map[string]any{}, "")
	var listed mcp.ResourcesListResult
	if err := json.Unmarshal(result, &listed); err != nil {
		t.Fatalf("decode resources/list: %v", err)
	}
	if len(listed.Resources) != 3 || listed.Resources[0].URI != voiceItemsURI || listed.Resources[1].URI != voiceContextURI || listed.Resources[2].Name != page.ID.String() {
		t.Fatalf("resources = %#v, want the default workspace page", listed.Resources)
	}
	for i, resource := range listed.Resources {
		marked := resource.Meta[gomode.ModelContextMetaKey] == true
		if marked != (i < 2) {
			t.Fatalf("resource %q model context = %v", resource.URI, marked)
		}
	}
}

func TestGoModeMCP(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{
		Email: "gomode@example.com", Password: "Pass1234", Name: "Go Mode",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/organizations", dto.CreateOrganizationRequest{
		Name: "Go Mode Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "Go Mode Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	createPage := func(parentID, title string) dto.CreatePageResponse {
		var page dto.CreatePageResponse
		path := "/api/v1/workspaces/" + ws.ID.String() + "/nodes/" + parentID + "/page/create"
		if status := env.doJSON(t, http.MethodPost, path, dto.CreatePageRequest{Title: title}, &page, auth.Token); status != http.StatusOK {
			t.Fatalf("create %q status = %d", title, status)
		}
		return page
	}
	root := createPage("0", "Root")
	child := createPage(root.ID.String(), "Child")
	grandchild := createPage(child.ID.String(), "Grandchild")
	var switched dto.SwitchWorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{
		WsID: ws.ID,
	}, &switched, auth.Token); status != http.StatusOK {
		t.Fatalf("switch workspace status = %d", status)
	}

	// MCP is a POST transport for reads; no database commit is allowed.
	env.services.RootRepo = nil
	result := callMCPNamedAt(t, env, auth.Token, goModeMCPEndpoint+"?workspaceId="+ws.ID.String(), "resources/list", map[string]any{}, "")
	var listed mcp.ResourcesListResult
	if err := json.Unmarshal(result, &listed); err != nil {
		t.Fatalf("decode resources/list: %v", err)
	}
	want := map[string]string{
		"items":                "Workspace root nodes",
		"context":              "Conversation focus and watched resources",
		root.ID.String():       "Root",
		child.ID.String():      "Child",
		grandchild.ID.String(): "Grandchild",
	}
	if len(listed.Resources) != len(want) {
		t.Fatalf("resources/list returned %d resources, want %d", len(listed.Resources), len(want))
	}
	for _, resource := range listed.Resources {
		id := resource.Name
		if title, ok := want[id]; !ok || resource.Title != title {
			t.Errorf("unexpected resource %q (%q)", id, resource.Title)
		}
	}

	// A client can declare any content type, including multipart, for the MCP
	// transport. That declaration must not bypass the read-only body limit.
	bodyLimit := storage.DefaultServerQuotas(false).MaxRequestBodyBytes
	params := map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "mddb-test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": "resources/list", "params": params})
	if err != nil {
		t.Fatalf("marshal MCP request: %v", err)
	}
	body = append(body, strings.Repeat(" ", int(bodyLimit))...)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+goModeMCPEndpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create oversized MCP request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+auth.Token)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=test")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Mcp-Method", "resources/list")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("send oversized MCP request: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized multipart MCP status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
	}
}

// TestMCPToolSchemas validates every advertised workspace tool and
// guards the parameter header mapping, so a malformed read-only catalog fails
// the build instead of the request path.
func TestMCPToolSchemas(t *testing.T) {
	t.Parallel()

	registry := &workspaceRegistry{}
	if err := registry.validateTools(); err != nil {
		t.Fatalf("validateTools() error: %v", err)
	}

	// Every advertised tool carries no header-mirrored parameters; the empty
	// expectations catch an accidental x-mcp-header or a renamed tool.
	expectedHeaders := map[string]map[string]string{
		"workspaces_list":      {},
		"workspace_select":     {},
		"nodes_list":           {},
		"node_read":            {},
		"node_show_on_glasses": {},
		"node_update":          {},
		"page_create":          {},
		"table_create":         {},
		"node_append":          {},
		"record_read":          {},
		"records_query":        {},
	}
	specs := registry.allSpecs()
	if len(specs) != len(expectedHeaders) {
		t.Fatalf("specs = %d, want %d", len(specs), len(expectedHeaders))
	}
	for _, spec := range specs {
		t.Run(spec.Name, func(t *testing.T) {
			t.Parallel()

			want, ok := expectedHeaders[spec.Name]
			if !ok {
				t.Fatalf("unexpected tool %q", spec.Name)
			}
			params, err := mcp.HeaderParams(spec.InputSchema)
			if err != nil {
				t.Fatalf("HeaderParams() error: %v", err)
			}
			got := make(map[string]string, len(params))
			for _, param := range params {
				if len(param.Path) != 1 {
					t.Fatalf("header %q path = %v, want one property", param.Header, param.Path)
				}
				got[param.Path[0]] = param.Header
			}
			if len(got) != len(want) {
				t.Fatalf("headers = %v, want %v", got, want)
			}
			for property, header := range want {
				if got[property] != header {
					t.Fatalf("header for %q = %q, want %q", property, got[property], header)
				}
			}
		})
	}
}

// TestGoModeMCPResourceSubscription verifies that an MCP client subscribed to a
// node resource is notified over the SSE stream when that page changes.
func TestGoModeMCPResourceSubscription(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	// The router normally wires the broker; unit tests construct services directly.
	env.services.Broker = sse.NewBroker()
	token, wsID := setupGoModeWorkspace(t, env, "gomode-subscribe@example.com")

	created := callMCPTool(t, env, token, "page_create", map[string]any{"title": "Watched", "content": "Before"})
	if created.IsError {
		t.Fatalf("page_create = %#v", created)
	}
	id := created.StructuredContent.Node.ID
	uri := fmt.Sprintf("mddb://workspaces/%s/nodes/%s", wsID, id)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": "1", "method": "subscriptions/listen",
		"params": map[string]any{
			"notifications": map[string]any{"resourceSubscriptions": []string{uri}},
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
				"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "mddb-test", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal subscriptions/listen: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.server.URL+goModeMCPEndpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create subscription request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open subscription: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("subscription status = %d", resp.StatusCode)
	}

	// The handler captures its dedup baseline before acknowledging, so a write
	// that lands after the acknowledgment is reported as a change.
	reader := bufio.NewReader(resp.Body)
	readSSEUntil(t, reader, "subscriptions/acknowledged")

	updated := callMCPTool(t, env, token, "node_update", map[string]any{"nodeId": id, "expectedRevision": callMCPTool(t, env, token, "node_read", map[string]any{"nodeId": id}).StructuredContent.Node.Revision, "title": "Watched", "content": "After"})
	if updated.IsError {
		t.Fatalf("node_update = %#v", updated)
	}
	frame := readSSEUntil(t, reader, "notifications/resources/updated")
	if !strings.Contains(frame, uri) {
		t.Fatalf("update notification = %q, want uri %q", frame, uri)
	}
}

// readSSEUntil reads the stream line by line until one contains substr.
func readSSEUntil(t *testing.T, r *bufio.Reader, substr string) string {
	var seen strings.Builder
	for {
		line, err := r.ReadString('\n')
		seen.WriteString(line)
		if strings.Contains(line, substr) {
			return line
		}
		if err != nil {
			t.Fatalf("SSE stream ended before %q: %v\n%s", substr, err, seen.String())
		}
	}
}

// mcpToolOutcome is the decoded tools/call result shared by the MCP write tests.
type mcpToolOutcome struct {
	Meta              map[string]jsontext.Value `json:"_meta"`
	IsError           bool                      `json:"isError"`
	StructuredContent struct {
		Error string               `json:"error"`
		Node  mcpschema.NodeDetail `json:"node"`
	} `json:"structuredContent"`
}

// setupGoModeWorkspace registers a user who owns an organization and workspace,
// making them an editor, and switches to it. It returns the bearer token and the
// workspace ID.
func setupGoModeWorkspace(t testing.TB, env *testEnv, email string) (string, ksid.ID) {
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{
		Email: email, Password: "Pass1234", Name: "Go Mode",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/organizations", dto.CreateOrganizationRequest{
		Name: "Go Mode Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "Go Mode Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	var switched dto.SwitchWorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{
		WsID: ws.ID,
	}, &switched, auth.Token); status != http.StatusOK {
		t.Fatalf("switch workspace status = %d", status)
	}
	return auth.Token, ws.ID
}

// workspaceAdmission returns the access a registry binds at admission; streams
// end when the current access differs from it.
func workspaceAdmission(t testing.TB, svc *handlers.Services, u *identityv1.User, wsID ksid.ID) handlers.WorkspaceAccess {
	access, err := svc.WorkspaceAccess(u, wsID)
	if err != nil {
		t.Fatal(err)
	}
	return access
}

// TestGoModeMCPWriteTools verifies that an editor can create, append to, and
// replace a page and create a table through MCP, and that the edits persist for reads.
func TestGoModeMCPWriteTools(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, _ := setupGoModeWorkspace(t, env, "gomode-write@example.com")

	listed := callMCP(t, env, token, "tools/list", map[string]any{})
	var tools mcp.ToolsListResult
	if err := json.Unmarshal(listed, &tools); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	names := make(map[string]bool, len(tools.Tools))
	for _, tool := range tools.Tools {
		names[tool.Name] = true
		// Every workspace tool sends openWorldHint false, and every tool that
		// can write sends destructiveHint, true only for node_update.
		a := tool.Annotations
		if a == nil || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s annotations = %+v, want openWorldHint false", tool.Name, a)
			continue
		}
		if !a.ReadOnlyHint && (a.DestructiveHint == nil || *a.DestructiveHint != (tool.Name == "node_update")) {
			t.Errorf("%s destructiveHint = %v", tool.Name, a.DestructiveHint)
		}
	}
	for _, want := range []string{"node_update", "page_create", "table_create", "node_append"} {
		if !names[want] {
			t.Fatalf("tools/list missing %q: %v", want, names)
		}
	}

	created := callMCPTool(t, env, token, "page_create", map[string]any{"title": "Agent page", "content": "First"})
	if created.IsError || created.StructuredContent.Node.Content != "First" || created.StructuredContent.Node.Type != "document" {
		t.Fatalf("page_create = %#v, want created page", created)
	}
	id := created.StructuredContent.Node.ID

	table := callMCPTool(t, env, token, "table_create", map[string]any{
		"parentId": id, "title": "Tasks", "properties": []map[string]any{
			{"name": "Task", "type": "text"},
			{"name": "Done", "type": "checkbox"},
		},
	})
	if node := table.StructuredContent.Node; table.IsError || node.Type != "table" || node.Title != "Tasks" || node.ParentID != id {
		t.Fatalf("table_create = %#v, want child table", table)
	}
	tableRead := callMCPTool(t, env, token, "node_read", map[string]any{"nodeId": table.StructuredContent.Node.ID})
	if node := tableRead.StructuredContent.Node; tableRead.IsError || len(node.Properties) != 2 || node.Properties[0].Name != "Task" || node.Properties[0].Type != "text" || node.Properties[1].Name != "Done" || node.Properties[1].Type != "checkbox" {
		t.Fatalf("node_read table = %#v, want persisted column schema", tableRead)
	}
	rootTable := callMCPTool(t, env, token, "table_create", map[string]any{"title": "Root table", "properties": []any{}})
	if node := rootTable.StructuredContent.Node; rootTable.IsError || node.Type != "table" || node.ParentID != "0" {
		t.Fatalf("table_create = %#v, want root table", rootTable)
	}
	for _, name := range []string{"page_create", "table_create"} {
		args := map[string]any{"parentId": "invalid", "title": "Invalid"}
		if name == "table_create" {
			args["properties"] = []any{}
		}
		invalid := callMCPTool(t, env, token, name, args)
		if !invalid.IsError {
			t.Fatalf("%s with invalid parent = %#v, want a tool error", name, invalid)
		}
	}

	appended := callMCPTool(t, env, token, "node_append", map[string]any{"nodeId": id, "content": "Second", "expectedRevision": callMCPTool(t, env, token, "node_read", map[string]any{"nodeId": id}).StructuredContent.Node.Revision})
	if got := appended.StructuredContent.Node.Content; got != "First\n\nSecond" {
		t.Fatalf("node_append content = %q, want %q", got, "First\n\nSecond")
	}

	updated := callMCPTool(t, env, token, "node_update", map[string]any{"nodeId": id, "expectedRevision": callMCPTool(t, env, token, "node_read", map[string]any{"nodeId": id}).StructuredContent.Node.Revision, "title": "Renamed", "content": "Replaced"})
	if node := updated.StructuredContent.Node; node.Title != "Renamed" || node.Content != "Replaced" {
		t.Fatalf("node_update node = %#v, want renamed and replaced", node)
	}

	read := callMCPTool(t, env, token, "node_read", map[string]any{"nodeId": id})
	if node := read.StructuredContent.Node; node.Title != "Renamed" || node.Content != "Replaced" {
		t.Fatalf("node_read node = %#v, want the update to persist", node)
	}

	missing := callMCPTool(t, env, token, "node_update", map[string]any{"nodeId": ksid.ID(0).String(), "title": "x", "content": "y"})
	if !missing.IsError {
		t.Fatalf("node_update on a missing node = %#v, want a tool error", missing)
	}
}

// TestGoModeMCPRefusalsMatchHTTP verifies that each MCP write tool reports a
// quota refusal with the code, message and details that the equivalent HTTP
// route returns.
func TestGoModeMCPRefusalsMatchHTTP(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	// The cases write more than a user's write burst; quota refusals, not the
	// shared write rate, are under test.
	admin, _ := setupGoModeWorkspace(t, env, "gomode-refusals-admin@example.com")
	env.publishWriteRate(t, admin, 0)
	token, wsID := setupGoModeWorkspace(t, env, "gomode-quota@example.com")
	base := "/api/v1/workspaces/" + wsID.String() + "/nodes/"
	var page dto.CreatePageResponse
	if code := env.doJSON(t, http.MethodPost, base+"0/page/create", dto.CreatePageRequest{Title: "Page", Content: "Body"}, &page, token); code != http.StatusOK {
		t.Fatal(code)
	}
	revision := func() string {
		var node dto.NodeResponse
		if code := env.doJSON(t, http.MethodGet, base+page.ID.String(), nil, &node, token); code != http.StatusOK {
			t.Fatal(code)
		}
		return node.Revision
	}
	if _, err := env.wsService.Modify(wsID, func(w *identityv1.Workspace) error {
		w.Quotas.MaxStorageBytes = 0
		w.Quotas.MaxPages = 7
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	env.fileStore.InvalidateWorkspaceStore(wsID)

	for _, c := range []struct {
		tool  string
		args  func() map[string]any
		route string
		body  func() any
	}{
		{
			"page_create", func() map[string]any { return map[string]any{"title": "New", "content": "Grown body"} },
			"0/page/create", func() any { return dto.CreatePageRequest{Title: "New", Content: "Grown body"} },
		},
		{
			"table_create", func() map[string]any {
				return map[string]any{"title": "New", "properties": []map[string]any{{"name": "key", "type": "text"}}}
			},
			"0/table/create", func() any {
				return dto.CreateTableRequest{Title: "New", Properties: []dto.Property{{Name: "key", Type: "text"}}}
			},
		},
		{
			"node_update", func() map[string]any {
				return map[string]any{"nodeId": page.ID.String(), "expectedRevision": revision(), "title": "Page", "content": "A much longer body that grows the page"}
			},
			page.ID.String() + "/page", func() any {
				return dto.UpdatePageRequest{ExpectedRevision: revision(), Title: "Page", Content: "A much longer body that grows the page"}
			},
		},
		{
			"node_append", func() map[string]any {
				return map[string]any{"nodeId": page.ID.String(), "expectedRevision": revision(), "content": "More"}
			},
			page.ID.String() + "/page/append", func() any { return dto.AppendPageRequest{ExpectedRevision: revision(), Content: "More"} },
		},
	} {
		t.Run(c.tool, func(t *testing.T) {
			t.Parallel()

			var httpErr dto.ErrorResponse
			if code := env.doJSON(t, http.MethodPost, base+c.route, c.body(), &httpErr, token); code != http.StatusTooManyRequests {
				t.Fatalf("HTTP %s = %d %+v, want 429", c.route, code, httpErr)
			}
			if httpErr.Details["resource"] != "storage bytes" || httpErr.Details["limit"] != float64(0) {
				t.Fatalf("HTTP quota details = %+v", httpErr.Details)
			}
			expectMCPRefusal(t, env, token, c.tool, c.args(), httpErr)
		})
	}
}

// TestGoModeMCPWriteRate checks that equivalent HTTP and MCP mutations share
// one write rate while reads stay uncharged.
func TestGoModeMCPWriteRate(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	// The first account is the global administrator that publishes the rate.
	admin, _ := setupGoModeWorkspace(t, env, "rate-admin@example.com")
	type account struct{ token, base string }
	httpWrite := func(t *testing.T, a account, title string) (int, dto.ErrorResponse) {
		var failure dto.ErrorResponse
		code := env.doJSON(t, http.MethodPost, a.base+"0/page/create", dto.CreatePageRequest{Title: title, Content: "Body"}, &failure, a.token)
		return code, failure
	}
	mcpWrite := func(t *testing.T, a account, title string) mcpToolOutcome {
		return callMCPTool(t, env, a.token, "page_create", map[string]any{"title": title, "content": "Body"})
	}
	roots := func(t *testing.T, a account) int {
		var children dto.ListNodeChildrenResponse
		if code := env.doJSON(t, http.MethodGet, a.base+"0/children", nil, &children, a.token); code != http.StatusOK {
			t.Fatalf("HTTP read: %d", code)
		}
		return len(children.Nodes)
	}
	// One read of each kind: the bucket holds one write, so a read charged as
	// a write would empty it.
	reads := func(t *testing.T, a account) {
		roots(t, a)
		for _, tool := range []string{"workspaces_list", "nodes_list"} {
			if out := callMCPTool(t, env, a.token, tool, map[string]any{}); out.IsError {
				t.Fatalf("MCP %s refused: %+v", tool, out)
			}
		}
	}
	cases := []struct {
		name  string
		first func(t *testing.T, a account)
	}{
		{"http first", func(t *testing.T, a account) {
			if code, failure := httpWrite(t, a, "HTTP"); code != http.StatusOK {
				t.Fatalf("first HTTP write = %d %+v", code, failure)
			}
		}},
		{"mcp first", func(t *testing.T, a account) {
			if out := mcpWrite(t, a, "MCP"); out.IsError {
				t.Fatalf("first MCP write = %+v", out)
			}
		}},
		{"reads first", func(t *testing.T, a account) {
			reads(t, a)
			if out := mcpWrite(t, a, "MCP"); out.IsError {
				t.Fatalf("MCP write after reads = %+v", out)
			}
		}},
	}
	// Accounts exist before the rate drops: creating one writes.
	accounts := make([]account, len(cases))
	for i := range cases {
		token, ws := setupGoModeWorkspace(t, env, fmt.Sprintf("rate-%d@example.com", i))
		accounts[i] = account{token, "/api/v1/workspaces/" + ws.String() + "/nodes/"}
	}
	// One write per minute leaves each user a single write in the bucket.
	env.publishWriteRate(t, admin, 1)

	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			a := accounts[i]
			before := roots(t, a)
			c.first(t, a)
			// Reads in the same session as the write are not charged as writes.
			reads(t, a)
			code, httpErr := httpWrite(t, a, "refused")
			if code != http.StatusTooManyRequests || httpErr.Error.Code != dto.ErrorCodeRateLimited {
				t.Fatalf("HTTP write over the rate = %d %+v", code, httpErr)
			}
			expectMCPRefusal(t, env, a.token, "page_create", map[string]any{"title": "refused", "content": "Body"}, httpErr)
			if after := roots(t, a); after != before+1 {
				t.Fatalf("root nodes %d -> %d, want exactly the one admitted write", before, after)
			}
		})
	}
}

// expectMCPRefusal calls tool and fails unless it returns a mutation error with
// the code, message and details of the HTTP refusal httpErr.
func expectMCPRefusal(t *testing.T, env *testEnv, token, tool string, args map[string]any, httpErr dto.ErrorResponse) {
	out := callMCPTool(t, env, token, tool, args)
	var mcpErr mcpschema.MutationError
	if err := json.Unmarshal(out.Meta["com.fghbuild.mddb/mutationError"], &mcpErr); !out.IsError || err != nil {
		t.Fatalf("MCP %s = %+v (%v), want a mutation error", tool, out, err)
	}
	// Both sides decode JSON, so numeric details compare as float64.
	if mcpErr.Code != string(httpErr.Error.Code) || mcpErr.Error != httpErr.Error.Message || !reflect.DeepEqual(mcpErr.Details, httpErr.Details) {
		t.Fatalf("MCP refusal %+v, HTTP refusal %+v", mcpErr, httpErr)
	}
}

// TestGoModeMCPWriteToolsRequireEditor guards that viewers neither see nor can
// call the mutating tools.
func TestGoModeMCPWriteToolsRequireEditor(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	_, wsID := setupGoModeWorkspace(t, env, "gomode-viewer@example.com")

	viewer := &workspaceRegistry{svc: env.services, wsID: wsID, access: handlers.WorkspaceAccess{Role: identityv1.WSRoleViewer}}
	tools, err := viewer.Tools(t.Context(), nil)
	if err != nil {
		t.Fatalf("Tools() error: %v", err)
	}
	for _, tool := range tools {
		switch tool.Name {
		case "node_update", "page_create", "table_create", "node_append":
			t.Fatalf("viewer advertised write tool %q", tool.Name)
		}
	}
	args := jsontext.Value(`{"nodeId":"` + ksid.ID(0).String() + `","title":"x","content":"y"}`)
	for _, name := range []string{"node_update", "page_create", "table_create", "node_append"} {
		if _, err := viewer.CallTool(t.Context(), &mcp.ToolsCallParams{Name: name, Arguments: args}); err == nil {
			t.Fatalf("viewer CallTool(%s) succeeded, want an error", name)
		}
	}

	editor := &workspaceRegistry{svc: env.services, wsID: wsID, access: handlers.WorkspaceAccess{Role: identityv1.WSRoleEditor}}
	tools, err = editor.Tools(t.Context(), nil)
	if err != nil {
		t.Fatalf("Tools() error: %v", err)
	}
	found := false
	for _, tool := range tools {
		if tool.Name == "node_update" {
			found = true
		}
	}
	if !found {
		t.Fatal("editor did not see node_update")
	}
}

func callMCP(t *testing.T, e *testEnv, token, method string, params map[string]any) jsontext.Value {
	return callMCPNamed(t, e, token, method, params, "")
}

// callMCPTool calls a tool and decodes its structured result.
func callMCPTool(t *testing.T, e *testEnv, token, name string, args map[string]any) mcpToolOutcome {
	raw := callMCPNamed(t, e, token, "tools/call", map[string]any{"name": name, "arguments": args}, name)
	var out mcpToolOutcome
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode tools/call %s: %v", name, err)
	}
	return out
}

func callMCPNamed(t *testing.T, e *testEnv, token, method string, params map[string]any, name string) jsontext.Value {
	return callMCPNamedAt(t, e, token, goModeMCPEndpoint, method, params, name)
}

func callMCPNamedAt(t testing.TB, e *testEnv, token, endpoint, method string, params map[string]any, name string) jsontext.Value {
	result := mcpResponseAt(t, e, token, endpoint, method, params, name)
	if result.Error != nil {
		t.Fatalf("MCP error: %+v", result.Error)
	}
	return result.Result
}

type mcpTestResponse struct {
	Result jsontext.Value    `json:"result"`
	Error  *mcp.JSONRPCError `json:"error"`
}

func mcpResponseAt(t testing.TB, e *testEnv, token, endpoint, method string, params map[string]any, name string) mcpTestResponse {
	meta, _ := params["_meta"].(map[string]any)
	full := map[string]any{
		"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "mddb-test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	maps.Copy(full, meta)
	params["_meta"] = full
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": params})
	if err != nil {
		t.Fatalf("marshal MCP request: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create MCP request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	resp, err := e.server.Client().Do(req)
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
	var result mcpTestResponse
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatalf("decode MCP response: %v", err)
	}
	return result
}

// websocketVoiceBridge exercises upgrades and messages through the real router.
type websocketVoiceBridge struct {
	testTextVoiceBridge
}

func (b *websocketVoiceBridge) ServeSession(ctx context.Context, w http.ResponseWriter, r *http.Request, start voicegateway.SessionStart) error {
	if r.Header.Get("Authorization") != "" {
		return errors.New("browser upgrade unexpectedly forwarded a login bearer")
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{voiceapi.ProtocolVersionFromContext(ctx).SessionSubprotocol()}})
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()
	kind, msg, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	return conn.Write(ctx, kind, []byte(reqctx.User(ctx).ID.String()+":"+start.ChoiceID+":"+string(msg)))
}

func (b *websocketVoiceBridge) ServeTextChoice(ctx context.Context, w http.ResponseWriter, r *http.Request, choice string) error {
	if r.Header.Get("Authorization") != "" {
		return errors.New("browser upgrade unexpectedly forwarded a login bearer")
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{voiceapi.ProtocolVersionFromContext(ctx).TextSubprotocol()}})
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()
	kind, msg, err := conn.Read(ctx)
	if err != nil {
		return err
	}
	return conn.Write(ctx, kind, []byte(reqctx.User(ctx).ID.String()+":"+choice+":"+string(msg)))
}

func TestGoModeTextVoiceBrowser(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	cfg := &storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
	router := NewRouter(testlog.New(t), env.services, &Config{ServerSettings: storage.NewServerSettings(cfg), Version: "test", VoiceBridge: &websocketVoiceBridge{}})
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	// Each served wire version redeems its own tickets with its own subprotocol.
	// Each version has its own user: the gateway admits one session per user,
	// so a concurrent session of the same user would replace the other.
	for _, v := range voiceapi.ProtocolVersions() {
		t.Run(v.String(), func(t *testing.T) {
			t.Parallel()
			var auth dto.AuthResponse
			if status := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{Email: "browser-voice-" + v.String() + "@example.com", Password: "Pass1234", Name: "Browser voice"}, &auth, ""); status != http.StatusOK {
				t.Fatalf("register: %d", status)
			}
			prefix := "/api/voicegateway/" + v.String() + "/voice"
			ticketPath, browserPath, ticketBody, subprotocol := prefix+"/session/ticket", prefix+"/session/browser", `{"transport":"text","choiceID":"text"}`, v.SessionSubprotocol()
			if v == voiceapi.ProtocolV2 {
				ticketPath, browserPath, ticketBody, subprotocol = prefix+"/text/ticket", prefix+"/text/browser", `{"choiceID":"text"}`, v.TextSubprotocol()
			}
			ticketRequest := func(token string) *http.Response {
				r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+ticketPath, strings.NewReader(ticketBody))
				if err != nil {
					t.Fatal(err)
				}
				r.Header.Set("Origin", ts.URL)
				r.Header.Set("Content-Type", "application/json")
				if token != "" {
					r.Header.Set("Authorization", "Bearer "+token)
				}
				res, err := http.DefaultClient.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				return res
			}
			anonymous := ticketRequest("")
			t.Cleanup(func() {
				if err := anonymous.Body.Close(); err != nil {
					t.Error(err)
				}
			})
			if anonymous.StatusCode != http.StatusUnauthorized {
				t.Fatalf("anonymous ticket status: %d", anonymous.StatusCode)
			}
			authorized := ticketRequest(auth.Token)
			t.Cleanup(func() {
				if err := authorized.Body.Close(); err != nil {
					t.Error(err)
				}
			})
			if authorized.StatusCode != http.StatusOK {
				t.Fatalf("authenticated ticket status: %d", authorized.StatusCode)
			}
			var out voicev3.VoiceSessionTicketResp
			if err := json.UnmarshalRead(authorized.Body, &out); err != nil {
				t.Fatal(err)
			}
			dial := func(ticket string) (*websocket.Conn, *http.Response, error) {
				return websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(ts.URL, "http")+browserPath, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{ts.URL}, "Accept-Encoding": []string{"gzip"}}, Subprotocols: []string{subprotocol, "gomode.ticket." + ticket}})
			}
			conn, res, err := dial(out.Ticket)
			if res != nil && res.Body != nil {
				t.Cleanup(func() {
					if err := res.Body.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			if err != nil {
				t.Fatalf("ticket-authenticated WebSocket upgrade without login header: %v", err)
			}
			t.Cleanup(func() { _ = conn.CloseNow() })
			if conn.Subprotocol() != subprotocol {
				t.Fatalf("selected protocol: %s", conn.Subprotocol())
			}
			if err := conn.Write(t.Context(), websocket.MessageText, []byte("ping")); err != nil {
				t.Fatal(err)
			}
			_, msg, err := conn.Read(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if want := auth.User.ID.String() + ":text:ping"; string(msg) != want {
				t.Fatalf("voice message %q, want %q", msg, want)
			}
			for _, ticket := range []string{out.Ticket, "invalid-ticket"} {
				bad, res, err := dial(ticket)
				if bad != nil {
					_ = bad.CloseNow()
					t.Fatal("invalid/replayed ticket upgraded")
				}
				if res != nil && res.Body != nil {
					if err := res.Body.Close(); err != nil {
						t.Error(err)
					}
				}
				if err == nil || res == nil || res.StatusCode != http.StatusUnauthorized {
					t.Fatalf("invalid/replayed ticket: response=%v err=%v", res, err)
				}
			}
		})
	}
}
