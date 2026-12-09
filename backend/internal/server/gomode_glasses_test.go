// Tests private glasses text, section navigation, and authorization over MCP.

package server

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"github.com/gomodedev/gomode"
	"github.com/gomodedev/gomode/mcp"
)

func TestRenderGlassesPage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, markdown, want string
		cut                  bool
	}{
		{"Heading", "# Title\n## Sub\n#hashtag", "Title\nSub\n#hashtag", false},
		{"Lists", "- one\n* two\n+ three\n1. four", "- one\n- two\n- three\n1. four", false},
		{"Tasks", "- [ ] milk\n- [X] eggs", "[ ] milk\n[x] eggs", false},
		{"Inline", "**bold** __strong__ ~~old~~ `code` snake_case *em*", "bold strong old code snake_case *em*", false},
		{"Links", "See [docs](https://example.com) ![](a.png) ![logo](b.png)", "See docs  logo", false},
		{"Quote", "> > quoted", "quoted", false},
		{"Rules", "a\n\n---\n\n* * *\n\nb", "a\n\nb", false},
		{"Table", "| a | b |\n|---|:-:|\n| 1 | 2 |", "| a | b |\n| 1 | 2 |", false},
		{"Code", "before\n```go\n  x := **1**\n```\nafter", "before\n  x := **1**\nafter", false},
		{"Blank", "\n\na\n\n\n\nb\n\n", "a\n\nb", false},
		{"Cut", "first line\nsecond li", "first line…", true},
		{"CutOneLine", "a very long li", "a very long li…", true},
		{"Empty", "---\n\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := renderGlassesPage(tc.markdown, tc.cut)
			if got := p.text(0); got != tc.want {
				t.Fatalf("glasses text for %q = %q, want %q", tc.markdown, got, tc.want)
			}
		})
	}
	t.Run("Intro", func(t *testing.T) {
		t.Parallel()

		p := renderGlassesPage("Overview\n\n> ## In a quote\n\n# First section\nBody\n## Partial heading", true)
		if len(p.starts) != 1 || p.text(1) != "First section\nBody…" {
			t.Fatalf("sections = %d, first section = %q", len(p.starts), p.text(0))
		}
	})
	t.Run("IndentedCode", func(t *testing.T) {
		t.Parallel()

		p := renderGlassesPage("Overview\n\n    # Space-indented code\n  \t# Tab-indented code\n\n   ## Valid heading\nBody", false)
		if len(p.starts) != 1 || p.text(1) != "Valid heading\nBody" || p.text(0) != "Overview\n\nSpace-indented code\nTab-indented code\n\nValid heading\nBody" {
			t.Fatalf("section count = %d, display text = %q", len(p.starts), p.text(0))
		}
	})
}

// glassesOutcome is the wire result of a node_show_on_glasses call.
type glassesOutcome struct {
	IsError           bool                      `json:"isError"`
	Content           []mcp.ContentBlock        `json:"content"`
	StructuredContent mcp.TextOutput            `json:"structuredContent"`
	Meta              map[string]jsontext.Value `json:"_meta"`
}

//nolint:paralleltest,tparallel // Subtests share one fixture and run as ordered steps.
func TestGoModeMCPGlassesSections(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	const email = "gomode-glasses-sections@example.com"
	token, ws := setupGoModeWorkspace(t, env, email)
	const session = "reading"
	const markdown = "# First\n\nGather your materials.\n\n````md\n```\n# Example code\n````\n\n## Second\n\nAssemble the frame.\n\n## Third\n\nHang the frame."
	node := callMCPTool(t, env, token, "page_create", map[string]any{"title": "Guide", "content": markdown}).StructuredContent.Node
	display := gomode.Display{Width: 576, Height: 288, Shape: gomode.DisplayShapeRectangle, ColorSpace: gomode.DisplayColorSpaceLuminance, BitsPerPixel: 4}
	all := gomode.InputDevice{Inputs: []gomode.Input{gomode.InputYes, gomode.InputNo, gomode.InputDown, gomode.InputUp}}
	yes := gomode.InputDevice{Inputs: []gomode.Input{gomode.InputYes}}
	show := func(t *testing.T, nodeID string, inputs ...gomode.Input) glassesOutcome {
		extensions := map[string]any{gomode.DisplayExtension: display}
		if len(inputs) != 0 {
			extensions[gomode.InputExtension] = gomode.InputDevice{Inputs: inputs}
		}
		raw := callMCPNamed(t, env, token, "tools/call", map[string]any{
			"name": "node_show_on_glasses", "arguments": map[string]string{"nodeId": nodeID},
			"_meta": map[string]any{"openai/session": session, "io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": extensions}},
		}, "node_show_on_glasses")
		var out glassesOutcome
		if err := json.Unmarshal(raw, &out); err != nil || out.IsError {
			t.Fatalf("show page: %s (%v)", raw, err)
		}
		return out
	}
	press := func(t *testing.T, credential, conversation, handle string, input gomode.Input, device any) mcpTestResponse {
		extensions := map[string]any{gomode.DisplayExtension: display}
		if device != nil {
			extensions[gomode.InputExtension] = device
		}
		meta := map[string]any{"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": extensions}}
		if conversation != "" {
			meta["openai/session"] = conversation
		}
		params := map[string]any{"handle": handle, "input": input, "source": "ring", "_meta": meta}
		return mcpResponseAt(t, env, credential, goModeMCPEndpoint, string(mcp.MethodInput), params, "")
	}
	target := func(t *testing.T, meta map[string]jsontext.Value, inputs ...gomode.Input) string {
		raw, exists := meta[gomode.InputExtension]
		if len(inputs) == 0 && !exists {
			return ""
		}
		var out gomode.InputTarget
		if err := json.Unmarshal(raw, &out); err != nil || out.Validate() != nil || !slices.Equal(out.Inputs, inputs) {
			t.Fatalf("input target %s, want %v (%v)", raw, inputs, err)
		}
		return out.Handle
	}
	step := func(t *testing.T, handle string, input gomode.Input, device gomode.InputDevice, text string, inputs ...gomode.Input) string {
		out := press(t, token, session, handle, input, device)
		var res glassesOutcome
		if err := json.Unmarshal(out.Result, &res); err != nil || out.Error != nil || len(res.Content) != 1 || res.Content[0].Text != text || !slices.Equal(res.Content[0].Annotations.Audience, []mcp.Role{mcp.RoleUser}) {
			t.Fatalf("input %s returned %s (%+v, %v), want private text %q", input, out.Result, out.Error, err, text)
		}
		if len(res.Meta) > 1 || len(res.Meta) == 1 && len(res.Meta[gomode.InputExtension]) == 0 {
			t.Fatalf("navigation published unrelated metadata: %v", res.Meta)
		}
		return target(t, res.Meta, inputs...)
	}
	t.Run("valid", func(t *testing.T) {
		discover := callMCP(t, env, token, "server/discover", map[string]any{})
		var d mcp.ServerDiscoverResult
		if err := json.Unmarshal(discover, &d); err != nil || string(d.Capabilities.Extensions[gomode.InputExtension]) != "{}" {
			t.Fatalf("input extension missing from discovery: %s (%v)", discover, err)
		}
		const full = "Guide\n\nFirst\n\nGather your materials.\n\n```\n# Example code\n\nSecond\n\nAssemble the frame.\n\nThird\n\nHang the frame."
		base := show(t, node.ID, all.Inputs...)
		if len(base.Content) != 2 || base.Content[1].Text != full {
			t.Fatalf("initial text: %+v", base.Content)
		}
		first := target(t, base.Meta, gomode.InputYes)
		const second = "Second\n\nAssemble the frame.\n\nThird\n\nHang the frame."
		const third = "Third\n\nHang the frame."
		next := step(t, first, gomode.InputYes, yes, second, gomode.InputYes)
		last := step(t, next, gomode.InputYes, all, third, gomode.InputNo)
		next = step(t, last, gomode.InputNo, all, second, gomode.InputNo, gomode.InputYes)
		step(t, next, gomode.InputNo, all, full, gomode.InputYes)
		step(t, next, gomode.InputYes, yes, third)
		var disconnected mcp.InputResult
		raw := callMCP(t, env, token, string(mcp.MethodInput), map[string]any{
			"handle": first, "input": gomode.InputYes, "_meta": map[string]any{
				"openai/session": session,
				"io.modelcontextprotocol/clientCapabilities": map[string]any{"extensions": map[string]any{gomode.InputExtension: yes}},
			},
		})
		if err := json.Unmarshal(raw, &disconnected); err != nil || len(disconnected.Content) != 0 || len(disconnected.Meta) != 0 {
			t.Fatalf("disconnected input = %s (%v)", raw, err)
		}
		target(t, show(t, node.ID).Meta)
		target(t, show(t, node.ID, gomode.InputDown, gomode.InputUp).Meta)
		single := callMCPTool(t, env, token, "page_create", map[string]any{"title": "Plain", "content": "# Only\n\nA paragraph."}).StructuredContent.Node
		target(t, show(t, single.ID, gomode.InputYes, gomode.InputNo).Meta)
	})
	t.Run("error", func(t *testing.T) {
		handle := target(t, show(t, node.ID, gomode.InputYes, gomode.InputNo).Meta, gomode.InputYes)
		rejected := func(t *testing.T, out mcpTestResponse, message string) {
			if len(out.Result) != 0 || out.Error == nil || out.Error.Code != mcp.InvalidParamsCode || out.Error.Message != message {
				t.Fatalf("result = %s, error = %+v, want %q", out.Result, out.Error, message)
			}
		}
		t.Run("Invalid", func(t *testing.T) {
			rejected(t, press(t, token, session, "."+handle, gomode.InputYes, all), "invalid glasses page handle")
			rejected(t, press(t, token, "", handle, gomode.InputYes, all), "glasses page belongs to another conversation")
			rejected(t, press(t, token, "another-conversation", handle, gomode.InputYes, all), "glasses page belongs to another conversation")
			rejected(t, press(t, token, session, handle, gomode.InputDown, all), `page section does not take "down" input`)
		})
		t.Run("SectionBounds", func(t *testing.T) {
			b, err := base64.RawURLEncoding.DecodeString(handle)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]jsontext.Value
			if err := json.Unmarshal(b, &fields); err != nil {
				t.Fatal(err)
			}
			for _, section := range []string{"-1", "3"} {
				fields["section"] = jsontext.Value(section)
				b, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				rejected(t, press(t, token, session, base64.RawURLEncoding.EncodeToString(b), gomode.InputNo, all), "invalid glasses page handle")
			}
		})
		t.Run("CurrentCapabilities", func(t *testing.T) {
			rejected(t, press(t, token, session, handle, gomode.InputYes, nil), "glasses input capability is missing or invalid")
			rejected(t, press(t, token, session, handle, gomode.InputYes, gomode.InputDevice{}), "glasses input capability is missing or invalid")
			next := step(t, handle, gomode.InputYes, all, "Second\n\nAssemble the frame.\n\nThird\n\nHang the frame.", gomode.InputNo, gomode.InputYes)
			rejected(t, press(t, token, session, next, gomode.InputNo, yes), `page section does not take "no" input`)
		})
		t.Run("OtherWorkspace", func(t *testing.T) {
			other, _ := setupGoModeWorkspace(t, env, "gomode-other-workspace@example.com")
			rejected(t, press(t, other, session, handle, gomode.InputYes, all), "glasses page is outside the active workspace")
		})
		t.Run("ChangedPage", func(t *testing.T) {
			updated := callMCPTool(t, env, token, "node_update", map[string]any{"nodeId": node.ID, "expectedRevision": node.Revision, "title": "Revised", "content": markdown})
			if updated.IsError {
				t.Fatalf("update page: %+v", updated.StructuredContent)
			}
			rejected(t, press(t, token, session, handle, gomode.InputYes, all), "page changed; show it on the glasses again")
		})
		t.Run("LostWorkspaceAccess", func(t *testing.T) {
			handle := target(t, show(t, node.ID, gomode.InputYes).Meta, gomode.InputYes)
			u, err := env.userService.GetByEmail(email)
			if err != nil {
				t.Fatal(err)
			}
			workspace, err := env.wsService.Get(ws)
			if err != nil {
				t.Fatal(err)
			}
			wm, err := env.wsMemService.Get(u.ID, ws)
			if err != nil {
				t.Fatal(err)
			}
			om, err := env.orgMemService.Get(u.ID, workspace.OrganizationID)
			if err != nil {
				t.Fatal(err)
			}
			if err := env.wsMemService.Delete(wm.ID); err != nil {
				t.Fatal(err)
			}
			if err := env.orgMemService.Delete(om.ID); err != nil {
				t.Fatal(err)
			}
			rejected(t, press(t, token, session, handle, gomode.InputYes, all), "glasses page is outside the active workspace")
		})
	})
}

func TestGoModeMCPShowNodeOnGlasses(t *testing.T) {
	t.Parallel()
	env := setupTestEnv(t)
	token, _ := setupGoModeWorkspace(t, env, "gomode-glasses@example.com")
	halo := map[string]any{"extensions": map[string]any{gomode.DisplayExtension: map[string]any{
		"width": 256, "height": 256, "shape": "circle", "colorSpace": "rgb", "bitsPerPixel": 4, "imageTypes": []string{"image/png"},
	}}}
	show := func(t *testing.T, nodeID string, capabilities map[string]any) glassesOutcome {
		params := map[string]any{"name": "node_show_on_glasses", "arguments": map[string]any{"nodeId": nodeID}}
		if capabilities != nil {
			params["_meta"] = map[string]any{"io.modelcontextprotocol/clientCapabilities": capabilities}
		}
		var out glassesOutcome
		if err := json.Unmarshal(callMCPNamedAt(t, env, token, goModeMCPEndpoint, "tools/call", params, "node_show_on_glasses"), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// userOnly returns the text of the blocks whose audience is the user alone.
	userOnly := func(out glassesOutcome) []string {
		var texts []string
		for _, b := range out.Content {
			if slices.Equal(b.Annotations.Audience, []mcp.Role{mcp.RoleUser}) {
				texts = append(texts, b.Text)
			}
		}
		return texts
	}
	page := callMCPTool(t, env, token, "page_create", map[string]any{"title": "Groceries", "content": "## Today\n\n- [ ] **milk**\n- [x] eggs"}).StructuredContent.Node
	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		t.Run("Page", func(t *testing.T) {
			t.Parallel()

			out := show(t, page.ID, halo)
			if out.IsError || out.StructuredContent.Result != `The glasses show the page "Groceries".` {
				t.Fatalf("result = %+v", out)
			}
			if got := userOnly(out); !slices.Equal(got, []string{"Groceries\n\nToday\n\n[ ] milk\n[x] eggs"}) {
				t.Fatalf("glasses blocks = %q", got)
			}
		})
		t.Run("Long", func(t *testing.T) {
			t.Parallel()

			line := strings.Repeat("word ", 19) + "end\n"
			long := callMCPTool(t, env, token, "page_create", map[string]any{"title": "Long", "content": strings.Repeat(line, 2*glassesContentBytes/len(line))}).StructuredContent.Node
			out := show(t, long.ID, halo)
			if out.IsError || out.StructuredContent.Result != `The glasses show the start of the page "Long".` {
				t.Fatalf("result = %+v", out)
			}
			got := userOnly(out)
			if len(got) != 1 || len(got[0]) > glassesContentBytes || !strings.HasSuffix(got[0], "end…") {
				t.Fatalf("glasses blocks = %q", got)
			}
		})
	})
	t.Run("error", func(t *testing.T) {
		t.Parallel()

		table := callMCPTool(t, env, token, "table_create", map[string]any{"title": "Tasks", "properties": []any{}}).StructuredContent.Node
		for name, tc := range map[string]struct {
			nodeID       string
			capabilities map[string]any
		}{
			"NoGlasses": {page.ID, map[string]any{}},
			"Malformed": {page.ID, map[string]any{"extensions": map[string]any{gomode.DisplayExtension: map[string]any{"width": 0}}}},
			"NoText":    {table.ID, halo},
			"InvalidID": {"invalid", halo},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				out := show(t, tc.nodeID, tc.capabilities)
				if !out.IsError || len(userOnly(out)) != 0 {
					t.Fatalf("result = %+v, want a tool error without glasses blocks", out)
				}
			})
		}
	})
}
