// Tests that encoding/json/v2 reads the table headers released binaries wrote and rewrites their bytes.

package v1

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"
)

func TestSchemaHeader(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]SchemaHeader{
		"full": {
			Version: CurrentVersion,
			Columns: []Column{
				{Name: "id", Type: ColumnTypeText, Required: true, Description: "Unique identifier"},
				{Name: "data", Type: ColumnTypeJSONB},
			},
			Properties: json.RawMessage(`[{"name":"Title","type":"text","required":true}]`),
		},
		"absent properties": {Version: CurrentVersion, Columns: []Column{}},
		"empty array":       {Version: CurrentVersion, Columns: []Column{}, Properties: json.RawMessage(`[]`)},
		"empty object":      {Version: CurrentVersion, Columns: []Column{}, Properties: json.RawMessage(`{}`)},
		"empty string":      {Version: CurrentVersion, Columns: []Column{}, Properties: json.RawMessage(`""`)},
		"explicit null":     {Version: CurrentVersion, Columns: []Column{}, Properties: json.RawMessage(`null`)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Released binaries wrote each header with this encoding/json v1 call.
			line, err := json.Marshal(&want)
			if err != nil {
				t.Fatal(err)
			}
			var got SchemaHeader
			if err := jsonv2.Unmarshal(line, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("v2 read %+v, want %+v", got, want)
			}
			rewritten, err := jsonv2.Marshal(&got, jsonv2.Deterministic(true))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rewritten, line) {
				t.Fatalf("v2 wrote %s, v1 wrote %s", rewritten, line)
			}
		})
	}
	t.Run("null columns", func(t *testing.T) {
		t.Parallel()
		// encoding/json v1 wrote a nil Columns as null; v2 reads it as nil.
		var got SchemaHeader
		if err := jsonv2.Unmarshal([]byte(`{"version":"1.0","columns":null}`), &got); err != nil || got.Columns != nil {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
}
