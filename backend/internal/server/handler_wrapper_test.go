// Tests request body decoding errors and benchmarks the body limit for read-only multipart transports.

package server

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+"/api/mddb/v1/auth/login", strings.NewReader(body))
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

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.server.URL+"/api/mddb/v1/auth/login", strings.NewReader("{"))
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

func TestHTTPMediaNegotiation(t *testing.T) {
	t.Parallel()

	f := newEventsFixture(t)
	workspace := "/api/mddb/v1/workspaces/" + f.ws2.String()
	create := workspace + "/nodes/0/page/create"
	const page = `{"title":"Rejected"}`
	cases := []struct {
		name, method, path, token, contentType, accept, body string
		status                                               int
		code                                                 dto.ErrorCode
	}{
		{"unsupported body", http.MethodPost, create, f.owner.token, "text/plain", "*/*", page, http.StatusUnsupportedMediaType, dto.ErrorCodeInvalidFormat},
		{"unacceptable success", http.MethodPost, create, f.owner.token, "application/json; charset=UTF-8", "application/json;q=0, */*;q=1", page, http.StatusNotAcceptable, dto.ErrorCodeBadRequest},
		{"authentication first", http.MethodPost, create, "", "text/plain", "text/plain", page, http.StatusUnauthorized, dto.ErrorCodeUnauthorized},
		{"workspace role first", http.MethodPost, create, f.b1.token, "text/plain", "text/plain", page, http.StatusForbidden, dto.ErrorCodeForbidden},
		{"unacceptable stream", http.MethodGet, workspace + "/events", f.owner.token, "", "application/json", "", http.StatusNotAcceptable, dto.ErrorCodeBadRequest},
		{"legacy health", http.MethodGet, "/api/mddb/v1/health", "", "text/plain", "", "", http.StatusOK, ""},
	}
	for _, tc := range cases {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, f.env.server.URL+tc.path, strings.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.contentType != "" {
			req.Header.Set("Content-Type", tc.contentType)
		}
		if tc.accept != "" {
			req.Header.Set("Accept", tc.accept)
		}
		req.Header.Set("X-Request-ID", "media-fixture")
		resp, err := f.env.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		if err := errors.Join(err, resp.Body.Close()); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != tc.status || resp.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("%s: status %d, headers %v, body %s", tc.name, resp.StatusCode, resp.Header, data)
		}
		vary := resp.Header.Values("Vary")
		if tc.status != http.StatusUnauthorized && tc.status != http.StatusForbidden &&
			(!slices.Contains(vary, "Accept") || !slices.Contains(vary, "Accept-Encoding") || !resp.Uncompressed) {
			t.Fatalf("%s: Vary = %v, decompressed = %v", tc.name, vary, resp.Uncompressed)
		}
		if tc.code != "" {
			wantErrorResponse(t, resp.StatusCode, data, tc.status, tc.code)
			var failure dto.ErrorResponse
			if err := json.Unmarshal(data, &failure); err != nil || failure.Error.RequestID != "media-fixture" || resp.Header.Get("X-Request-ID") != failure.Error.RequestID {
				t.Fatalf("%s: error body %s and request ID %q", tc.name, data, resp.Header.Get("X-Request-ID"))
			}
		}
	}
	var got dto.ListNodeChildrenResponse
	if status := f.env.doJSON(t, http.MethodGet, workspace+"/nodes/0/children", nil, &got, f.owner.token); status != http.StatusOK || len(got.Nodes) != 0 {
		t.Errorf("list after refusals: status %d, nodes %+v", status, got.Nodes)
	}
}

// TestAPICatchAll checks that an unmatched API path or method gets a JSON 404
// with the request ID instead of the SPA or a plain-text 405.
func TestAPICatchAll(t *testing.T) {
	t.Parallel()

	e := setupTestEnv(t)
	for name, tc := range map[string]struct{ method, path string }{
		"unknown path":   {http.MethodGet, "/api/mddb/v1/nonexistent/route"},
		"unknown method": {http.MethodGet, "/api/mddb/v1/auth/login"},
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
