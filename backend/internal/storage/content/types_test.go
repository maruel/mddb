// Tests for content type helpers.

package content

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"mime"
	"testing"

	"github.com/maruel/apisdkgen/apidto"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"

	"github.com/maruel/ksid"
)

func TestDataRecord(t *testing.T) {
	t.Parallel()

	t.Run("decoding keeps produced floating point revisions stable", func(t *testing.T) {
		t.Parallel()

		for _, value := range []float64{0, -1.25, math.MaxFloat64, math.SmallestNonzeroFloat64, 1e18, 1e30} {
			record := &contentv1.DataRecord{ID: ksid.ID(1), Data: map[string]any{"number": value}}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			var loaded contentv1.DataRecord
			if err := json.Unmarshal(data, &loaded); err != nil {
				t.Fatal(err)
			}
			before, err := RecordRevision(record)
			if err != nil {
				t.Fatal(err)
			}
			after, err := RecordRevision(&loaded)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Fatalf("float %g changed revision after decode", value)
			}
		}
	})
	t.Run("decoding preserves large signed integer revisions", func(t *testing.T) {
		t.Parallel()

		for _, value := range []int64{9007199254740993, -9007199254740993, math.MaxInt64, math.MinInt64, 1000000000000000128} {
			record := &contentv1.DataRecord{ID: ksid.ID(1), Data: map[string]any{"number": value, "nested": []any{value}}}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			var loaded contentv1.DataRecord
			if err := json.Unmarshal(data, &loaded); err != nil {
				t.Fatal(err)
			}
			if loaded.Data["number"] != value {
				t.Fatalf("lost integer %d: %#v", value, loaded.Data)
			}
			before, err := RecordRevision(record)
			if err != nil {
				t.Fatal(err)
			}
			after, err := RecordRevision(&loaded)
			if err != nil {
				t.Fatal(err)
			}
			if before != after {
				t.Fatalf("integer %d changed revision after decode", value)
			}
		}
	})
	t.Run("Clone", func(t *testing.T) {
		t.Parallel()

		t.Run("copies values", func(t *testing.T) {
			t.Parallel()

			original := &contentv1.DataRecord{
				ID:       ksid.ID(1),
				Data:     map[string]any{"name": "test", "count": 42},
				Created:  apidto.Now(),
				Modified: apidto.Now(),
			}
			clone := original.Clone()
			if clone.ID != original.ID {
				t.Errorf("Clone ID = %v, want %v", clone.ID, original.ID)
			}
			if clone.Data["name"] != original.Data["name"] {
				t.Error("Clone Data not properly copied")
			}
			clone.Data["name"] = "modified"
			if original.Data["name"] == "modified" {
				t.Error("Clone Data should not share reference with original")
			}
		})
		t.Run("deep copies slices", func(t *testing.T) {
			t.Parallel()

			original := &contentv1.DataRecord{
				ID:   ksid.ID(1),
				Data: map[string]any{"tags": []string{"a", "b", "c"}},
			}
			clone := original.Clone()
			// Modify the cloned slice
			cloned, ok := clone.Data["tags"].([]string)
			if !ok {
				t.Fatalf("cloned tags %T", clone.Data["tags"])
			}
			cloned[0] = "modified"
			// Original should be unchanged
			if tags, ok := original.Data["tags"].([]string); !ok || tags[0] != "a" {
				t.Error("Clone should deep copy slices")
			}
		})
		t.Run("deep copies any slices", func(t *testing.T) {
			t.Parallel()

			original := &contentv1.DataRecord{
				ID:   ksid.ID(1),
				Data: map[string]any{"values": []any{1, "two", 3.0}},
			}
			clone := original.Clone()
			cloned, ok := clone.Data["values"].([]any)
			if !ok {
				t.Fatalf("cloned values %T", clone.Data["values"])
			}
			cloned[1] = "modified"
			if values, ok := original.Data["values"].([]any); !ok || values[1] != "two" {
				t.Error("Clone should deep copy []any slices")
			}
		})
		t.Run("deep copies nested maps", func(t *testing.T) {
			t.Parallel()

			original := &contentv1.DataRecord{
				ID:   ksid.ID(1),
				Data: map[string]any{"nested": map[string]any{"key": "value"}},
			}
			clone := original.Clone()
			cloned, ok := clone.Data["nested"].(map[string]any)
			if !ok {
				t.Fatalf("cloned nested %T", clone.Data["nested"])
			}
			cloned["key"] = "modified"
			if nested, ok := original.Data["nested"].(map[string]any); !ok || nested["key"] != "value" {
				t.Error("Clone should deep copy nested maps")
			}
		})
		t.Run("nil data", func(t *testing.T) {
			t.Parallel()

			original := &contentv1.DataRecord{ID: ksid.ID(1), Data: nil}
			if original.Clone().Data != nil {
				t.Error("Clone of nil Data should be nil")
			}
		})
	})
	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		if got := (&contentv1.DataRecord{ID: ksid.ID(42)}).GetID(); got != ksid.ID(42) {
			t.Errorf("GetID() = %v, want %v", got, ksid.ID(42))
		}
	})
	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid", func(t *testing.T) {
			t.Parallel()

			if err := (&contentv1.DataRecord{ID: ksid.ID(1)}).Validate(); err != nil {
				t.Errorf("Validate() unexpected error: %v", err)
			}
		})
		t.Run("zero ID", func(t *testing.T) {
			t.Parallel()

			if err := (&contentv1.DataRecord{ID: ksid.ID(0)}).Validate(); err == nil {
				t.Error("Validate() expected error for zero ID")
			}
		})
	})
}

func TestRecordRevision(t *testing.T) {
	t.Parallel()

	t.Run("map keys do not change the revision", func(t *testing.T) {
		t.Parallel()

		data := contentv1.RecordData{}
		for i := range 32 {
			data[fmt.Sprintf("p%02d", i)] = map[string]any{"x": float64(i), "y": "v"}
		}
		record := &contentv1.DataRecord{ID: ksid.ID(2), Data: data}
		want, err := RecordRevision(record)
		if err != nil {
			t.Fatal(err)
		}
		for range 10 {
			if got, err := RecordRevision(record); err != nil || got != want {
				t.Fatalf("RecordRevision() = %s, %v, want %s", got, err, want)
			}
		}
	})
}

func TestAssetMIMEType(t *testing.T) {
	t.Parallel()

	// A system can declare an uppercase extension of its own.
	if err := errors.Join(
		mime.AddExtensionType(".PNG", "application/x-wrong"),
		mime.AddExtensionType(".png", "image/png"),
	); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, want string
	}{
		{"photo.png", "image/png"},
		{"PHOTO.PNG", "image/png"},
		{"photo.unknown-extension", ""},
		{"photo", ""},
	} {
		if got := AssetMIMEType(test.name); got != test.want {
			t.Errorf("%s has type %q, want %q", test.name, got, test.want)
		}
	}
}
