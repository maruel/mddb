// Provides helper functions for writing error responses.

package handlers

import (
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// StorageError maps storage-owned admission failures to the API contract,
// including errors wrapped by handlers: workspace content and identity count
// quotas become 429 QUOTA_EXCEEDED, distinct from the 409 of a stale revision.
// Neither publishes the refused content or advances a revision. Other errors
// retain their meaning.
func StorageError(err error) error {
	if quota, ok := errors.AsType[*content.QuotaError](err); ok {
		return dto.QuotaExceeded(quota.Resource, quota.Limit)
	}
	if quota, ok := errors.AsType[*identity.QuotaError](err); ok {
		return dto.QuotaExceeded(string(quota.Resource), int64(quota.Limit))
	}
	return err
}

// writeErrorResponse writes err as a JSON error response. An error that is not
// an *apidto.Error is a 500 INTERNAL_ERROR whose text stays out of the body.
// Use this in raw http.HandlerFunc handlers that don't use server.Wrap.
func writeErrorResponse(w http.ResponseWriter, err error) {
	e, ok := errors.AsType[*dto.Error](StorageError(err))
	if !ok {
		e = dto.Internal("internal error")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.Status)
	if err := json.MarshalWrite(w, e.Response()); err != nil {
		slog.Error("Failed to encode error response", "error", err)
	}
}
