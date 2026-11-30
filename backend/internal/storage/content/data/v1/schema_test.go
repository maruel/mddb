// Tests that encoding/json/v2 reads the table metadata and rows released binaries wrote and rewrites their bytes.

package v1

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"

	"github.com/maruel/apisdkgen/apitime"
	"github.com/maruel/ksid"
)

func TestTable(t *testing.T) {
	t.Parallel()
	views := []View{{
		ID:      ksid.ID(1),
		Name:    "All",
		Type:    ViewTypeTable,
		Default: true,
		Columns: []ViewColumn{{Property: "Title", Width: 120, Visible: true}, {Property: "Hidden"}},
		Filters: []Filter{
			{Property: "Title", Operator: FilterOpEquals, Value: ""},
			{Property: "Done", Operator: FilterOpIsEmpty},
			{Or: []Filter{{Property: "Tags", Operator: FilterOpContains, Value: map[string]any{"b": 1.5, "a": []any{"x", false}}}}},
		},
		Sorts:  []Sort{{Property: "Title", Direction: SortAsc}},
		Groups: []Group{{Property: "Status", Hidden: []any{"", nil, 2.0}}},
	}, {ID: ksid.ID(2), Name: "Board", Type: ViewTypeBoard}}
	properties := []Property{
		{Name: "Title", Type: PropertyTypeText, Required: true},
		{Name: "Status", Type: PropertyTypeSelect, Options: []SelectOption{{ID: "a", Name: "A", Color: "red"}, {ID: "b", Name: "B"}}},
		{Name: "Parent", Type: PropertyTypeRelation, RelationConfig: &RelationConfig{TargetNodeID: ksid.ID(3), IsDualLink: true, DualPropertyName: "Children"}},
		{Name: "Other", Type: PropertyTypeRelation, RelationConfig: &RelationConfig{TargetNodeID: ksid.ID(4)}},
		{Name: "Count", Type: PropertyTypeRollup, RollupConfig: &RollupConfig{RelationProperty: "Parent", TargetProperty: "Title", Aggregation: RollupCount}},
		{Name: "Total", Type: PropertyTypeFormula, FormulaConfig: &FormulaConfig{Expression: "1 + 1"}},
	}
	for name, want := range map[string]Table{
		"store":           {Created: NewTimestamp(apitime.UnixMilli(1_763_844_580_100)), Modified: NewTimestamp(apitime.UnixMilli(1_763_844_580_123)), Properties: properties, Title: "Tasks", Version: TableVersion, Views: views},
		"rewritten":       {Modified: NewTimestamp(apitime.UnixMilli(1_763_844_580_123)), Properties: []Property{}, Title: "Tasks", Version: TableVersion},
		"RFC 3339 before": {Created: Timestamp(`"2026-01-23T10:00:00Z"`), Modified: Timestamp(`"2026-01-23T10:00:01Z"`), Properties: []Property{}, Title: "Old"},
		"empty JSON":      {Created: Timestamp(`""`), Modified: Timestamp(`[]`), Properties: []Property{}, Title: "Hand edited"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Released binaries wrote metadata.json with this encoding/json v1 call.
			data, err := json.Marshal(&want)
			if err != nil {
				t.Fatal(err)
			}
			var got Table
			if err := jsonv2.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("v2 read %+v, want %+v", got, want)
			}
			rewritten, err := jsonv2.Marshal(&got, jsonv2.Deterministic(true))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rewritten, data) {
				t.Fatalf("v2 wrote %s\nv1 wrote %s", rewritten, data)
			}
		})
	}
	t.Run("Timestamp", func(t *testing.T) {
		t.Parallel()
		for raw, want := range map[string]apitime.Time{
			`1763844580.1`:           apitime.UnixMilli(1_763_844_580_100),
			`"2026-01-23T10:00:00Z"`: apitime.UnixMilli(1_769_162_400_000),
			`"yesterday"`:            {},
			`{"a":1}`:                {},
		} {
			var got Table
			if err := jsonv2.Unmarshal([]byte(`{"created":`+raw+`}`), &got); err != nil {
				t.Fatalf("%s: %v", raw, err)
			}
			if string(got.Created) != raw || got.Created.Time() != want {
				t.Errorf("%s: kept %s, time %d, want %d", raw, got.Created, got.Created.Time().UnixMilli(), want.UnixMilli())
			}
		}
		var got Table
		if err := jsonv2.Unmarshal([]byte(`{"created":null}`), &got); err != nil || got.Created != nil {
			t.Errorf("null: kept %q, %v", got.Created, err)
		}
	})
}

func TestDataRecord(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]DataRecord{
		"values": {
			ID:       ksid.ID(1),
			Data:     RecordData{"text": "a", "number": 1.5, "big": int64(9007199254740993), "bool": true, "null": nil, "list": []any{"x", int64(-9007199254740993), 2.0}, "nested": map[string]any{"b": 1.0, "a": "y"}},
			Created:  apitime.UnixMilli(1_763_844_580_100),
			Modified: apitime.UnixMilli(1_763_844_580_123),
		},
		"empty": {ID: ksid.ID(2), Data: RecordData{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Released binaries wrote each data.jsonl row with this encoding/json v1 call.
			line, err := json.Marshal(&want)
			if err != nil {
				t.Fatal(err)
			}
			var got DataRecord
			if err := jsonv2.Unmarshal(line, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("v2 read %#v, want %#v", got, want)
			}
			rewritten, err := jsonv2.Marshal(&got, jsonv2.Deterministic(true))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rewritten, line) {
				t.Fatalf("v2 wrote %s\nv1 wrote %s", rewritten, line)
			}
		})
	}
	t.Run("null data", func(t *testing.T) {
		t.Parallel()
		// encoding/json v1 wrote a nil Data as null; v2 reads it as nil.
		var got DataRecord
		if err := jsonv2.Unmarshal([]byte(`{"id":"2","data":null,"created":0.000,"modified":0.000}`), &got); err != nil || got.Data != nil || got.ID != 1 {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
}
