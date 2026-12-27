// Tests that a Workspace clone shares no mutable state with its original.

package v1

import (
	"reflect"
	"testing"
)

func TestWorkspace(t *testing.T) {
	t.Parallel()
	t.Run("Clone", func(t *testing.T) {
		t.Parallel()
		details := func() map[string]any {
			return map[string]any{"pages": []any{map[string]any{"id": "7", "title": "Plan"}}, "files": []any{"README.md"}}
		}
		w := &Workspace{
			Settings: WorkspaceSettings{AllowedDomains: []string{"example.com"}},
			GitRemote: GitRemote{LastSyncFailure: SyncFailure{
				Operation: "pull",
				Code:      "CONFLICT",
				Details:   details(),
			}},
		}
		c := w.Clone()
		c.Settings.AllowedDomains[0] = "changed.example"
		got := c.GitRemote.LastSyncFailure.Details
		files, ok := got["files"].([]any)
		if !ok {
			t.Fatalf("cloned files %T", got["files"])
		}
		files[0] = "changed.md"
		pages, ok := got["pages"].([]any)
		if !ok {
			t.Fatalf("cloned pages %T", got["pages"])
		}
		page, ok := pages[0].(map[string]any)
		if !ok {
			t.Fatalf("cloned page %T", pages[0])
		}
		page["title"] = "Changed"
		got["new"] = true
		if got, want := w.GitRemote.LastSyncFailure.Details, details(); !reflect.DeepEqual(got, want) {
			t.Fatalf("original details %v, want %v", got, want)
		}
		if got := w.Settings.AllowedDomains[0]; got != "example.com" {
			t.Fatalf("original allowed domain %q", got)
		}
	})
}
