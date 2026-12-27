// Tests that each typed storage and Git failure maps to its API error.

package errmap

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

func TestOf(t *testing.T) {
	t.Parallel()
	cause := errors.New("exit status 128: fatal: repository not found")
	for _, tc := range []struct {
		name    string
		err     error
		status  int
		code    dto.ErrorCode
		details string
	}{
		{"workspace quota", fmt.Errorf("pull: %w", &content.QuotaError{Resource: "storage bytes", Limit: 9}), http.StatusTooManyRequests, dto.ErrorCodeQuotaExceeded, "map[limit:9 resource:storage bytes]"},
		{"identity quota", &identity.QuotaError{Resource: "users", Limit: 3}, http.StatusTooManyRequests, dto.ErrorCodeQuotaExceeded, "map[limit:3 resource:users]"},
		{"quota inside an API error", dto.InternalWithError("user_creation", &identity.QuotaError{Resource: "users", Limit: 3}), http.StatusTooManyRequests, dto.ErrorCodeQuotaExceeded, "map[limit:3 resource:users]"},
		{"merge conflict of pages", &content.ConflictError{Nodes: []content.ConflictNode{{ID: 7, Title: "Plan"}}, Files: []string{"README.md"}, Err: &git.ConflictError{Err: cause}}, http.StatusConflict, dto.ErrorCodeConflict, fmt.Sprint(map[string]any{"files": []string{"README.md"}, "pages": []dto.ConflictPage{{ID: 7, Title: "Plan"}}})},
		{"link or submodule", &git.UnsupportedEntryError{Ref: "origin/main", Path: "a/link"}, http.StatusUnprocessableEntity, dto.ErrorCodeUnsupportedContent, "map[path:a/link]"},
		{"remote", fmt.Errorf("fetch failed: %w", &git.RemoteError{Op: "fetch", Err: cause}), http.StatusBadGateway, dto.ErrorCodeRemoteFailed, "map[]"},
		{"API error", fmt.Errorf("wrapped: %w", dto.NotFound("page")), http.StatusNotFound, dto.ErrorCodeNotFound, "map[]"},
		{"other", cause, http.StatusInternalServerError, dto.ErrorCodeInternal, "map[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Of(tc.err)
			if got.Status != tc.status || got.Code != tc.code || fmt.Sprint(got.Details) != tc.details {
				t.Fatalf("Of() = %d %s %v, want %d %s %s", got.Status, got.Code, got.Details, tc.status, tc.code, tc.details)
			}
		})
	}
}
