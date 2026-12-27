// Provides helper functions for writing error responses.

package handlers

import (
	"encoding/json/v2"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
	"github.com/maruel/mddb/backend/internal/server/errmap"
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

// navigationErrorParam carries the [dto.ErrorCode] of a failed browser
// navigation, such as an OAuth sign-in or an email verification link, to the
// page that reports it. frontend/src/hooks/useNavigationError.ts reads it.
const navigationErrorParam = "error"

// redirectError ends a browser navigation that failed with err at dest with
// the code of err in [navigationErrorParam], replacing an earlier one. A
// browser renders a JSON error body as raw text, so the app explains the code
// instead. The code is that of [errmap.Of] err; err itself only
// reaches the log, under msg.
func redirectError(w http.ResponseWriter, r *http.Request, dest *url.URL, msg string, err error) {
	code := errmap.Of(err).Code
	slog.WarnContext(r.Context(), msg, "err", err, "code", code, "rid", r.Header.Get("X-Request-ID"))
	q := dest.Query()
	q.Set(navigationErrorParam, string(code))
	dest.RawQuery = q.Encode()
	http.Redirect(w, r, dest.String(), http.StatusSeeOther) //nolint:gosec // G710: callers pass a constant path or a validated return path.
}

// WriteError writes err as the JSON error response to r that SDK clients
// decode and returns the status and code it wrote. The body is the
// [errmap.Of] err with the request ID of r, so the caller logs err with
// that ID as "rid". A 429 with retry_after_seconds also sets Retry-After.
func WriteError(w http.ResponseWriter, r *http.Request, err error) (int, dto.ErrorCode) {
	e := errmap.Of(err)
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
