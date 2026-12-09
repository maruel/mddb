// Tests request body decoding errors and benchmarks the body limit for read-only multipart transports.

package server

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maruel/mddb/backend/internal/server/dto/v1"
)

func TestReadAndDecodeBody(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, body := range map[string]string{"malformed JSON": "{", "unknown field": `{"email":"a@example.com","password":"x","extra":1}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+"/api/v1/auth/login", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := e.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := errors.Join(err, resp.Body.Close()); err != nil {
				t.Fatal(err)
			}
			wantErrorResponse(t, resp.StatusCode, data, http.StatusBadRequest, dto.ErrorCodeInvalidFormat)
		})
	}
}

// TestErrorRequestID checks that an error response carries the request ID that
// the router echoes: the client's when valid, else one the server generated.
func TestErrorRequestID(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, sent := range map[string]string{"client": "client-id_1", "invalid": "not a token", "missing": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+"/api/v1/auth/login", strings.NewReader("{"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if sent != "" {
				req.Header.Set("X-Request-ID", sent)
			}
			resp, err := e.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := errors.Join(err, resp.Body.Close()); err != nil {
				t.Fatal(err)
			}
			var got dto.ErrorResponse
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			echoed := resp.Header.Get("X-Request-ID")
			if echoed == "" || got.Error.RequestID != echoed || (name == "client") != (echoed == sent) {
				t.Fatalf("sent %q, echoed %q, body %s", sent, echoed, data)
			}
		})
	}
}

// TestAPICatchAll checks that an unmatched API path or method gets a JSON 404
// with the request ID instead of the SPA or a plain-text 405.
func TestAPICatchAll(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, tc := range map[string]struct{ method, path string }{
		"unknown path":   {http.MethodGet, "/api/v1/nonexistent/route"},
		"unknown method": {http.MethodGet, "/api/v1/auth/login"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), tc.method, e.server.URL+tc.path, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := e.server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err := errors.Join(err, resp.Body.Close()); err != nil {
				t.Fatal(err)
			}
			wantErrorResponse(t, resp.StatusCode, data, http.StatusNotFound, dto.ErrorCodeNotFound)
			var got dto.ErrorResponse
			if err := json.Unmarshal(data, &got); err != nil || got.Error.RequestID == "" || got.Error.RequestID != resp.Header.Get("X-Request-ID") {
				t.Fatalf("body %s, header %q", data, resp.Header.Get("X-Request-ID"))
			}
		})
	}
}

// wantErrorResponse checks a response's status and decoded error code.
func wantErrorResponse(t *testing.T, gotStatus int, body []byte, status int, code dto.ErrorCode) {
	var got dto.ErrorResponse
	if err := json.Unmarshal(body, &got); err != nil || gotStatus != status || got.Error.Code != code {
		t.Fatalf("got %d %s (%v), want %d %q", gotStatus, body, err, status, code)
	}
}

func BenchmarkReadOnlyMultipartBodyLimit(b *testing.B) {
	body := bytes.Repeat([]byte("x"), 1024)
	for _, tc := range []struct {
		name    string
		bounded bool
	}{
		{name: "unbounded"},
		{name: "bounded", bounded: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			w := httptest.NewRecorder()
			for b.Loop() {
				r := io.NopCloser(bytes.NewReader(body))
				if tc.bounded {
					r = http.MaxBytesReader(w, r, 10*1024*1024)
				}
				if _, err := io.Copy(io.Discard, r); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
