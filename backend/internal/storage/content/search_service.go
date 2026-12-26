// Implements full-text search across content nodes.

package content

import (
	"context"
	"errors"

	"github.com/maruel/ksid"
)

// SearchService handles full-text search across nodes.
type SearchService struct {
	fileStore *FileStoreService
}

// NewSearchService creates a new search service.
func NewSearchService(fileStore *FileStoreService) *SearchService {
	return &SearchService{
		fileStore: fileStore,
	}
}

// Search performs a full-text search across all nodes.
func (s *SearchService) Search(ctx context.Context, orgID ksid.ID, opts SearchOptions) ([]SearchResult, error) {
	// TODO: Search is unimplemented and always fails, so POST
	// /api/mddb/v1/workspaces/{wsID}/search answers 500 (handlers/search.go). The
	// parameter is named orgID, but SearchHandler passes the path's workspace ID.
	// Rename it to wsID, open that workspace through
	// [FileStoreService.GetWorkspaceStore], and match titles, page bodies and record
	// fields as SearchOptions selects, bounded by opts.Limit.
	_ = ctx
	_ = orgID
	_ = opts
	return nil, errors.New("search not implemented")
}
