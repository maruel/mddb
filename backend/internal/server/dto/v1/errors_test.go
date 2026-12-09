// Tests for DTO error constructors.

package dto

import (
	"errors"
	"net/http"
	"testing"
)

func TestErrorConstructors(t *testing.T) {
	t.Parallel()

	t.Run("NotFound", func(t *testing.T) {
		t.Parallel()

		err := NotFound("page")
		if err.Status != http.StatusNotFound {
			t.Errorf("Expected status code %d, got %d", http.StatusNotFound, err.Status)
		}
		if err.Code != ErrorCodeNotFound {
			t.Errorf("Expected code %s, got %s", ErrorCodeNotFound, err.Code)
		}
		if err.Error() != "page not found" {
			t.Errorf("Expected message 'page not found', got '%s'", err.Error())
		}
	})
	t.Run("BadRequest", func(t *testing.T) {
		t.Parallel()

		err := BadRequest("invalid input")
		if err.Status != http.StatusBadRequest {
			t.Errorf("Expected status code %d, got %d", http.StatusBadRequest, err.Status)
		}
		if err.Code != ErrorCodeBadRequest {
			t.Errorf("Expected code %s, got %s", ErrorCodeBadRequest, err.Code)
		}
		if err.Error() != "invalid input" {
			t.Errorf("Expected message 'invalid input', got '%s'", err.Error())
		}
	})
	t.Run("MissingField", func(t *testing.T) {
		t.Parallel()

		err := MissingField("email")
		if err.Status != http.StatusBadRequest {
			t.Errorf("Expected status code %d, got %d", http.StatusBadRequest, err.Status)
		}
		if err.Code != ErrorCodeMissingField {
			t.Errorf("Expected code %s, got %s", ErrorCodeMissingField, err.Code)
		}
		if err.Error() != "Missing required field: email" {
			t.Errorf("Expected message 'Missing required field: email', got '%s'", err.Error())
		}
	})
	t.Run("EmailNotVerified", func(t *testing.T) {
		t.Parallel()

		err := EmailNotVerified()
		if err.Status != http.StatusForbidden {
			t.Errorf("Expected status code %d, got %d", http.StatusForbidden, err.Status)
		}
		if err.Code != ErrorCodeEmailNotVerified {
			t.Errorf("Expected code %s, got %s", ErrorCodeEmailNotVerified, err.Code)
		}
	})
	t.Run("Forbidden", func(t *testing.T) {
		t.Parallel()

		err := Forbidden("access denied")
		if err.Status != http.StatusForbidden {
			t.Errorf("Expected status code %d, got %d", http.StatusForbidden, err.Status)
		}
		if err.Code != ErrorCodeForbidden {
			t.Errorf("Expected code %s, got %s", ErrorCodeForbidden, err.Code)
		}
	})
	t.Run("Unauthorized", func(t *testing.T) {
		t.Parallel()

		err := Unauthorized()
		if err.Status != http.StatusUnauthorized {
			t.Errorf("Expected status code %d, got %d", http.StatusUnauthorized, err.Status)
		}
		if err.Code != ErrorCodeUnauthorized {
			t.Errorf("Expected code %s, got %s", ErrorCodeUnauthorized, err.Code)
		}
	})
	t.Run("Internal", func(t *testing.T) {
		t.Parallel()

		err := Internal("server error")
		if err.Status != http.StatusInternalServerError {
			t.Errorf("Expected status code %d, got %d", http.StatusInternalServerError, err.Status)
		}
		if err.Code != ErrorCodeInternal {
			t.Errorf("Expected code %s, got %s", ErrorCodeInternal, err.Code)
		}
	})
	t.Run("InternalWithError", func(t *testing.T) {
		t.Parallel()

		origErr := errors.New("database connection failed")
		err := InternalWithError("failed to fetch data", origErr)
		if err.Status != http.StatusInternalServerError {
			t.Errorf("Expected status code %d, got %d", http.StatusInternalServerError, err.Status)
		}
		if !errors.Is(err, origErr) {
			t.Error("Expected InternalWithError to wrap the original error")
		}
	})
	t.Run("InvalidProvider", func(t *testing.T) {
		t.Parallel()

		err := InvalidProvider()
		if err.Status != http.StatusNotFound {
			t.Errorf("Expected status code %d, got %d", http.StatusNotFound, err.Status)
		}
		if err.Code != ErrorCodeInvalidProvider {
			t.Errorf("Expected code %s, got %s", ErrorCodeInvalidProvider, err.Code)
		}
	})
	t.Run("OAuthError", func(t *testing.T) {
		t.Parallel()

		err := OAuthError("token exchange failed", nil)
		if err.Status != http.StatusInternalServerError {
			t.Errorf("Expected status code %d, got %d", http.StatusInternalServerError, err.Status)
		}
		if err.Code != ErrorCodeOAuthError {
			t.Errorf("Expected code %s, got %s", ErrorCodeOAuthError, err.Code)
		}
	})
	t.Run("Expired", func(t *testing.T) {
		t.Parallel()

		err := Expired("invitation")
		if err.Status != http.StatusBadRequest {
			t.Errorf("Expected status code %d, got %d", http.StatusBadRequest, err.Status)
		}
		if err.Code != ErrorCodeExpired {
			t.Errorf("Expected code %s, got %s", ErrorCodeExpired, err.Code)
		}
		if err.Error() != "invitation expired" {
			t.Errorf("Expected message 'invitation expired', got '%s'", err.Error())
		}
	})
}
