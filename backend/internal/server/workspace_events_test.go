// Tests that membership, role and login changes end only the workspace SSE and MCP streams whose access they remove.

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gomodedev/gomode/mcp"
	"github.com/maruel/ksid"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

func TestWorkspaceEvents(t *testing.T) {
	t.Run("workspace membership", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		owner, b1ws1, b1ws2, b2ws1 := f.open(t, f.owner, f.ws1), f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2), f.open(t, f.b2, f.ws1)
		m, err := f.env.wsMemService.Get(f.member, f.ws1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.env.wsMemService.Delete(m.ID); err != nil {
			t.Fatal(err)
		}
		page := f.write(t, f.owner, f.ws1)
		b1ws1.revoked(t)
		b2ws1.revoked(t)
		owner.receives(t, page)
		b1ws2.receives(t, f.write(t, f.owner, f.ws2))
		f.refused(t, f.b1, f.ws1, http.StatusForbidden)
	})

	t.Run("organization membership", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		owner, b1ws1, b1ws2 := f.open(t, f.owner, f.ws1), f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2)
		if code := f.env.doJSON(t, http.MethodPost, "/api/v1/organizations/"+f.org.String()+"/users/remove", dto.RemoveOrgMemberRequest{UserID: f.member}, nil, f.owner.token); code != http.StatusOK {
			t.Fatalf("remove member: %d", code)
		}
		page := f.write(t, f.owner, f.ws1)
		f.write(t, f.owner, f.ws2)
		b1ws1.revoked(t)
		b1ws2.revoked(t)
		owner.receives(t, page)
		f.refused(t, f.b1, f.ws2, http.StatusForbidden)
	})

	t.Run("role", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		b1ws1, b1ws2 := f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2)
		if code := f.env.doJSON(t, http.MethodPost, "/api/v1/workspaces/"+f.ws1.String()+"/users/role", dto.UpdateWSMemberRoleRequest{UserID: f.member, Role: dto.WSRoleViewer}, nil, f.owner.token); code != http.StatusOK {
			t.Fatalf("downgrade: %d", code)
		}
		f.write(t, f.owner, f.ws1)
		b1ws1.revoked(t)
		// The downgrade removes editing only: a reconnect reads as a viewer.
		f.open(t, f.b1, f.ws1).receives(t, f.write(t, f.owner, f.ws1))
		b1ws2.receives(t, f.write(t, f.owner, f.ws2))
		f.refused(t, f.b1, f.ws1, http.StatusForbidden)
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		b1ws1, b1ws2, b2ws1 := f.open(t, f.b1, f.ws1), f.open(t, f.b1, f.ws2), f.open(t, f.b2, f.ws1)
		if code := f.env.doJSON(t, http.MethodPost, "/api/v1/auth/sessions/revoke", dto.RevokeSessionRequest{SessionID: f.b1.session}, nil, f.b2.token); code != http.StatusOK {
			t.Fatalf("revoke: %d", code)
		}
		// A revoked login ends its streams at once, without a later delivery.
		b1ws1.revoked(t)
		b1ws2.revoked(t)
		b2ws1.receives(t, f.write(t, f.owner, f.ws1))
		if code := f.status(t, f.b1, f.ws1); code != http.StatusUnauthorized {
			t.Fatalf("revoked login reconnected: %d", code)
		}
	})

	t.Run("bound scope", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		b1ws1 := f.open(t, f.b1, f.ws1)
		if code := f.env.doJSON(t, http.MethodPost, "/api/v1/auth/switch-workspace", dto.SwitchWorkspaceRequest{WsID: f.ws2}, nil, f.b1.token); code != http.StatusOK {
			t.Fatalf("switch workspace: %d", code)
		}
		// The active workspace does not retarget a stream bound to its path.
		f.write(t, f.owner, f.ws2)
		b1ws1.receives(t, f.write(t, f.owner, f.ws1))
		// Another login of the same account cannot claim this login's stream.
		if code := f.status(t, login{token: f.b2.token, session: f.b1.session}, f.ws1); code != http.StatusUnauthorized {
			t.Fatalf("another login opened the bound session's stream: %d", code)
		}
	})
}

// eventsFixture is an organization owner with two workspaces and a member who
// edits the first and views the second, signed in twice.
type eventsFixture struct {
	env      *testEnv
	owner    login
	b1, b2   login
	member   ksid.ID
	org      ksid.ID
	ws1, ws2 ksid.ID
}

func newEventsFixture(t *testing.T) *eventsFixture {
	env := setupTestEnv(t)
	token, ws1 := setupGoModeWorkspace(t, env, "events-owner@example.com")
	env.publishWriteRate(t, token, 0)
	f := &eventsFixture{env: env, owner: signedIn(t, env, token), ws1: ws1}
	ws, err := env.wsService.Get(ws1)
	if err != nil {
		t.Fatal(err)
	}
	f.org = ws.OrganizationID
	var second dto.WorkspaceResponse
	if code := env.doJSON(t, http.MethodPost, "/api/v1/organizations/"+f.org.String()+"/workspaces", dto.CreateWorkspaceRequest{Name: "Second"}, &second, token); code != http.StatusOK {
		t.Fatalf("create workspace: %d", code)
	}
	f.ws2 = second.ID
	var member dto.AuthResponse
	if code := env.doJSON(t, http.MethodPost, "/api/v1/auth/register", dto.RegisterRequest{Email: "events-member@example.com", Password: "Pass1234", Name: "Member"}, &member, ""); code != http.StatusOK {
		t.Fatalf("register member: %d", code)
	}
	f.b1 = signedIn(t, env, member.Token)
	f.member = member.User.ID
	for _, grant := range []struct {
		path string
		body any
	}{
		{"/api/v1/organizations/" + f.org.String() + "/users/role", dto.UpdateOrgMemberRoleRequest{UserID: f.member, Role: dto.OrgRoleMember}},
		{"/api/v1/workspaces/" + f.ws1.String() + "/users/role", dto.UpdateWSMemberRoleRequest{UserID: f.member, Role: dto.WSRoleEditor}},
		{"/api/v1/workspaces/" + f.ws2.String() + "/users/role", dto.UpdateWSMemberRoleRequest{UserID: f.member, Role: dto.WSRoleViewer}},
	} {
		if code := env.doJSON(t, http.MethodPost, grant.path, grant.body, nil, token); code != http.StatusOK {
			t.Fatalf("grant %s: %d", grant.path, code)
		}
	}
	var again dto.AuthResponse
	if code := env.doJSON(t, http.MethodPost, "/api/v1/auth/login", dto.LoginRequest{Email: "events-member@example.com", Password: "Pass1234"}, &again, ""); code != http.StatusOK {
		t.Fatalf("second login: %d", code)
	}
	f.b2 = signedIn(t, env, again.Token)
	return f
}

// write creates a page in ws as l and returns its ID, which its event carries.
func (f *eventsFixture) write(t *testing.T, l login, ws ksid.ID) ksid.ID {
	var page dto.CreatePageResponse
	if code := f.env.doJSON(t, http.MethodPost, "/api/v1/workspaces/"+ws.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Page", Content: "Body"}, &page, l.token); code != http.StatusOK {
		t.Fatalf("write: %d", code)
	}
	return page.ID
}

// refused asserts that l can no longer write in ws.
func (f *eventsFixture) refused(t *testing.T, l login, ws ksid.ID, want int) {
	if code := f.env.doJSON(t, http.MethodPost, "/api/v1/workspaces/"+ws.String()+"/nodes/0/page/create", dto.CreatePageRequest{Title: "Page"}, nil, l.token); code != want {
		t.Fatalf("write after the change: %d, want %d", code, want)
	}
}

func (f *eventsFixture) request(t *testing.T, ctx context.Context, l login, ws ksid.ID) *http.Response {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.env.server.URL+"/api/v1/workspaces/"+ws.String()+"/events?session_id="+l.session.String(), http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+l.token)
	resp, err := f.env.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// status returns the status of a stream request that must not open.
func (f *eventsFixture) status(t *testing.T, l login, ws ksid.ID) int {
	resp := f.request(t, t.Context(), l, ws)
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

// open starts l's stream of ws and waits for its admission.
func (f *eventsFixture) open(t *testing.T, l login, ws ksid.ID) *eventStream {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	resp := f.request(t, ctx, l, ws)
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("open stream: %d", resp.StatusCode)
	}
	s := &eventStream{frames: make(chan sseFrame, 16)}
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(s.frames)
		scanner := bufio.NewScanner(resp.Body)
		var frame sseFrame
		for scanner.Scan() {
			line := scanner.Text()
			if event, ok := strings.CutPrefix(line, "event: "); ok {
				frame.event = event
			} else if data, ok := strings.CutPrefix(line, "data: "); ok {
				frame.data = data
			} else if line == "" && frame.event != "" {
				s.frames <- frame
				frame = sseFrame{}
			}
		}
	})
	t.Cleanup(func() { cancel(); _ = resp.Body.Close(); wg.Wait() })
	if got := s.next(t); got.event != "server" {
		t.Fatalf("first frame = %+v", got)
	}
	return s
}

type login struct {
	token   string
	session ksid.ID
}

// signedIn returns token's persisted session.
func signedIn(t *testing.T, e *testEnv, token string) login {
	var me dto.UserResponse
	if code := e.doJSON(t, http.MethodGet, "/api/v1/auth/me", nil, &me, token); code != http.StatusOK {
		t.Fatalf("me: %d", code)
	}
	return login{token: token, session: me.SessionID}
}

// listen opens l's native MCP subscription to the workspace catalog of ws.
func (f *eventsFixture) listen(t *testing.T, l login, ws ksid.ID) *mcpStream {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "subscriptions/listen",
		"params": map[string]any{
			"notifications": map[string]any{"resourceSubscriptions": []string{voiceItemsURI}},
			"_meta": map[string]any{
				"io.modelcontextprotocol/protocolVersion":    mcp.ProtocolVersion,
				"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "isolation-test", "version": "1"},
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				"openai/session": "isolation",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.env.server.URL+goModeMCPEndpoint+"?workspaceId="+ws.String(), bytes.NewReader(body))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+l.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Mcp-Protocol-Version", mcp.ProtocolVersion)
	req.Header.Set("Mcp-Method", "subscriptions/listen")
	resp, err := f.env.server.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		_ = resp.Body.Close()
		t.Fatalf("listen: %d", resp.StatusCode)
	}
	s := &mcpStream{methods: make(chan string, 16)}
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(s.methods)
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			data, ok := strings.CutPrefix(scanner.Text(), "data: ")
			if !ok {
				continue
			}
			var message struct {
				Method string `json:"method"`
			}
			if json.Unmarshal([]byte(data), &message) == nil && message.Method != "" {
				s.methods <- message.Method
			}
		}
	})
	t.Cleanup(func() { cancel(); _ = resp.Body.Close(); wg.Wait() })
	for _, want := range []string{"notifications/subscriptions/acknowledged", "notifications/subscriptions/initial_state"} {
		if got := s.next(t); got != want {
			t.Fatalf("message = %q, want %q", got, want)
		}
	}
	return s
}

type sseFrame struct{ event, data string }

type eventStream struct {
	frames chan sseFrame
}

// next returns the next frame other than a heartbeat; the zero frame means the
// server ended the stream.
func (s *eventStream) next(t *testing.T) sseFrame {
	for {
		select {
		case frame := <-s.frames:
			if frame.event != "heartbeat" {
				return frame
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no frame")
		}
	}
}

// receives asserts that the next frame is the workspace event about node.
func (s *eventStream) receives(t *testing.T, node ksid.ID) {
	if frame := s.next(t); frame.event != "workspace" || !strings.Contains(frame.data, `"node_id":"`+node.String()+`"`) {
		t.Fatalf("frame = %+v, want the event of %s", frame, node)
	}
}

// revoked asserts that the stream delivers no further event: it ends with an
// access frame.
func (s *eventStream) revoked(t *testing.T) {
	if frame := s.next(t); frame.event != "access" {
		t.Fatalf("frame = %+v, want access", frame)
	}
	if frame := s.next(t); frame != (sseFrame{}) {
		t.Fatalf("frame after access = %+v, want the end of the stream", frame)
	}
}

func TestGoModeMCPStreamIsolation(t *testing.T) {
	t.Run("workspace membership", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		ws1, ws2 := f.listen(t, f.b1, f.ws1), f.listen(t, f.b1, f.ws2)
		m, err := f.env.wsMemService.Get(f.member, f.ws1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.env.wsMemService.Delete(m.ID); err != nil {
			t.Fatal(err)
		}
		f.write(t, f.owner, f.ws1)
		f.write(t, f.owner, f.ws2)
		ws1.ends(t)
		ws2.updated(t)
	})

	t.Run("role", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		ws1, ws2 := f.listen(t, f.b1, f.ws1), f.listen(t, f.b1, f.ws2)
		if code := f.env.doJSON(t, http.MethodPost, "/api/v1/workspaces/"+f.ws1.String()+"/users/role", dto.UpdateWSMemberRoleRequest{UserID: f.member, Role: dto.WSRoleViewer}, nil, f.owner.token); code != http.StatusOK {
			t.Fatalf("downgrade: %d", code)
		}
		f.write(t, f.owner, f.ws1)
		ws1.ends(t)
		// The subscription follows the role it was admitted with; a viewer resubscribes.
		viewer := f.listen(t, f.b1, f.ws1)
		f.write(t, f.owner, f.ws1)
		viewer.updated(t)
		f.write(t, f.owner, f.ws2)
		ws2.updated(t)
	})

	t.Run("session", func(t *testing.T) {
		t.Parallel()
		f := newEventsFixture(t)
		revoked, other := f.listen(t, f.b1, f.ws1), f.listen(t, f.b2, f.ws1)
		if code := f.env.doJSON(t, http.MethodPost, "/api/v1/auth/sessions/revoke", dto.RevokeSessionRequest{SessionID: f.b1.session}, nil, f.b2.token); code != http.StatusOK {
			t.Fatalf("revoke: %d", code)
		}
		revoked.ends(t)
		f.write(t, f.owner, f.ws1)
		other.updated(t)
	})
}

type mcpStream struct {
	methods chan string
}

// next returns the next notification method; "" means the server ended the stream.
func (s *mcpStream) next(t *testing.T) string {
	select {
	case method := <-s.methods:
		return method
	case <-time.After(5 * time.Second):
		t.Fatal("no notification")
		return ""
	}
}

// updated asserts that the stream reports a resource update.
func (s *mcpStream) updated(t *testing.T) {
	if got := s.next(t); got != string(mcp.NotificationMethodResourcesUpdated) {
		t.Fatalf("notification = %q, want a resource update", got)
	}
}

// ends asserts that the stream ends; a withdrawal may first invalidate its
// resources so the client rereads them under its current access.
func (s *mcpStream) ends(t *testing.T) {
	for {
		switch got := s.next(t); got {
		case "":
			return
		case string(mcp.NotificationMethodResourcesUpdated):
		default:
			t.Fatalf("notification = %q, want the end of the stream", got)
		}
	}
}
