// Provides helper functions for writing error responses.

package handlers

import (
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/storage/content"
	"github.com/maruel/mddb/backend/internal/storage/identity"
)

// NegotiateContent checks a route's request and success media types and writes
// the usual JSON error when the client cannot use them.
func NegotiateContent(w http.ResponseWriter, r *http.Request, requestTypes, responseTypes []string) bool {
	_, _, status := apidto.Negotiate(w.Header(), r, requestTypes, responseTypes)
	switch status {
	case http.StatusUnsupportedMediaType:
		WriteError(w, r, &dto.Error{Status: status, Code: dto.ErrorCodeInvalidFormat, Message: "request body must use " + requestTypes[0]})
		return false
	case http.StatusNotAcceptable:
		WriteError(w, r, &dto.Error{Status: status, Code: dto.ErrorCodeBadRequest, Message: "no acceptable response media type; this route serves " + responseTypes[0]})
		return false
	default:
		return true
	}
}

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

// ClientError returns the *[dto.Error] that reports err to a client: the one
// that err, after StorageError, wraps or is, or else a 500 INTERNAL_ERROR with
// the message "internal error". Its Message holds neither the wrapping context
// nor the cause of err; the caller logs err for that.
func ClientError(err error) *dto.Error {
	if e, ok := errors.AsType[*dto.Error](StorageError(err)); ok {
		return e
	}
	return dto.Internal("internal error")
}

// WriteError writes err as the JSON error response to r that SDK clients
// decode and returns the status and code it wrote. The body is the
// ClientError of err with the request ID of r, so the caller logs err with
// that ID as "rid". A 429 with retry_after_seconds also sets Retry-After.
func WriteError(w http.ResponseWriter, r *http.Request, err error) (int, dto.ErrorCode) {
	e := ClientError(err)
	body := e.Response(r.Header.Get("X-Request-ID"))
	w.Header().Set("Content-Type", "application/json")
	if seconds, ok := body.Details["retry_after_seconds"].(int); ok && e.Status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
	}
	w.WriteHeader(e.Status)
	if err := json.MarshalWrite(w, body); err != nil {
		slog.ErrorContext(r.Context(), "Failed to encode error response", "err", err, "rid", body.Error.RequestID)
	}
	return e.Status, e.Code
}
