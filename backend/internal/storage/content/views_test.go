// Tests for view types.

package content

import (
	"testing"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"

	"github.com/maruel/ksid"
)

func TestView(t *testing.T) {
	t.Parallel()

	t.Run("Validate", func(t *testing.T) {
		t.Parallel()

		t.Run("valid view", func(t *testing.T) {
			t.Parallel()

			v := &contentv1.View{
				ID:   ksid.NewID(),
				Name: "My View",
				Type: contentv1.ViewTypeTable,
			}
			if err := v.Validate(); err != nil {
				t.Errorf("Validate() unexpected error: %v", err)
			}
		})

		t.Run("missing ID", func(t *testing.T) {
			t.Parallel()

			v := &contentv1.View{
				Name: "My View",
				Type: contentv1.ViewTypeTable,
			}
			if err := v.Validate(); err == nil {
				t.Error("Validate() expected error for missing ID")
			}
		})

		t.Run("missing name", func(t *testing.T) {
			t.Parallel()

			v := &contentv1.View{
				ID:   ksid.NewID(),
				Type: contentv1.ViewTypeTable,
			}
			if err := v.Validate(); err == nil {
				t.Error("Validate() expected error for missing name")
			}
		})
	})

	t.Run("GetID", func(t *testing.T) {
		t.Parallel()

		id := ksid.NewID()
		v := &contentv1.View{ID: id}
		if v.GetID() != id {
			t.Errorf("GetID() = %v, want %v", v.GetID(), id)
		}
	})
}
