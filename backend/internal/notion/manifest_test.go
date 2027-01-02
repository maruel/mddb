// Tests for view manifest parsing.

package notion

import (
	"os"
	"path/filepath"
	"testing"

	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"
)

func TestParseManifest(t *testing.T) {
	t.Parallel()

	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		yaml := `
version: 1
databases:
  - notion_id: "db-123"
    views:
      - name: "All Tasks"
        type: table
        default: true
        columns:
          - property: "Title"
            width: 300
          - property: "Status"
        sorts:
          - property: "Due Date"
            direction: asc
      - name: "By Status"
        type: board
        group_by: "Status"
        hidden_groups:
          - "Archived"
        filters:
          - property: "Archived"
            operator: not_equals
            value: true
`
		manifest, err := ParseManifest(writeManifest(t, yaml))
		if err != nil {
			t.Fatalf("ParseManifest failed: %v", err)
		}

		if manifest.Version != 1 {
			t.Errorf("expected version 1, got %d", manifest.Version)
		}

		if len(manifest.Databases) != 1 {
			t.Fatalf("expected 1 database, got %d", len(manifest.Databases))
		}

		db := manifest.Databases[0]
		if db.NotionID != "db-123" {
			t.Errorf("expected notion_id %q, got %q", "db-123", db.NotionID)
		}

		if len(db.Views) != 2 {
			t.Fatalf("expected 2 views, got %d", len(db.Views))
		}

		// Check first view
		view1 := db.Views[0]
		if view1.Name != "All Tasks" {
			t.Errorf("expected name %q, got %q", "All Tasks", view1.Name)
		}
		if view1.Type != "table" {
			t.Errorf("expected type %q, got %q", "table", view1.Type)
		}
		if !view1.Default {
			t.Error("expected default to be true")
		}
		if len(view1.Columns) != 2 {
			t.Errorf("expected 2 columns, got %d", len(view1.Columns))
		}
		if view1.Columns[0].Width != 300 {
			t.Errorf("expected width 300, got %d", view1.Columns[0].Width)
		}
		if len(view1.Sorts) != 1 {
			t.Errorf("expected 1 sort, got %d", len(view1.Sorts))
		}

		// Check second view
		view2 := db.Views[1]
		if view2.Name != "By Status" {
			t.Errorf("expected name %q, got %q", "By Status", view2.Name)
		}
		if view2.Type != "board" {
			t.Errorf("expected type %q, got %q", "board", view2.Type)
		}
		if view2.GroupBy != "Status" {
			t.Errorf("expected group_by %q, got %q", "Status", view2.GroupBy)
		}
		if len(view2.HiddenGroups) != 1 || view2.HiddenGroups[0] != "Archived" {
			t.Errorf("expected hidden_groups [Archived], got %v", view2.HiddenGroups)
		}
		if len(view2.Filters) != 1 {
			t.Errorf("expected 1 filter, got %d", len(view2.Filters))
		}
	})

	t.Run("invalid", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			yaml string
		}{
			{
				"invalid version",
				`version: 99
databases: []`,
			},
			{
				"missing notion_id",
				`version: 1
databases:
  - views:
      - name: "Test"
        type: table`,
			},
			{
				"missing view name",
				`version: 1
databases:
  - notion_id: "db-123"
    views:
      - type: table`,
			},
			{
				"missing view type",
				`version: 1
databases:
  - notion_id: "db-123"
    views:
      - name: "Test"`,
			},
			{
				"invalid view type",
				`version: 1
databases:
  - notion_id: "db-123"
    views:
      - name: "Test"
        type: invalid`,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				_, err := ParseManifest(writeManifest(t, tt.yaml))
				if err == nil {
					t.Error("expected error, got nil")
				}
			})
		}
	})

	t.Run("compound filters", func(t *testing.T) {
		t.Parallel()

		yaml := `
version: 1
databases:
  - notion_id: "db-123"
    views:
      - name: "Test"
        type: table
        filters:
          - and:
              - property: "Status"
                operator: equals
                value: "Active"
              - property: "Priority"
                operator: gt
                value: 5
          - or:
              - property: "Type"
                operator: equals
                value: "Bug"
              - property: "Type"
                operator: equals
                value: "Feature"
`

		manifest, err := ParseManifest(writeManifest(t, yaml))
		if err != nil {
			t.Fatalf("ParseManifest failed: %v", err)
		}

		views := manifest.ToContentViews("db-123")
		if len(views) != 1 {
			t.Fatalf("expected 1 view, got %d", len(views))
		}

		filters := views[0].Filters
		if len(filters) != 2 {
			t.Fatalf("expected 2 filters, got %d", len(filters))
		}

		// Check AND filter
		andFilter := filters[0]
		if len(andFilter.And) != 2 {
			t.Errorf("expected 2 AND conditions, got %d", len(andFilter.And))
		}

		// Check OR filter
		orFilter := filters[1]
		if len(orFilter.Or) != 2 {
			t.Errorf("expected 2 OR conditions, got %d", len(orFilter.Or))
		}
	})
}

func TestManifest(t *testing.T) {
	t.Parallel()

	t.Run("ViewsForDatabase", func(t *testing.T) {
		t.Parallel()

		yaml := `
version: 1
databases:
  - notion_id: "db-1"
    views:
      - name: "View 1"
        type: table
  - notion_id: "db-2"
    views:
      - name: "View 2"
        type: board
      - name: "View 3"
        type: gallery
`

		manifest, err := ParseManifest(writeManifest(t, yaml))
		if err != nil {
			t.Fatalf("ParseManifest failed: %v", err)
		}

		t.Run("existing database", func(t *testing.T) {
			t.Parallel()

			views := manifest.ViewsForDatabase("db-2")
			if len(views) != 2 {
				t.Fatalf("expected 2 views, got %d", len(views))
			}
			if views[0].Name != "View 2" {
				t.Errorf("expected %q, got %q", "View 2", views[0].Name)
			}
		})

		t.Run("non-existing database", func(t *testing.T) {
			t.Parallel()

			views := manifest.ViewsForDatabase("db-999")
			if views != nil {
				t.Errorf("expected nil, got %v", views)
			}
		})
	})

	t.Run("ToContentViews", func(t *testing.T) {
		t.Parallel()

		yaml := `
version: 1
databases:
  - notion_id: "db-123"
    views:
      - name: "All Tasks"
        type: table
        default: true
        columns:
          - property: "Title"
            width: 300
          - property: "Status"
            visible: false
        sorts:
          - property: "Due Date"
            direction: desc
        filters:
          - property: "Active"
            operator: equals
            value: true
      - name: "By Status"
        type: board
        group_by: "Status"
        hidden_groups:
          - "Archived"
`

		manifest, err := ParseManifest(writeManifest(t, yaml))
		if err != nil {
			t.Fatalf("ParseManifest failed: %v", err)
		}

		views := manifest.ToContentViews("db-123")
		if len(views) != 2 {
			t.Fatalf("expected 2 views, got %d", len(views))
		}

		// Check first view
		v1 := views[0]
		if v1.Name != "All Tasks" {
			t.Errorf("expected name %q, got %q", "All Tasks", v1.Name)
		}
		if v1.Type != contentv1.ViewTypeTable {
			t.Errorf("expected type %q, got %q", contentv1.ViewTypeTable, v1.Type)
		}
		if !v1.Default {
			t.Error("expected default to be true")
		}
		if len(v1.Columns) != 2 {
			t.Errorf("expected 2 columns, got %d", len(v1.Columns))
		}
		if v1.Columns[0].Property != "Title" || v1.Columns[0].Width != 300 || !v1.Columns[0].Visible {
			t.Errorf("column 0 mismatch: %+v", v1.Columns[0])
		}
		if v1.Columns[1].Visible {
			t.Error("expected column 1 to be hidden")
		}
		if len(v1.Sorts) != 1 {
			t.Fatalf("expected 1 sort, got %d", len(v1.Sorts))
		}
		if v1.Sorts[0].Direction != contentv1.SortDesc {
			t.Errorf("expected desc, got %s", v1.Sorts[0].Direction)
		}
		if len(v1.Filters) != 1 {
			t.Errorf("expected 1 filter, got %d", len(v1.Filters))
		}
		if v1.Filters[0].Operator != contentv1.FilterOpEquals {
			t.Errorf("expected equals operator, got %q", v1.Filters[0].Operator)
		}

		// Check second view
		v2 := views[1]
		if v2.Name != "By Status" {
			t.Errorf("expected name %q, got %q", "By Status", v2.Name)
		}
		if v2.Type != contentv1.ViewTypeBoard {
			t.Errorf("expected type %q, got %q", contentv1.ViewTypeBoard, v2.Type)
		}
		if len(v2.Groups) != 1 {
			t.Fatalf("expected 1 group, got %d", len(v2.Groups))
		}
		if v2.Groups[0].Property != "Status" {
			t.Errorf("expected group property %q, got %q", "Status", v2.Groups[0].Property)
		}
		if len(v2.Groups[0].Hidden) != 1 {
			t.Errorf("expected 1 hidden group, got %d", len(v2.Groups[0].Hidden))
		}
	})
}

// writeManifest writes a manifest to a file and returns its path.
func writeManifest(t *testing.T, data string) string {
	path := filepath.Join(t.TempDir(), "views.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
