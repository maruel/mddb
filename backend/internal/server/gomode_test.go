// Tests authenticated Go Mode MCP reads, conditional writes, output schemas, sessions and streams, and embedded voice gateway access.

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
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/maruel/mddb/backend/internal/server/handlers"
	storagev1 "github.com/maruel/mddb/backend/internal/storage/data/v1"
	identityv1 "github.com/maruel/mddb/backend/internal/storage/identity/data/v1"
	"github.com/maruel/mddb/backend/internal/testlog"
	"github.com/santhosh-tekuri/jsonschema/v6"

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

type testVoiceBridge struct{}

func (b *testVoiceBridge) VoiceChoices() voicev3.VoiceChoicesResp {
	return voicev3.VoiceChoicesResp{
		Defaults: []voicev3.VoiceChoiceDefault{{Transport: voicev3.VoiceTransportWebRTC, ID: "default"}},
		Choices:  []voicev3.VoiceChoice{{ID: "default", Label: "Default", Transports: []voicev3.VoiceTransport{voicev3.VoiceTransportWebRTC}}},
	}
}

func (b *testVoiceBridge) ServeSession(context.Context, http.ResponseWriter, *http.Request, voicegateway.SessionStart) error {
	return nil
}

func TestGoModeVoiceGateway(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
		Email: "voice@example.com", Password: "Pass1234", Name: "Voice",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	serverCfg := &storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
	router := NewRouter(testlog.New(t), env.services, &Config{ServerSettings: storage.NewServerSettings(serverCfg), Version: "test", VoiceBridge: &testVoiceBridge{}})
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
		{name: "v3/choices", method: http.MethodGet, path: "/api/voicegateway/v3/voice/choices", want: http.StatusOK},
		{name: "v3/info", method: http.MethodGet, path: "/api/voicegateway/v3/voice/info", want: http.StatusOK},
		{name: "v3/ticket", method: http.MethodPost, path: "/api/voicegateway/v3/voice/session/ticket", body: `{}`, want: http.StatusBadRequest},
		{name: "v3/session", method: http.MethodGet, path: "/api/voicegateway/v3/voice/session", want: http.StatusBadRequest},
	}
	for _, tc := range routes {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, authCase := range []struct {
				name, token string
				want        int
			}{
				{name: "anonymous", want: http.StatusUnauthorized},
				{name: "authenticated", token: auth.Token, want: tc.want},
			} {
				t.Run(authCase.name, func(t *testing.T) {
					t.Parallel()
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
						} else if choices.DefaultChoiceID(voicev3.VoiceTransportWebRTC) != "default" || len(choices.Choices) != 1 || choices.Choices[0].ID != "default" {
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
}

// TestGoModeMCPUsesDefaultWorkspaceAfterLRUClear guards that the MCP surface
// resolves the same default workspace the UI shows when the account has not
// recorded a recent workspace yet, instead of rejecting the request.
func TestGoModeMCPUsesDefaultWorkspaceAfterLRUClear(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
		Email: "gomode-no-lru@example.com", Password: "Pass1234", Name: "No LRU",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
		Name: "No LRU Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "No LRU Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	var page dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.ID.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "No LRU page"}, &page, auth.Token); status != http.StatusOK {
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
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
		Email: "gomode@example.com", Password: "Pass1234", Name: "Go Mode",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
		Name: "Go Mode Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "Go Mode Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	createPage := func(parentID, title string) dto.CreatePageResponse {
		var page dto.CreatePageResponse
		path := "/api/mddb/v1/workspaces/" + ws.ID.String() + "/nodes/" + parentID + "/page/create"
		if status := env.doJSON(t, http.MethodPost, path, dto.CreatePageRequest{Title: title}, &page, auth.Token); status != http.StatusOK {
			t.Fatalf("create %q status = %d", title, status)
		}
		return page
	}
	root := createPage("0", "Root")
	child := createPage(root.ID.String(), "Child")
	grandchild := createPage(child.ID.String(), "Grandchild")
	var switched dto.SwitchWorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{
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
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{
		Email: email, Password: "Pass1234", Name: "Go Mode",
	}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register status = %d", status)
	}
	var org dto.OrganizationResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations", dto.CreateOrganizationRequest{
		Name: "Go Mode Org",
	}, &org, auth.Token); status != http.StatusOK {
		t.Fatalf("create organization status = %d", status)
	}
	var ws dto.WorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+org.ID.String()+"/workspaces", dto.CreateWorkspaceRequest{
		Name: "Go Mode Workspace",
	}, &ws, auth.Token); status != http.StatusOK {
		t.Fatalf("create workspace status = %d", status)
	}
	var switched dto.SwitchWorkspaceResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{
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
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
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
		accounts[i] = account{token, "/api/mddb/v1/workspaces/" + ws.String() + "/nodes/"}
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
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{voiceapi.ProtocolV3.SessionSubprotocol()}})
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

func TestGoModeTextVoiceBrowser(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	cfg := &storagev1.ServerConfig{JWTSecret: testJWTSecret, Quotas: storage.DefaultServerQuotas(false), RateLimits: storage.DefaultRateLimits()}
	router := NewRouter(testlog.New(t), env.services, &Config{ServerSettings: storage.NewServerSettings(cfg), Version: "test", VoiceBridge: &websocketVoiceBridge{}})
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	var auth dto.AuthResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/register", dto.RegisterRequest{Email: "browser-voice@example.com", Password: "Pass1234", Name: "Browser voice"}, &auth, ""); status != http.StatusOK {
		t.Fatalf("register: %d", status)
	}
	ticketRequest := func(token string) *http.Response {
		r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/voicegateway/v3/voice/session/ticket", strings.NewReader(`{"transport":"text","choiceID":"text"}`))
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
		return websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(ts.URL, "http")+"/api/voicegateway/v3/voice/session/browser", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": []string{ts.URL}, "Accept-Encoding": []string{"gzip"}}, Subprotocols: []string{voiceapi.ProtocolV3.SessionSubprotocol(), "gomode.ticket." + ticket}})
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
	if conn.Subprotocol() != voiceapi.ProtocolV3.SessionSubprotocol() {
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
}

// The resource contains the node's own page/schema/metadata and ParentID,
// but no asset listing, records, Children or HasChildren.
//
//nolint:paralleltest,tparallel // Subtests share one fixture and run as ordered steps.
func TestWatchedResourceEffects(t *testing.T) {
	t.Parallel()

	env := setupTestEnv(t)
	env.services.Broker = sse.NewBroker()
	token, wsID := setupGoModeWorkspace(t, env, "watched-effects@example.com")
	user, err := env.services.User.GetByEmail("watched-effects@example.com")
	if err != nil {
		t.Fatal(err)
	}
	reg := &workspaceRegistry{svc: env.services, user: user, wsID: wsID, access: workspaceAdmission(t, env.services, user, wsID), focus: newVoiceFocusState(), nodeH: &handlers.NodeHandler{Svc: env.services}}

	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var parent, child dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/page/create", dto.CreatePageRequest{Title: "parent", Content: "body"}, &parent, token); status != http.StatusOK {
		t.Fatalf("create parent: status=%d", status)
	}
	var table dto.CreateTableUnderParentResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/table/create", dto.CreateTableRequest{Title: "table"}, &table, token); status != http.StatusOK {
		t.Fatalf("create table: status=%d", status)
	}
	for _, test := range []struct {
		name   string
		id     ksid.ID
		mutate func(t *testing.T)
	}{
		{"own record", table.ID, func(t *testing.T) {
			if code := env.doJSON(t, http.MethodPost, base+table.ID.String()+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{}}, nil, token); code != 200 {
				t.Fatal(code)
			}
		}},
		{"own asset", parent.ID, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("file", "standalone.txt")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(part, "asset"); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.server.URL+base+parent.ID.String()+"/assets", &body)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", writer.FormDataContentType())
			req.Header.Set("Authorization", "Bearer "+token)
			resp, err := env.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusCreated {
				t.Fatal(resp.StatusCode)
			}
		}},
		{"child create", parent.ID, func(t *testing.T) {
			if code := env.doJSON(t, http.MethodPost, base+parent.ID.String()+"/page/create", dto.CreatePageRequest{Title: "child", Content: "child"}, &child, token); code != 200 {
				t.Fatal(code)
			}
		}},
		{"child move", parent.ID, func(t *testing.T) {
			if code := env.doJSON(t, http.MethodPost, base+child.ID.String()+"/move", dto.MoveNodeRequest{NewParentID: table.ID}, nil, token); code != 200 {
				t.Fatal(code)
			}
		}},
		{"child delete", table.ID, func(t *testing.T) {
			if code := env.doJSON(t, http.MethodPost, base+child.ID.String()+"/delete", dto.DeleteNodeRequest{}, nil, token); code != 200 {
				t.Fatal(code)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			events, stop := subscribeWorkspaceChanges(t, env.services.Broker, wsID, &sse.EventInterest{Nodes: []ksid.ID{test.id}})
			t.Cleanup(stop)
			before, err := reg.ReadResource(t.Context(), &mcp.ResourcesReadParams{URI: reg.nodeURI(test.id)})
			if err != nil {
				t.Fatal(err)
			}
			test.mutate(t)
			after, err := reg.ReadResource(t.Context(), &mcp.ResourcesReadParams{URI: reg.nodeURI(test.id)})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("test mutation actually changed resource: before=%+v after=%+v", before, after)
			}

			select {
			case event := <-events:
				t.Fatalf("unchanged resource invalidated: %+v", event)
			default:
			}
		})
	}
}

func TestConditionalPageWrites(t *testing.T) {
	t.Parallel()

	env := setupTestEnv(t)
	env.services.Broker = sse.NewBroker()
	token, wsID := setupGoModeWorkspace(t, env, "conditional@example.com")
	// The HTTP and MCP writes below exceed one user's write burst.
	env.publishWriteRate(t, token, 0)
	base := "/api/mddb/v1/workspaces/" + wsID.String() + "/nodes/"
	var created dto.CreatePageResponse
	if status := env.doJSON(t, http.MethodPost, base+"0/page/create", dto.CreatePageRequest{Title: "Original", Content: "body"}, &created, token); status != http.StatusOK {
		t.Fatal(status)
	}
	revision := pageRevisionHTTP(t, env, token, wsID, created.ID)
	events, unsubscribe := subscribeWorkspaceChanges(t, env.services.Broker, wsID, &sse.EventInterest{All: true})
	t.Cleanup(unsubscribe)
	var saved dto.UpdatePageResponse
	if status := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page", dto.UpdatePageRequest{Title: "  Canonical  ", Content: "\n\nCanonical body", ExpectedRevision: revision}, &saved, token); status != http.StatusOK {
		t.Fatal(status)
	}
	if saved.Node.Title != "Canonical" || saved.Node.Content != "Canonical body" || saved.Node.Revision == revision || saved.Node.Revision != pageRevisionHTTP(t, env, token, wsID, created.ID) {
		t.Fatalf("saved=%+v", saved)
	}
	select {
	case event := <-events:
		if event.Type != dto.EventNodeUpdated || event.NodeID != created.ID || event.Revision != saved.Node.Revision {
			t.Fatalf("event=%+v", event)
		}
	default:
		t.Fatal("successful write did not publish")
	}
	for _, path := range []string{"/page", "/page/append"} {
		request := map[string]string{"content": "stale body", "expected_revision": revision}
		if path == "/page" {
			request["title"] = "Stale"
		}
		var conflict dto.ErrorResponse
		if status := env.doJSON(t, http.MethodPost, base+created.ID.String()+path, request, &conflict, token); status != http.StatusConflict {
			t.Fatalf("stale%s status=%d", path, status)
		}
		if conflict.Error.Code != dto.ErrorCodeConflict || conflict.Details["current_revision"] != saved.Node.Revision || conflict.Details["recovery"] != "read_current" {
			t.Fatalf("conflict is not recoverable: %+v", conflict)
		}
		if got := pageRevisionHTTP(t, env, token, wsID, created.ID); got != saved.Node.Revision {
			t.Fatal("stale mutation changed content")
		}
		select {
		case event := <-events:
			t.Fatalf("rejected write published=%+v", event)
		default:
		}
	}
	if status := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page", dto.UpdatePageRequest{Title: "Missing", Content: "missing revision"}, nil, token); status != http.StatusBadRequest {
		t.Fatalf("missing revision=%d", status)
	}
	old := saved.Node.Revision
	outcome := callMCPTool(t, env, token, "node_append", map[string]any{"nodeId": created.ID.String(), "content": "MCP append", "expectedRevision": old})
	if outcome.IsError || outcome.StructuredContent.Node.Content != "Canonical body\n\nMCP append" || outcome.StructuredContent.Node.Revision == old {
		t.Fatalf("append=%+v", outcome)
	}
	for _, tool := range []string{"node_update", "node_append"} {
		args := map[string]any{"nodeId": created.ID.String(), "content": "stale", "expectedRevision": old}
		if tool == "node_update" {
			args["title"] = "Stale"
		}
		stale := callMCPTool(t, env, token, tool, args)
		if !stale.IsError {
			t.Fatalf("stale %s succeeded", tool)
		}
		var conflict mcpschema.MutationError
		if err := json.Unmarshal(stale.Meta["com.fghbuild.mddb/mutationError"], &conflict); err != nil {
			t.Fatalf("decode MCP recovery: %v", err)
		}
		if conflict.Code != string(dto.ErrorCodeConflict) || conflict.CurrentRevision != outcome.StructuredContent.Node.Revision || conflict.Recovery != "read_current" {
			t.Fatalf("MCP conflict is not recoverable: %+v", stale)
		}
	}
	// Large mutation results use the same bounded windows and revision-bound
	// continuation as node_read; every byte remains retrievable.
	large := strings.Repeat("🌳 body\n", 10000)
	expected := ""
	currentRevision := outcome.StructuredContent.Node.Revision
	// A client that loses an accepted append response retries the same request,
	// then recovers by reading the page instead of rebasing the append.
	replay := dto.AppendPageRequest{Content: "Lost response append", ExpectedRevision: currentRevision}
	if status := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page/append", replay, nil, token); status != http.StatusOK {
		t.Fatalf("accepted append status=%d", status)
	}
	var recovery dto.ErrorResponse
	if status := env.doJSON(t, http.MethodPost, base+created.ID.String()+"/page/append", replay, &recovery, token); status != http.StatusConflict {
		t.Fatalf("replayed append status=%d", status)
	}
	var recovered dto.NodeResponse
	if status := env.doJSON(t, http.MethodGet, base+created.ID.String(), nil, &recovered, token); status != http.StatusOK {
		t.Fatalf("recovery read status=%d", status)
	}
	if recovered.Content != "Canonical body\n\nMCP append\n\nLost response append" || recovery.Details["current_revision"] != recovered.Revision || recovery.Details["recovery"] != "read_current" {
		t.Fatalf("ambiguous append recovery: %+v %+v", recovery, recovered)
	}
	// Released MCP clients receive the same machine-facing recovery metadata,
	// outside the success-only structuredContent schema.
	var released struct {
		Result mcpToolOutcome `json:"result"`
	}
	if status := env.doJSON(t, http.MethodPost, goModeMCPEndpoint, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "node_append", "arguments": map[string]any{
			"nodeId": created.ID.String(), "content": replay.Content, "expectedRevision": replay.ExpectedRevision,
		}},
	}, &released, token); status != http.StatusOK {
		t.Fatalf("released replay status=%d", status)
	}
	var releasedConflict mcpschema.MutationError
	if err := json.Unmarshal(released.Result.Meta["com.fghbuild.mddb/mutationError"], &releasedConflict); err != nil {
		t.Fatalf("decode released recovery: %v", err)
	}
	if !released.Result.IsError || releasedConflict.Code != string(dto.ErrorCodeConflict) || releasedConflict.CurrentRevision != recovered.Revision || releasedConflict.Recovery != "read_current" {
		t.Fatalf("released recovery=%+v", releasedConflict)
	}
	currentRevision = recovered.Revision
	for _, tool := range []string{"node_update", "node_append"} {
		args := map[string]any{"nodeId": created.ID.String(), "content": large, "expectedRevision": currentRevision}
		if tool == "node_update" {
			args["title"] = "Large"
			expected = large
		} else {
			expected = strings.TrimRight(expected, "\n") + "\n\n" + large
		}
		written := callMCPTool(t, env, token, tool, args)
		first := written.StructuredContent.Node
		if written.IsError || !first.ContentTruncated || first.NextContentCursor == "" || first.ContentBytes != int64(len(expected)) || len(first.Content) > mcpContentPageSize || !utf8.ValidString(first.Content) {
			t.Fatalf("unbounded %s result: %+v", tool, first)
		}
		var all strings.Builder
		all.WriteString(first.Content)
		seen := map[string]struct{}{}
		cursor := first.NextContentCursor
		for cursor != "" {
			if _, ok := seen[cursor]; ok {
				t.Fatal("continuation made no progress")
			}
			seen[cursor] = struct{}{}
			chunk := callMCPTool(t, env, token, "node_read", map[string]any{"nodeId": created.ID.String(), "contentCursor": cursor})
			next := chunk.StructuredContent.Node
			if chunk.IsError || next.Revision != first.Revision || next.ContentBytes != first.ContentBytes || len(next.Content) > mcpContentPageSize || !utf8.ValidString(next.Content) {
				t.Fatalf("invalid continuation %+v", next)
			}
			all.WriteString(next.Content)
			cursor = next.NextContentCursor
		}
		if all.String() != expected {
			t.Fatalf("%s continuation lost content: %d/%d", tool, all.Len(), len(expected))
		}
		currentRevision = first.Revision
	}
}

// TestGoModeMCPOutputSchemas calls each advertised tool once and validates its
// structured result against its outputSchema, asserting formats, so a time
// field must hold RFC 3339 text where the schema says date-time.
func TestGoModeMCPOutputSchemas(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, ws := setupGoModeWorkspace(t, env, "gomode-schemas@example.com")

	var listed struct {
		Tools []struct {
			Name         string         `json:"name"`
			OutputSchema jsontext.Value `json:"outputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(callMCP(t, env, token, "tools/list", map[string]any{}), &listed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	schemas := make(map[string]*jsonschema.Schema, len(listed.Tools))
	for _, tool := range listed.Tools {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(tool.OutputSchema))
		if err != nil {
			t.Fatalf("%s outputSchema: %v", tool.Name, err)
		}
		c := jsonschema.NewCompiler()
		c.AssertFormat()
		url := "mcp:///" + tool.Name + ".json"
		if err := c.AddResource(url, doc); err != nil {
			t.Fatalf("%s outputSchema: %v", tool.Name, err)
		}
		if schemas[tool.Name], err = c.Compile(url); err != nil {
			t.Fatalf("%s outputSchema: %v", tool.Name, err)
		}
	}

	const session = "schema-conversation"
	call := func(name string, args map[string]any, meta map[string]any) jsontext.Value {
		if meta == nil {
			meta = map[string]any{}
		}
		meta["openai/session"] = session
		raw := callMCPNamed(t, env, token, "tools/call", map[string]any{"name": name, "arguments": args, "_meta": meta}, name)
		var result struct {
			IsError           bool           `json:"isError"`
			StructuredContent jsontext.Value `json:"structuredContent"`
		}
		if err := json.Unmarshal(raw, &result); err != nil || result.IsError {
			t.Fatalf("%s: %s, %v", name, raw, err)
		}
		schema := schemas[name]
		if schema == nil {
			t.Fatalf("%s is not advertised", name)
		}
		instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(result.StructuredContent))
		if err != nil {
			t.Fatalf("%s structuredContent: %v", name, err)
		}
		if err := schema.Validate(instance); err != nil {
			t.Fatalf("%s structuredContent %s does not match its outputSchema: %v", name, result.StructuredContent, err)
		}
		delete(schemas, name)
		return result.StructuredContent
	}
	node := func(raw jsontext.Value) mcpschema.NodeDetail {
		var out mcpschema.ReadNodeOutput
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Node
	}

	call("workspaces_list", map[string]any{}, nil)
	call("workspace_select", map[string]any{"workspaceId": ws.String()}, nil)
	page := node(call("page_create", map[string]any{"title": "Schema", "content": "# First\n\nBody."}, nil))
	call("nodes_list", map[string]any{}, nil)
	read := node(call("node_read", map[string]any{"nodeId": page.ID}, nil))
	appended := node(call("node_append", map[string]any{"nodeId": page.ID, "content": "More.", "expectedRevision": read.Revision}, nil))
	call("node_update", map[string]any{"nodeId": page.ID, "title": "Schema", "content": "# First\n\nReplaced.", "expectedRevision": appended.Revision}, nil)
	display := gomode.Display{Width: 576, Height: 288, Shape: gomode.DisplayShapeRectangle, ColorSpace: gomode.DisplayColorSpaceLuminance, BitsPerPixel: 4}
	call("node_show_on_glasses", map[string]any{"nodeId": page.ID}, map[string]any{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{gomode.DisplayExtension: display}}})
	table := node(call("table_create", map[string]any{"title": "Dates", "properties": []map[string]any{{"name": "When", "type": "date"}, {"name": "Score", "type": "number"}}}, nil))
	var record dto.CreateRecordResponse
	if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/workspaces/"+ws.String()+"/nodes/"+table.ID+"/table/records/create", dto.CreateRecordRequest{Data: map[string]any{"When": "2026-01-02", "Score": 3}}, &record, token); status != http.StatusOK {
		t.Fatalf("create record: %d", status)
	}
	call("record_read", map[string]any{"nodeId": table.ID, "recordId": record.ID.String()}, nil)
	call("records_query", map[string]any{"nodeId": table.ID}, nil)

	for name := range schemas {
		t.Errorf("tool %s has no output schema check", name)
	}
}

// toolIO returns a tool handler's argument and result types.
func toolIO[In, Out any](func(context.Context, *mcp.ToolRequest[In]) mcp.ToolResult[Out]) []reflect.Type {
	return []reflect.Type{reflect.TypeFor[In](), reflect.TypeFor[Out]()}
}

// TestGoModeMCPToolTypes walks every tool's argument and result types and
// refuses the API's dto/v1 types, which tools convert at their boundary.
func TestGoModeMCPToolTypes(t *testing.T) {
	t.Parallel()
	m := &workspaceRegistry{}
	tools := map[string][]reflect.Type{
		"workspaces_list":      toolIO(m.listWorkspaces),
		"workspace_select":     toolIO(m.selectWorkspace),
		"nodes_list":           toolIO(m.listNodes),
		"node_read":            toolIO(m.readNode),
		"node_show_on_glasses": toolIO(m.showNodeOnGlasses),
		"record_read":          toolIO(m.readRecord),
		"records_query":        toolIO(m.queryRecords),
		"node_update":          toolIO(m.updateNode),
		"page_create":          toolIO(m.createPage),
		"table_create":         toolIO(m.createTable),
		"node_append":          toolIO(m.appendNode),
	}
	specs := m.allSpecs()
	registered := make([]string, 0, len(specs))
	for _, spec := range specs {
		registered = append(registered, spec.Name)
	}
	listed := make([]string, 0, len(tools))
	for name := range tools {
		listed = append(listed, name)
	}
	slices.Sort(registered)
	slices.Sort(listed)
	if !slices.Equal(registered, listed) {
		t.Fatalf("registered tools %v, checked tools %v", registered, listed)
	}
	// MutationError travels in a failed tool result's _meta.
	tools["mutation error"] = []reflect.Type{reflect.TypeFor[mcpschema.MutationError]()}
	dtoPkg := reflect.TypeFor[dto.Property]().PkgPath()
	for name, types := range tools {
		seen := map[reflect.Type]struct{}{}
		var walk func(path string, typ reflect.Type)
		walk = func(path string, typ reflect.Type) {
			if _, ok := seen[typ]; ok {
				return
			}
			seen[typ] = struct{}{}
			if typ.PkgPath() == dtoPkg {
				t.Errorf("%s: %s is %s from the API DTOs", name, path, typ)
			}
			switch typ.Kind() {
			case reflect.Pointer, reflect.Slice, reflect.Array:
				walk(path+"[]", typ.Elem())
			case reflect.Map:
				walk(path+"{key}", typ.Key())
				walk(path+"{}", typ.Elem())
			case reflect.Struct:
				for f := range typ.Fields() {
					walk(path+"."+f.Name, f.Type)
				}
			default:
				// Scalars, interfaces, and funcs hold no named types to check.
			}
		}
		for _, typ := range types {
			walk(typ.Name(), typ)
		}
	}
}

func TestGoModeMCPSessions(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"2025-06-18", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			env := setupTestEnv(t)
			env.services.Broker = sse.NewBroker()
			token, ws := setupGoModeWorkspace(t, env, "owner@example.com")
			endpoint := env.server.URL + goModeMCPEndpoint + "?workspaceId=" + ws.String()
			post := func(session, method string, params any) (int, http.Header, mcp.JSONRPCResponse) {
				body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Mcp-Protocol-Version", version)
				if session != "" {
					req.Header.Set("Mcp-Session-Id", session)
				}
				resp, err := env.server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(resp.Body)
				closeErr := resp.Body.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("read=%v close=%v", err, closeErr)
				}
				var out mcp.JSONRPCResponse
				if resp.StatusCode == http.StatusOK {
					if err := json.Unmarshal(data, &out); err != nil {
						t.Fatalf("decode %s: %v: %s", method, err, data)
					}
				}
				return resp.StatusCode, resp.Header, out
			}
			status, headers, out := post("", "initialize", map[string]any{"protocolVersion": version, "clientInfo": map[string]string{"name": "session-test", "version": "1"}, "capabilities": map[string]any{}})
			if status != http.StatusOK || out.Error != nil || headers.Get("Mcp-Session-Id") == "" {
				t.Fatalf("initialize status=%d session=%q error=%v", status, headers.Get("Mcp-Session-Id"), out.Error)
			}
			session := headers.Get("Mcp-Session-Id")
			firstWorkspace, err := env.wsService.Get(ws)
			if err != nil {
				t.Fatal(err)
			}
			var otherWorkspace dto.WorkspaceResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/organizations/"+firstWorkspace.OrganizationID.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Other workspace"}, &otherWorkspace, token); status != http.StatusOK {
				t.Fatalf("create second workspace status=%d", status)
			}
			var switched dto.SwitchWorkspaceResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{WsID: otherWorkspace.ID}, &switched, token); status != http.StatusOK {
				t.Fatalf("switch global workspace status=%d", status)
			}
			scopedEndpoint := endpoint
			endpoint = env.server.URL + goModeMCPEndpoint
			genericStatus, genericHeaders, genericOut := post("", "initialize", map[string]any{"protocolVersion": version, "clientInfo": map[string]string{"name": "generic", "version": "1"}, "capabilities": map[string]any{}})
			if genericStatus != http.StatusOK || genericOut.Error != nil {
				t.Fatalf("generic initialize status=%d error=%v", genericStatus, genericOut.Error)
			}
			_, _, guidance := post(genericHeaders.Get("Mcp-Session-Id"), "resources/subscribe", map[string]any{"uri": voiceItemsURI, "_meta": map[string]string{"openai/session": "conversation-a"}})
			if guidance.Error == nil || !strings.Contains(guidance.Error.Message, "?workspaceId=") {
				t.Fatalf("unscoped conversation subscription did not explain scope: %+v", guidance)
			}
			endpoint = scopedEndpoint
			if status, _, out := post(session, "resources/subscribe", map[string]string{"uri": voiceItemsURI}); status != http.StatusOK || out.Error != nil {
				t.Fatalf("subscribe status=%d error=%v", status, out.Error)
			}
			var login dto.AuthResponse
			if status := env.doJSON(t, http.MethodPost, "/api/mddb/v1/auth/login", dto.LoginRequest{Email: "owner@example.com", Password: "Pass1234"}, &login, ""); status != http.StatusOK {
				t.Fatalf("second login status=%d", status)
			}
			ownerToken := token
			token = login.Token
			if status, _, _ := post(session, "resources/read", map[string]string{"uri": voiceItemsURI}); status != http.StatusNotFound {
				t.Fatalf("another login reused session: status=%d", status)
			}
			token = ownerToken
			scoped := endpoint
			endpoint = env.server.URL + goModeMCPEndpoint
			if status, _, _ := post(session, "resources/read", map[string]string{"uri": voiceItemsURI}); status != http.StatusNotFound {
				t.Fatalf("another workspace scope reused session: status=%d", status)
			}
			endpoint = scoped
			open := func(session string) (<-chan string, <-chan error) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				t.Cleanup(cancel)
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Mcp-Session-Id", session)
				req.Header.Set("Mcp-Protocol-Version", version)
				req.Header.Set("Accept", "text/event-stream")
				resp, err := env.server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != http.StatusOK {
					_ = resp.Body.Close()
					t.Fatalf("stream status=%d", resp.StatusCode)
				}
				var wg sync.WaitGroup
				done := make(chan error, 1)
				updates := make(chan string, 16)
				wg.Go(func() {
					reader := bufio.NewScanner(resp.Body)
					for reader.Scan() {
						data, ok := strings.CutPrefix(reader.Text(), "data: ")
						if !ok {
							continue
						}
						var event struct {
							Method string `json:"method"`
							Params struct {
								URI string `json:"uri"`
							} `json:"params"`
						}
						if err := json.Unmarshal([]byte(data), &event); err != nil {
							done <- err
							return
						}
						if event.Method == string(mcp.NotificationMethodResourcesUpdated) {
							select {
							case updates <- event.Params.URI:
							case <-ctx.Done():
								done <- ctx.Err()
								return
							}
						}
					}
					done <- reader.Err()
				})
				t.Cleanup(func() { _ = resp.Body.Close(); wg.Wait() })
				return updates, done
			}
			updates, stopped := open(session)
			waitUpdate := func() {
				select {
				case uri := <-updates:
					if uri != voiceItemsURI {
						t.Fatalf("update uri=%q", uri)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("resource update was not delivered")
				}
			}
			waitUpdate()
			if status, _, result := post(session, "tools/call", map[string]any{"name": "page_create", "arguments": map[string]string{"title": "Released update", "content": "changed"}}); status != http.StatusOK || result.Error != nil {
				t.Fatalf("scoped page create status=%d error=%v", status, result.Error)
			}
			waitUpdate()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, endpoint, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Mcp-Session-Id", session)
			req.Header.Set("Mcp-Protocol-Version", version)
			resp, err := env.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("delete status=%d", resp.StatusCode)
			}
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatalf("stream ended with error: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("DELETE did not stop the existing stream")
			}
			if status, _, _ := post(session, "resources/read", map[string]string{"uri": voiceItemsURI}); status != http.StatusNotFound {
				t.Fatalf("deleted session status=%d", status)
			}
			status, headers, out = post("", "initialize", map[string]any{"protocolVersion": version, "clientInfo": map[string]string{"name": "session-test", "version": "1"}, "capabilities": map[string]any{}})
			if status != http.StatusOK || out.Error != nil {
				t.Fatalf("initialize status=%d error=%v", status, out.Error)
			}
			session = headers.Get("Mcp-Session-Id")
			_, stopped = open(session)
			u, err := env.userService.GetByEmail("owner@example.com")
			if err != nil {
				t.Fatal(err)
			}
			workspace, err := env.wsService.Get(ws)
			if err != nil {
				t.Fatal(err)
			}
			membership, err := env.orgMemService.Get(u.ID, workspace.OrganizationID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := env.orgMemService.SetRole(membership.ID, identityv1.OrgRoleMember); err != nil {
				t.Fatal(err)
			}
			wm, err := env.wsMemService.Get(u.ID, ws)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := env.wsMemService.Modify(wm.ID, func(m *identityv1.WorkspaceMembership) error { m.Role = identityv1.WSRoleViewer; return nil }); err != nil {
				t.Fatal(err)
			}
			env.services.Broker.Publish(ws, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated})
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatalf("empty-filter stream ended with error: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("role change did not stop empty-filter stream")
			}
			status, headers, out = post("", "initialize", map[string]any{"protocolVersion": version, "clientInfo": map[string]string{"name": "session-test", "version": "1"}, "capabilities": map[string]any{}})
			if status != http.StatusOK || out.Error != nil {
				t.Fatalf("initialize status=%d error=%v", status, out.Error)
			}
			session = headers.Get("Mcp-Session-Id")
			_, stopped = open(session)
			if _, err := env.services.Session.RevokeAllForUser(u.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-stopped:
				if err != nil {
					t.Fatalf("revoked stream ended with error: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("revocation did not stop the stream")
			}
			if status, _, _ := post(session, "resources/read", map[string]string{"uri": voiceItemsURI}); status != http.StatusUnauthorized {
				t.Fatalf("revoked login accepted: status=%d", status)
			}
		})
	}
}

func TestGoModeMCPStreamLifetime(t *testing.T) {
	t.Parallel()

	for _, method := range []string{"missing-header", "mismatched-header", "revoke", "role", "membership"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			env := setupTestEnv(t)
			env.services.Broker = sse.NewBroker()
			token, wsID := setupGoModeWorkspace(t, env, "native-lifetime@example.com")
			body, err := json.Marshal(map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "subscriptions/listen",
				"params": map[string]any{
					"notifications": map[string]any{"resourceSubscriptions": []string{voiceItemsURI}},
					"_meta": map[string]any{
						"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
						"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "lifetime-test", "version": "1"},
						"io.modelcontextprotocol/clientCapabilities": map[string]any{},
						"openai/session": "native-lifetime",
					},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			t.Cleanup(cancel)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.server.URL+goModeMCPEndpoint+"?workspaceId="+wsID.String(), bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
			if method == "mismatched-header" {
				req.Header.Set("Mcp-Method", "resources/list")
			} else if method != "missing-header" {
				req.Header.Set("Mcp-Method", "subscriptions/listen")
			}
			resp, err := env.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = resp.Body.Close() })
			if method == "missing-header" || method == "mismatched-header" {
				var failure mcp.JSONRPCResponse
				if err := json.UnmarshalRead(resp.Body, &failure); err != nil {
					t.Fatal(err)
				}
				if failure.Error == nil || resp.Header.Get("Content-Type") == "text/event-stream" ||
					(method == "mismatched-header" && resp.StatusCode != http.StatusBadRequest) {
					t.Fatalf("invalid header opened a stream: status=%d type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
				}
				return
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("stream status=%d", resp.StatusCode)
			}
			readSSEUntil(t, bufio.NewReader(resp.Body), "subscriptions/acknowledged")
			u, err := env.userService.GetByEmail("native-lifetime@example.com")
			if err != nil {
				t.Fatal(err)
			}
			switch method {
			case "revoke":
				if _, err := env.services.Session.RevokeAllForUser(u.ID); err != nil {
					t.Fatal(err)
				}
			case "role", "membership":
				ws, err := env.wsService.Get(wsID)
				if err != nil {
					t.Fatal(err)
				}
				membership, err := env.orgMemService.Get(u.ID, ws.OrganizationID)
				if err != nil {
					t.Fatal(err)
				}
				if method == "membership" {
					if err := env.orgMemService.Delete(membership.ID); err != nil {
						t.Fatal(err)
					}
				} else {
					if _, err := env.orgMemService.SetRole(membership.ID, identityv1.OrgRoleMember); err != nil {
						t.Fatal(err)
					}
					wm, err := env.wsMemService.Get(u.ID, wsID)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := env.wsMemService.Modify(wm.ID, func(m *identityv1.WorkspaceMembership) error { m.Role = identityv1.WSRoleViewer; return nil }); err != nil {
						t.Fatal(err)
					}
				}
				env.services.Broker.Publish(wsID, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated})
			}
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Fatalf("revoked stream did not end cleanly before its deadline: %v", err)
			}
		})
	}
}

func TestGoModeMCPOrigin(t *testing.T) {
	t.Parallel()

	env := setupTestEnv(t)
	token, _ := setupGoModeWorkspace(t, env, "origin@example.com")
	for _, origin := range []string{"", "http://localhost:8080", "https://foreign.example", "null"} {
		t.Run(origin, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, env.server.URL+goModeMCPEndpoint, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			resp, err := env.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = resp.Body.Close() })
			forbidden := origin != "" && origin != "http://localhost:8080"
			if (resp.StatusCode == http.StatusForbidden) != forbidden {
				t.Fatalf("origin=%q status=%d", origin, resp.StatusCode)
			}
		})
	}
}

func TestValidGoModeOrigin(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		origin []string
		want   bool
	}{
		{nil, true}, {[]string{"https://example.com"}, true}, {[]string{"https://EXAMPLE.com"}, true},
		{[]string{"http://example.com"}, false}, {[]string{"https://example.com:443"}, false},
		{[]string{"https://example.com/"}, false}, {[]string{"https://example.com?x=y"}, false},
		{[]string{"https://user@example.com"}, false}, {[]string{"null"}, false},
		{[]string{"https://example.com", "https://example.com"}, false},
	} {
		req := &http.Request{Header: http.Header{"Origin": tc.origin}}
		if got := validGoModeOrigin(req, "https://example.com/reverse/proxy"); got != tc.want {
			t.Errorf("origin=%q got=%v want=%v", tc.origin, got, tc.want)
		}
	}
}

// firstFlushGate exposes the real released GET boundary before registry setup.
type firstFlushGate struct {
	http.ResponseWriter

	entered chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (w *firstFlushGate) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
	w.once.Do(func() { close(w.entered); <-w.release })
}

func (w *firstFlushGate) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestGoModeMCPStreamSetupAuthority(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"2025-06-18", "2025-11-25"} {
		for _, outcome := range []string{"role", "cancel"} {
			t.Run(version+"/"+outcome, func(t *testing.T) {
				t.Parallel()
				env := setupTestEnv(t)
				env.services.Broker = sse.NewBroker()
				token, wsID := setupGoModeWorkspace(t, env, "startup-authority@example.com")
				entered, release, served := make(chan struct{}), make(chan struct{}), make(chan struct{})
				var releaseOnce sync.Once
				resume := func() { releaseOnce.Do(func() { close(release) }) }
				t.Cleanup(resume)
				proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet && r.URL.Path == goModeMCPEndpoint {
						defer close(served)
						env.server.Config.Handler.ServeHTTP(&firstFlushGate{ResponseWriter: w, entered: entered, release: release}, r)
					} else {
						env.server.Config.Handler.ServeHTTP(w, r)
					}
				}))
				t.Cleanup(proxy.Close)
				endpoint := proxy.URL + goModeMCPEndpoint + "?workspaceId=" + wsID.String()
				body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": version, "clientInfo": map[string]string{"name": "startup-test", "version": "1"}, "capabilities": map[string]any{}}})
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Mcp-Protocol-Version", version)
				initialized, err := proxy.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				session := initialized.Header.Get("Mcp-Session-Id")
				if err := initialized.Body.Close(); err != nil {
					t.Fatal(err)
				}
				if initialized.StatusCode != http.StatusOK || session == "" {
					t.Fatalf("initialize status=%d session=%q", initialized.StatusCode, session)
				}
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Mcp-Session-Id", session)
				req.Header.Set("Mcp-Protocol-Version", version)
				req.Header.Set("Accept", "text/event-stream")
				response, err := proxy.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				done := make(chan error, 1)
				wg.Go(func() { _, e := io.Copy(io.Discard, response.Body); done <- e })
				t.Cleanup(func() { cancel(); resume(); _ = response.Body.Close(); wg.Wait() })
				select {
				case <-entered:
				case <-time.After(2 * time.Second):
					t.Fatal("released GET did not reach first flush")
				}
				if outcome == "cancel" {
					cancel()
				} else {
					u, e := env.userService.GetByEmail("startup-authority@example.com")
					if e != nil {
						t.Fatal(e)
					}
					workspace, e := env.wsService.Get(wsID)
					if e != nil {
						t.Fatal(e)
					}
					membership, e := env.orgMemService.Get(u.ID, workspace.OrganizationID)
					if e != nil {
						t.Fatal(e)
					}
					if _, e = env.orgMemService.SetRole(membership.ID, identityv1.OrgRoleMember); e != nil {
						t.Fatal(e)
					}
					wm, e := env.wsMemService.Get(u.ID, wsID)
					if e != nil {
						t.Fatal(e)
					}
					if _, e = env.wsMemService.Modify(wm.ID, func(m *identityv1.WorkspaceMembership) error { m.Role = identityv1.WSRoleViewer; return nil }); e != nil {
						t.Fatal(e)
					}
					// This invalidation is deliberately published before registry registration.
					env.services.Broker.Publish(wsID, &dto.WorkspaceEvent{Type: dto.EventNodeUpdated})
				}
				resume()
				select {
				case e := <-done:
					if outcome == "role" && e != nil {
						t.Fatalf("stream ended with error: %v", e)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("startup authority change did not stop the stream before cleanup")
				}
				select {
				case <-served:
				case <-time.After(2 * time.Second):
					t.Fatal("canceled startup handler did not release ownership")
				}
			})
		}
	}
}
