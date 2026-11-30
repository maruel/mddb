// Tests that encoding/json/v2 reads the Notion import state released binaries wrote and rewrites its bytes.

package v1

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
)

func TestIDMapping(t *testing.T) {
	t.Parallel()
	want := IDMapping{Version: IDMappingVersion, IDs: map[string]ksid.ID{"b-notion": ksid.ID(1 << 40), "a-notion": ksid.ID(2)}}
	// Released binaries wrote notion_id_mapping.json with this encoding/json v1 call.
	data, err := json.MarshalIndent(&want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkReleased(t, data, want, jsontext.WithIndent("  "), jsonv2.Deterministic(true))
}

func TestNodeEntry(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]NodeEntry{
		"child": {ID: ksid.ID(4), ParentID: ksid.ID(2), Title: "Page", Type: "document", Icon: "📄", Cover: "cover.png", Created: apitime.UnixMilli(1_763_844_580_100), Modified: apitime.UnixMilli(1_763_844_580_123)},
		"root":  {ID: ksid.ID(2), Title: "Root", Type: "table"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Released binaries wrote each nodes.jsonl row with this encoding/json v1 call.
			line, err := json.Marshal(&want)
			if err != nil {
				t.Fatal(err)
			}
			checkReleased(t, line, want)
		})
	}
}

func TestTableMetadata(t *testing.T) {
	t.Parallel()
	want := TableMetadata{Views: []contentv1.View{{
		ID:      ksid.ID(2),
		Name:    "Board",
		Type:    contentv1.ViewTypeBoard,
		Default: true,
		Columns: []contentv1.ViewColumn{{Property: "Name", Width: 200, Visible: true}},
		Filters: []contentv1.Filter{{Property: "Status", Operator: contentv1.FilterOpEquals, Value: map[string]any{"b": "x", "a": 1.0}}},
		Groups:  []contentv1.Group{{Property: "Status", Hidden: []any{""}}},
	}}}
	// Released binaries wrote views-only metadata.json with this encoding/json v1 call.
	data, err := json.MarshalIndent(&want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkReleased(t, data, want, jsontext.WithIndent("  "), jsonv2.Deterministic(true))
}

// checkReleased verifies that encoding/json/v2 reads data, the v1 encoding of
// want, as want and that the writer's options reproduce data.
func checkReleased[T any](t *testing.T, data []byte, want T, opts ...jsonv2.Options) {
	var got T
	if err := jsonv2.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("v2 read %+v, want %+v", got, want)
	}
	rewritten, err := jsonv2.Marshal(&got, opts...)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rewritten, data) {
		t.Fatalf("v2 wrote %s\nv1 wrote %s", rewritten, data)
	}
}
