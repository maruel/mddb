// Defines workspace quota refusals and the content that usage scans count.

package content

import (
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/maruel/mddb/backend/internal/storage"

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
	info, err := os.Stat(name)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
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
