// Provides helper functions for writing error responses.

package handlers

import (
	"encoding/json"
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
		return dto.QuotaExceededInt64(quota.Resource, quota.Limit)
	}
	if quota, ok := errors.AsType[*identity.QuotaError](err); ok {
		return dto.QuotaExceeded(string(quota.Resource), quota.Limit)
	}
	return err
}

// writeErrorResponse writes an APIError as a JSON response.
// Use this in raw http.HandlerFunc handlers that don't use server.Wrap.
func writeErrorResponse(w http.ResponseWriter, err error) {
	err = StorageError(err)
	statusCode := http.StatusInternalServerError
	errorCode := dto.ErrorCodeInternal
	message := "internal error"
	var details map[string]any

	var ewsErr dto.ErrorWithStatus
	if errors.As(err, &ewsErr) {
		statusCode = ewsErr.StatusCode()
		errorCode = ewsErr.Code()
		message = ewsErr.Error()
		details = ewsErr.Details()
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)

	response := dto.ErrorResponse{
		Error: dto.ErrorDetails{
			Code:    errorCode,
			Message: message,
		},
		Details: details,
	}

	if err := json.NewEncoder(w).Encode(response); err != nil {
		slog.Error("Failed to encode error response", "error", err)
	}
}
