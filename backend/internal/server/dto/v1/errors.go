// Defines structured error types and codes for the API.

// Package dto defines API request/response types and error handling.
//
// This package contains all types used for HTTP API communication:
//   - Request types with path/query/json struct tags for parameter binding
//   - Response types with string IDs for JSON serialization
//   - Error codes and constructors of the errors handlers return
//   - API-specific types (Property, UserRole, NodeType, Settings, etc.)
//
// Error handling follows a structured pattern:
//   - ErrorCode provides machine-readable error classification
//   - Error carries the HTTP status, code, message, details, and cause;
//     ErrorResponse is its JSON body
//   - Constructor functions (NotFound, BadRequest, etc.) create common errors
package dto

import (
	"fmt"
	"net/http"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/ksid"
)

// ErrorCode defines specific error types for the API.
type ErrorCode string

// Error is an mddb API error.
type Error = apidto.Error[ErrorCode]

// ErrorResponse is the JSON body of an mddb error response.
type ErrorResponse = apidto.ErrorResponse[ErrorCode]

const (
	// ErrorCodeBadRequest is returned when input data fails validation.
	ErrorCodeBadRequest ErrorCode = "BAD_REQUEST"
	// ErrorCodeMissingField is returned when a required field is missing.
	ErrorCodeMissingField ErrorCode = "MISSING_FIELD"
	// ErrorCodeInvalidFormat is returned when a field has an invalid format.
	ErrorCodeInvalidFormat ErrorCode = "INVALID_FORMAT"

	// ErrorCodeNotFound is returned when a resource is not found.
	ErrorCodeNotFound ErrorCode = "NOT_FOUND"
	// ErrorCodeNodeNotFound is returned when a node is not found.
	ErrorCodeNodeNotFound ErrorCode = "NODE_NOT_FOUND"
	// ErrorCodeTableNotFound is returned when a table is not found.
	ErrorCodeTableNotFound ErrorCode = "TABLE_NOT_FOUND"

	// ErrorCodeFileNotFound is returned when a file is not found.
	ErrorCodeFileNotFound ErrorCode = "FILE_NOT_FOUND"
	// ErrorCodeStorageError is returned when a storage operation fails.
	ErrorCodeStorageError ErrorCode = "STORAGE_ERROR"

	// ErrorCodeInternal is returned when an unexpected server error occurs.
	ErrorCodeInternal ErrorCode = "INTERNAL_ERROR"
	// ErrorCodeNotImplemented is returned when a feature is not implemented.
	ErrorCodeNotImplemented ErrorCode = "NOT_IMPLEMENTED"
	// ErrorCodeConflict is returned when there is a resource conflict.
	ErrorCodeConflict ErrorCode = "CONFLICT"
	// ErrorCodeUnauthorized is returned when authentication is missing or invalid.
	ErrorCodeUnauthorized ErrorCode = "UNAUTHORIZED"
	// ErrorCodeForbidden is returned when a user has insufficient permissions.
	ErrorCodeForbidden ErrorCode = "FORBIDDEN"

	// ErrorCodeInvalidProvider is returned when an OAuth provider is unknown.
	ErrorCodeInvalidProvider ErrorCode = "INVALID_PROVIDER"
	// ErrorCodeOAuthError is returned when an OAuth operation fails.
	ErrorCodeOAuthError ErrorCode = "OAUTH_ERROR"
	// ErrorCodeExpired is returned when a resource has expired.
	ErrorCodeExpired ErrorCode = "EXPIRED"
	// ErrorCodeRateLimited is returned when rate limit is exceeded.
	ErrorCodeRateLimited ErrorCode = "RATE_LIMITED"

	// ErrorCodeCannotUnlinkOnlyAuth is returned when trying to unlink the only authentication method.
	ErrorCodeCannotUnlinkOnlyAuth ErrorCode = "CANNOT_UNLINK_ONLY_AUTH"
	// ErrorCodeProviderAlreadyLinked is returned when trying to link an already linked provider.
	ErrorCodeProviderAlreadyLinked ErrorCode = "PROVIDER_ALREADY_LINKED"
	// ErrorCodeProviderNotLinked is returned when trying to unlink a provider that is not linked.
	ErrorCodeProviderNotLinked ErrorCode = "PROVIDER_NOT_LINKED"
	// ErrorCodeEmailInUse is returned when an email is already in use by another account.
	ErrorCodeEmailInUse ErrorCode = "EMAIL_IN_USE"
	// ErrorCodeEmailNotVerified is returned when independent proof of email
	// ownership is missing for an invitation or account link.
	ErrorCodeEmailNotVerified ErrorCode = "EMAIL_NOT_VERIFIED"

	// ErrorCodeQuotaExceeded is returned when a server-wide quota is exceeded.
	ErrorCodeQuotaExceeded ErrorCode = "QUOTA_EXCEEDED"
	// ErrorCodePayloadTooLarge is returned when the request body exceeds the size limit.
	ErrorCodePayloadTooLarge ErrorCode = "PAYLOAD_TOO_LARGE"
	// ErrorCodeRemoteFailed is returned when a Git remote refuses a sync or
	// cannot be reached.
	ErrorCodeRemoteFailed ErrorCode = "REMOTE_FAILED"
	// ErrorCodeUnsupportedContent is returned when fetched content holds an
	// entry that a workspace cannot store, such as a symbolic link.
	ErrorCodeUnsupportedContent ErrorCode = "UNSUPPORTED_CONTENT"
)

// NotFound creates a 404 Not Found error.
func NotFound(resource string) *Error {
	// TODO: some callers pass a full message, which yields "... not found not
	// found": handlers/notifications.go (notification, subscription) and
	// handlers/users.go (membership). Pass the resource name only, as DeleteNode
	// and GetNodeVersion pass "node".
	return &Error{Status: http.StatusNotFound, Code: ErrorCodeNotFound, Message: resource + " not found"}
}

// BadRequest creates a 400 Bad Request error.
func BadRequest(message string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: ErrorCodeBadRequest, Message: message}
}

// MissingField creates a 400 Bad Request error for a missing field.
func MissingField(fieldName string) *Error {
	return &Error{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeMissingField,
		Message: "Missing required field: " + fieldName,
		Details: map[string]any{"field": fieldName},
	}
}

// InvalidField creates a 400 Bad Request error for an invalid field value.
func InvalidField(fieldName, reason string) *Error {
	return &Error{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeInvalidFormat,
		Message: fieldName + ": " + reason,
		Details: map[string]any{"field": fieldName},
	}
}

// Internal returns a 500 Internal Server Error.
func Internal(message string) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: ErrorCodeInternal, Message: message}
}

// InternalWithError creates a 500 error caused by err.
func InternalWithError(message string, err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: ErrorCodeInternal, Message: message, Cause: err}
}

// InvalidProvider creates a 404 error for unknown OAuth providers.
func InvalidProvider() *Error {
	return &Error{Status: http.StatusNotFound, Code: ErrorCodeInvalidProvider, Message: "unknown provider"}
}

// OAuthError creates a 500 error for a failed OAuth operation, caused by the
// optional cause.
func OAuthError(operation string, cause error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: ErrorCodeOAuthError, Message: operation, Cause: cause}
}

// Expired creates a 400 error for expired resources.
func Expired(resource string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: ErrorCodeExpired, Message: resource + " expired"}
}

// RateLimited creates a 429 error for rate limit violations.
func RateLimited(retryAfterSeconds int) *Error {
	return &Error{
		Status:  http.StatusTooManyRequests,
		Code:    ErrorCodeRateLimited,
		Message: fmt.Sprintf("Too many requests. Please retry after %d seconds.", retryAfterSeconds),
		Details: map[string]any{"retry_after_seconds": retryAfterSeconds},
	}
}

// CannotUnlinkOnlyAuth creates a 400 error when trying to unlink the only auth method.
func CannotUnlinkOnlyAuth() *Error {
	return &Error{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeCannotUnlinkOnlyAuth,
		Message: "Cannot unlink the only authentication method. Add a password or link another provider first.",
	}
}

// ProviderAlreadyLinked creates a 409 error when provider is already linked.
func ProviderAlreadyLinked(provider OAuthProvider) *Error {
	return &Error{Status: http.StatusConflict, Code: ErrorCodeProviderAlreadyLinked, Message: string(provider) + " is already linked to your account"}
}

// ProviderNotLinked creates a 404 error when provider is not linked.
func ProviderNotLinked(provider OAuthProvider) *Error {
	return &Error{Status: http.StatusNotFound, Code: ErrorCodeProviderNotLinked, Message: string(provider) + " is not linked to your account"}
}

// EmailInUse creates a 409 error when email is already in use.
func EmailInUse() *Error {
	return &Error{Status: http.StatusConflict, Code: ErrorCodeEmailInUse, Message: "This email address is already in use by another account"}
}

// EmailNotVerified creates a 403 error for an OAuth login that has no linked
// account and no provider-verified email.
func EmailNotVerified() *Error {
	return &Error{
		Status:  http.StatusForbidden,
		Code:    ErrorCodeEmailNotVerified,
		Message: "The provider did not verify your email address. Sign in another way, then link this provider in your profile settings",
	}
}

// QuotaExceeded creates a 429 error for server-wide quota violations. Unlike RateLimited, it
// carries no Retry-After: a retry fails until usage drops or an administrator raises the quota.
func QuotaExceeded(resource string, limit int64) *Error {
	return &Error{
		Status:  http.StatusTooManyRequests,
		Code:    ErrorCodeQuotaExceeded,
		Message: fmt.Sprintf("Quota exceeded: maximum %d %s allowed", limit, resource),
		Details: map[string]any{"resource": resource, "limit": limit},
	}
}

// ConflictPage names a page or table whose files a pull left in conflict.
type ConflictPage struct {
	ID    ksid.ID `json:"id"`
	Title string  `json:"title"`
}

// MergeConflict creates a 409 error for a pull whose changes conflict with
// the workspace's in pages and in files that belong to no page, caused by
// err.
func MergeConflict(pages []ConflictPage, files []string, err error) *Error {
	return &Error{
		Status:  http.StatusConflict,
		Code:    ErrorCodeConflict,
		Message: "merge conflict",
		Details: map[string]any{"pages": pages, "files": files},
		Cause:   err,
	}
}

// RemoteFailed creates a 502 error for a Git remote that refused an exchange
// or could not be reached, caused by err.
func RemoteFailed(err error) *Error {
	return &Error{Status: http.StatusBadGateway, Code: ErrorCodeRemoteFailed, Message: "Git remote failed", Cause: err}
}

// UnsupportedContent creates a 422 error for fetched content whose entry at
// path a workspace cannot store.
func UnsupportedContent(path string) *Error {
	return &Error{
		Status:  http.StatusUnprocessableEntity,
		Code:    ErrorCodeUnsupportedContent,
		Message: "unsupported entry: " + path,
		Details: map[string]any{"path": path},
	}
}

// PayloadTooLarge creates a 413 error for oversized request bodies.
func PayloadTooLarge(maxBytes int64) *Error {
	return &Error{
		Status:  http.StatusRequestEntityTooLarge,
		Code:    ErrorCodePayloadTooLarge,
		Message: fmt.Sprintf("File too large: maximum %s allowed", humanBytes(maxBytes)),
		Details: map[string]any{"max_bytes": maxBytes},
	}
}

// Forbidden returns a 403 Forbidden error.
func Forbidden(message string) *Error {
	return &Error{Status: http.StatusForbidden, Code: ErrorCodeForbidden, Message: message}
}

// Unauthorized returns a 401 Unauthorized error.
func Unauthorized() *Error {
	return &Error{Status: http.StatusUnauthorized, Code: ErrorCodeUnauthorized, Message: "Unauthorized"}
}

// humanBytes formats a byte count as a human-readable string (e.g. "10 MB", "512 KB").
func humanBytes(b int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%.0f GB", float64(b)/gb)
	case b >= mb:
		return fmt.Sprintf("%.0f MB", float64(b)/mb)
	case b >= kb:
		return fmt.Sprintf("%.0f KB", float64(b)/kb)
	default:
		return fmt.Sprintf("%d bytes", b)
	}
}
