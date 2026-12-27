// Maps the typed failures of storage and Git to the API errors that report them.

// Package errmap turns an error into the *[dto.Error] that reports it, so that
// an HTTP response and a stored sync failure explain the same failure with
// the same code and details.
package errmap

import (
	"errors"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/git"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// Of returns the *[dto.Error] that reports err to a client. A typed storage or
// Git failure that err wraps maps to its own code: workspace content and
// identity count quotas to 429 QUOTA_EXCEEDED, distinct from the 409 of a
// stale revision; a merge conflict to 409 CONFLICT with its pages and files; a refused
// link or submodule to 422 UNSUPPORTED_CONTENT; a failed exchange with a Git
// remote to 502 REMOTE_FAILED. Otherwise it is the *[dto.Error] that err wraps
// or is, or else a 500 INTERNAL_ERROR with the message "internal error". Its
// Message holds neither the wrapping context nor the cause of err; the caller
// logs err for that.
func Of(err error) *dto.Error {
	if quota, ok := errors.AsType[*content.QuotaError](err); ok {
		return dto.QuotaExceeded(quota.Resource, quota.Limit)
	}
	if quota, ok := errors.AsType[*identity.QuotaError](err); ok {
		return dto.QuotaExceeded(string(quota.Resource), int64(quota.Limit))
	}
	if conflict, ok := errors.AsType[*content.ConflictError](err); ok {
		pages := make([]dto.ConflictPage, len(conflict.Nodes))
		for i, n := range conflict.Nodes {
			pages[i] = dto.ConflictPage{ID: n.ID, Title: n.Title}
		}
		return dto.MergeConflict(pages, conflict.Files, err)
	}
	if entry, ok := errors.AsType[*git.UnsupportedEntryError](err); ok {
		return dto.UnsupportedContent(entry.Path)
	}
	if _, ok := errors.AsType[*git.RemoteError](err); ok {
		return dto.RemoteFailed(err)
	}
	if e, ok := errors.AsType[*dto.Error](err); ok {
		return e
	}
	return dto.Internal("internal error")
}
