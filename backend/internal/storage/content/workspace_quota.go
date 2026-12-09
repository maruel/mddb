// Defines workspace quota refusals, hosted-import node units, and the content that usage scans count.

package content

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/maruel/mddb/backend/internal/storage"
	contentv1 "github.com/maruel/mddb/backend/internal/storage/content/data/v1"

	"github.com/maruel/ksid"
)

// QuotaScope is the owner of a ceiling: one workspace, or a pool of them.
type QuotaScope string

// Quota scopes.
const (
	QuotaScopeOrganization QuotaScope = "organization"
	QuotaScopeServer       QuotaScope = "server"
	QuotaScopeWorkspace    QuotaScope = "workspace"
)

// QuotaError identifies the ceiling that rejected new growth: a workspace
// ceiling, or the storage its organization or the server pools.
// Existing over-limit resources may stay equal or shrink; other growth still
// needs to fit every applicable ceiling. Administrators use the same checks.
type QuotaError struct {
	Scope    QuotaScope
	Resource string
	Limit    int64
}

// Error identifies the rejected resource and ceiling.
func (e *QuotaError) Error() string {
	if e.Scope != QuotaScopeWorkspace {
		return fmt.Sprintf("%s quota exceeded (limit %d)", e.Resource, e.Limit)
	}
	return fmt.Sprintf("workspace %s quota exceeded (limit %d)", e.Resource, e.Limit)
}

// Unwrap preserves quota sentinel matching for storage callers.
func (e *QuotaError) Unwrap() error { return errQuotaExceeded }

// ImportedNode is one hosted-import node in the importer's saved-file format;
// [WorkspaceFileStore.ImportNode] defines its admission. A nil Page, Metadata,
// or Table leaves that file unchanged.
type ImportedNode struct {
	ID ksid.ID
	// New reports that the importer minted ID during this import, so no node
	// had it before: ImportNode places the unit at the workspace root without
	// searching the workspace for an existing node. Callers must leave it
	// false for an ID that may already exist.
	New bool
	// Page is the complete index.md.
	Page []byte
	// Metadata is the complete metadata.json.
	Metadata []byte
	// Table replaces data.jsonl.
	Table *ImportedTable
	// Assets are the node's downloaded files.
	Assets []*ImportedAsset
}

// ImportedAsset is one downloaded file staged for its node.
type ImportedAsset struct {
	Name string
	File *storage.StagedFile
}

// ImportedTable is the complete data.jsonl content of an imported node.
type ImportedTable struct {
	// Properties is the JSON array of columns stored in the JSONL header; nil
	// omits it.
	Properties jsontext.Value
	Records    []*contentv1.DataRecord
}

type workspaceUsage struct {
	pages, tables int
	bytes         int64
}

func quotaGrowth(resource string, before, after, limit int64) error {
	if after > before && after > limit {
		return &QuotaError{Scope: QuotaScopeWorkspace, Resource: resource, Limit: limit}
	}
	return nil
}

func fileBytes(name string) (int64, error) {
	size, _, err := storedFile(name)
	return size, err
}

// storedFile observes a saved file's exact size; a missing file stores
// nothing.
func storedFile(name string) (size int64, exists bool, err error) {
	info, err := os.Stat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return info.Size(), true, nil
}

// countColumns counts the columns of a JSONL header's properties array.
func countColumns(props jsontext.Value) (int, error) {
	if len(props) == 0 {
		return 0, nil
	}
	var columns []jsontext.Value
	if err := json.Unmarshal(props, &columns); err != nil {
		return 0, fmt.Errorf("decode table properties: %w", err)
	}
	return len(columns), nil
}

// usageSkips reports whether usage accounting skips the entry at rel, a
// slash-separated path below the workspace root, and everything beneath a
// skipped directory: anything at the root but node directories, Git metadata,
// and private staging.
func usageSkips(rel string, dir bool) bool {
	name := path.Base(rel)
	if path.Dir(rel) == "." {
		if _, err := ksid.Parse(name); err != nil || !dir {
			return true
		}
	}
	return name == ".git" || strings.HasPrefix(name, storage.AtomicFilePrefix) || strings.HasPrefix(name, ".jsonldb-") || (name == "tmp" && strings.HasSuffix(path.Dir(rel), ".blobs"))
}

// nodeFile returns the base name of rel when it is a node's index.md,
// metadata.json or data.jsonl, directly inside a node directory, else "".
func nodeFile(rel string) string {
	name := path.Base(rel)
	if name != "index.md" && name != "metadata.json" && name != "data.jsonl" {
		return ""
	}
	if _, err := ksid.Parse(path.Base(path.Dir(rel))); err != nil {
		return ""
	}
	return name
}
