// Tests that MCP tool types stay apart from the API DTOs and results conform to their output schemas.

package server

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/gomodedev/gomode"
	"github.com/gomodedev/gomode/mcp"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/mcpschema"
)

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
