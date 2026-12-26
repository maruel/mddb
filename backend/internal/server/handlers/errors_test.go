// Tests error responses, including storage refusals wrapped by callers.

package handlers

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/maruel/apisdkgen/apidto"
	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

func TestWriteError(t *testing.T) {
	t.Parallel()

	t.Run("dto.Error", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name           string
			err            error
			expectedStatus int
			expectedCode   dto.ErrorCode
			expectedMsg    string
		}{
			{
				name:           "not found error",
				err:            dto.NotFound("page"),
				expectedStatus: http.StatusNotFound,
				expectedCode:   dto.ErrorCodeNotFound,
				expectedMsg:    "page not found",
			},
			{
				name:           "bad request error",
				err:            dto.BadRequest("invalid input"),
				expectedStatus: http.StatusBadRequest,
				expectedCode:   dto.ErrorCodeBadRequest,
				expectedMsg:    "invalid input",
			},
			{
				name:           "unauthorized error",
				err:            dto.Unauthorized(),
				expectedStatus: http.StatusUnauthorized,
				expectedCode:   dto.ErrorCodeUnauthorized,
				expectedMsg:    "Unauthorized",
			},
			{
				name:           "forbidden error",
				err:            dto.Forbidden("access denied"),
				expectedStatus: http.StatusForbidden,
				expectedCode:   dto.ErrorCodeForbidden,
				expectedMsg:    "access denied",
			},
			{
				name:           "internal error",
				err:            dto.Internal("server error"),
				expectedStatus: http.StatusInternalServerError,
				expectedCode:   dto.ErrorCodeInternal,
				expectedMsg:    "server error",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()

				w := httptest.NewRecorder()
				WriteError(w, newErrorRequest(t, "rid-1"), tt.err)

				if w.Code != tt.expectedStatus {
					t.Errorf("status code = %d, want %d", w.Code, tt.expectedStatus)
				}

				if contentType := w.Header().Get("Content-Type"); contentType != "application/json" {
					t.Errorf("Content-Type = %q, want %q", contentType, "application/json")
				}

				var resp dto.ErrorResponse
				if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
					t.Fatalf("failed to unmarshal response: %v", err)
				}

				if resp.Error.Code != tt.expectedCode {
					t.Errorf("error code = %q, want %q", resp.Error.Code, tt.expectedCode)
				}
				if resp.Error.Message != tt.expectedMsg {
					t.Errorf("error message = %q, want %q", resp.Error.Message, tt.expectedMsg)
				}
				if resp.Error.RequestID != "rid-1" {
					t.Errorf("request ID = %q, want %q", resp.Error.RequestID, "rid-1")
				}
			})
		}
	})

	t.Run("GenericError", func(t *testing.T) {
		t.Parallel()

		w := httptest.NewRecorder()
		err := errors.New("some random error")
		WriteError(w, newErrorRequest(t, "rid-2"), err)

		if w.Code != http.StatusInternalServerError {
			t.Errorf("status code = %d, want %d", w.Code, http.StatusInternalServerError)
		}

		var resp dto.ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to unmarshal response: %v", err)
		}

		if resp.Error.Code != dto.ErrorCodeInternal {
			t.Errorf("error code = %q, want %q", resp.Error.Code, dto.ErrorCodeInternal)
		}
		if resp.Error.Message != "internal error" {
			t.Errorf("error message = %q, want %q", resp.Error.Message, "internal error")
		}
	})

	t.Run("WrappedError", func(t *testing.T) {
		t.Parallel()

		// Neither the wrapping context nor the cause reaches the body.
		w := httptest.NewRecorder()
		WriteError(w, newErrorRequest(t, "rid-3"), fmt.Errorf("load page: %w", dto.InternalWithError("page unavailable", errors.New("/srv/data/secret.md: permission denied"))))
		var resp dto.ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		want := dto.ErrorResponse{Error: apidto.ErrorDetails[dto.ErrorCode]{Code: dto.ErrorCodeInternal, Message: "page unavailable", RequestID: "rid-3"}}
		if w.Code != http.StatusInternalServerError || !reflect.DeepEqual(resp, want) {
			t.Fatalf("status %d, body %+v; want 500 %+v", w.Code, resp, want)
		}
	})

	t.Run("RateLimited", func(t *testing.T) {
		t.Parallel()

		w := httptest.NewRecorder()
		WriteError(w, newErrorRequest(t, "rid-4"), dto.RateLimited(7))
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "7" {
			t.Fatalf("status %d, Retry-After %q; want 429 with 7", w.Code, w.Header().Get("Retry-After"))
		}
	})

	t.Run("WithDetails", func(t *testing.T) {
		t.Parallel()

		w := httptest.NewRecorder()
		err := dto.BadRequest("validation failed")
		err.Details = map[string]any{"field": "email", "reason": "invalid format"}
		WriteError(w, newErrorRequest(t, "rid-5"), err)

		var resp dto.ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to unmarshal response: %v", err)
		}

		if resp.Details == nil {
			t.Fatal("expected details to be non-nil")
		}
		if resp.Details["field"] != "email" {
			t.Errorf("details[field] = %v, want %q", resp.Details["field"], "email")
		}
		if resp.Details["reason"] != "invalid format" {
			t.Errorf("details[reason] = %v, want %q", resp.Details["reason"], "invalid format")
		}
	})
}

// newErrorRequest returns a request whose ID RequestIDHandler kept as id.
func newErrorRequest(t *testing.T, id string) *http.Request {
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/mddb/v1/test", http.NoBody)
	r.Header.Set("X-Request-ID", id)
	return r
}
