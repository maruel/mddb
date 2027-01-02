// Tests cache headers and SPA fallback for precompressed embedded frontend assets.

package server

import (
	"bytes"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/andybalholm/brotli"
	"github.com/maruel/mddb/backend/frontend"
	"github.com/maruel/mddb/backend/internal/testlog"
)

func brotliCompress(t *testing.T, content string) []byte {
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	if _, err := w.Write([]byte(content)); err != nil {
		t.Fatalf("brotli write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("brotli close: %v", err)
	}
	return buf.Bytes()
}

// TestMIMETypes checks the types against a system that declares others, such as Windows, and that they cover the build.
func TestMIMETypes(t *testing.T) {
	t.Parallel()

	types := []struct {
		ext, want string
	}{
		{".aac", "audio/aac"},
		{".avif", "image/avif"},
		{".css", "text/css; charset=utf-8"},
		{".csv", "text/csv; charset=utf-8"},
		{".flac", "audio/flac"},
		{".gif", "image/gif"},
		{".html", "text/html; charset=utf-8"},
		{".jpeg", "image/jpeg"},
		{".jpg", "image/jpeg"},
		{".js", "text/javascript; charset=utf-8"},
		{".json", "application/json"},
		{".jsonl", "application/jsonl"},
		{".md", "text/markdown; charset=utf-8"},
		{".mp3", "audio/mpeg"},
		{".mp4", "video/mp4"},
		{".pdf", "application/pdf"},
		{".png", "image/png"},
		{".svg", "image/svg+xml"},
		{".txt", "text/plain; charset=utf-8"},
		{".wav", "audio/wav"},
		{".webm", "video/webm"},
		{".webp", "image/webp"},
	}
	for _, test := range types {
		if got := mime.TypeByExtension(test.ext); got != test.want {
			t.Errorf("%s has type %q, want %q", test.ext, got, test.want)
		}
	}
	err := fs.WalkDir(frontend.Files, ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			ext := path.Ext(strings.TrimSuffix(name, ".br"))
			if !slices.ContainsFunc(types, func(t struct{ ext, want string }) bool { return t.ext == ext }) {
				t.Errorf("init and this test lack the extension of %s", name)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSetCacheHeaders(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{name: "document", path: "/index.html", want: "no-cache"},
		{name: "hashed asset", path: "/assets/app-abc123.js", want: "public, max-age=31536000, immutable"},
		{name: "service worker", path: "/sw.js", want: "no-cache, no-store, must-revalidate"},
		{name: "web manifest", path: "/manifest.json", want: "public, max-age=3600"},
		{name: "icon", path: "/icon.svg", want: "public, max-age=3600"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			setCacheHeaders(rec, test.path)
			if got := rec.Header().Get("Cache-Control"); got != test.want {
				t.Fatalf("Cache-Control = %q, want %q", got, test.want)
			}
		})
	}
}

// TestStaticHandlerDocumentRevalidates guards that the document itself, including
// the SPA fallback for unknown routes, is revalidated rather than cached, while
// hashed assets stay immutable.
func TestStaticHandlerDocumentRevalidates(t *testing.T) {
	t.Parallel()

	dist := fstest.MapFS{
		"index.html.br":        &fstest.MapFile{Data: brotliCompress(t, "<html>mddb</html>")},
		"assets/app-abc.js.br": &fstest.MapFile{Data: brotliCompress(t, "console.log(1)")},
	}
	handler := newStaticHandler(dist, "")

	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{name: "root", path: "/", want: "no-cache"},
		{name: "document", path: "/index.html", want: "no-cache"},
		{name: "spa route", path: "/w/@example/some-page", want: "no-cache"},
		{name: "hashed asset", path: "/assets/app-abc.js", want: "public, max-age=31536000, immutable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.path, http.NoBody)
			req.Header.Set("Accept-Encoding", "br")
			rec := httptest.NewRecorder()
			handler(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if got := rec.Header().Get("Cache-Control"); got != test.want {
				t.Fatalf("Cache-Control = %q, want %q", got, test.want)
			}
		})
	}
}
func TestEncodingNegotiation(t *testing.T) {
	t.Parallel()
	dist := fstest.MapFS{"assets/app.js.br": {Data: brotliCompress(t, "test payload")}}
	handlers := []struct {
		name    string
		handler http.Handler
		tie     string
	}{
		{name: "static", handler: compressMiddleware(testlog.New(t), newStaticHandler(dist, "")), tie: "br"},
		{name: "dynamic", handler: compressMiddleware(testlog.New(t), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("test payload"))
		})), tie: "zstd"},
	}
	for _, handler := range handlers {
		t.Run(handler.name, func(t *testing.T) {
			t.Parallel()
			for _, test := range []struct {
				name   string
				header string
				want   string
			}{
				{name: "excluded brotli", header: "br;q=0, gzip", want: "gzip"},
				{name: "quality preference", header: "br;q=0.1, gzip;q=0.9, zstd;q=0.5", want: "gzip"},
				{name: "tie", header: "gzip, br, zstd", want: handler.tie},
				{name: "wildcard", header: "*;q=0.7, br;q=0, zstd;q=0", want: "gzip"},
				{name: "explicit overrides wildcard", header: "*;q=1, br;q=0.5, zstd;q=0.3", want: "gzip"},
				{name: "identity preference", header: "identity;q=1, gzip;q=0.5", want: ""},
				{name: "identity fallback", header: "deflate", want: ""},
				{name: "empty", header: "", want: ""},
				{name: "all compressed excluded", header: "br;q=0, gzip;q=0, zstd;q=0", want: ""},
				{name: "explicit identity", header: "*;q=0, identity;q=0.5", want: ""},
				{name: "case insensitive", header: "GZip;Q=1, BR;q=0", want: "gzip"},
				{name: "invalid quality", header: "br;q=bogus, gzip;q=0.5", want: "gzip"},
			} {
				t.Run(test.name, func(t *testing.T) {
					t.Parallel()
					req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/app.js", http.NoBody)
					req.Header.Set("Accept-Encoding", test.header)
					rec := httptest.NewRecorder()
					handler.handler.ServeHTTP(rec, req)
					if rec.Code != http.StatusOK {
						t.Fatalf("status = %d, want 200", rec.Code)
					}
					if got := rec.Header().Get("Content-Encoding"); got != test.want {
						t.Errorf("Content-Encoding = %q, want %q", got, test.want)
					}
					if got := rec.Header().Values("Vary"); !slices.Equal(got, []string{"Accept-Encoding"}) {
						t.Errorf("Vary = %q", got)
					}
				})
			}
			t.Run("unacceptable", func(t *testing.T) {
				t.Parallel()
				for _, header := range []string{"*;q=0", "deflate, identity;q=0", "br;q=0, gzip;q=0, zstd;q=0, identity;q=0"} {
					req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/assets/app.js", http.NoBody)
					req.Header.Set("Accept-Encoding", header)
					rec := httptest.NewRecorder()
					handler.handler.ServeHTTP(rec, req)
					if rec.Code != http.StatusNotAcceptable {
						t.Errorf("Accept-Encoding %q: status = %d, want 406", header, rec.Code)
					}
				}
			})
		})
	}
}

func TestPagePolicy(t *testing.T) {
	t.Parallel()

	t.Run("embedded page", func(t *testing.T) {
		t.Parallel()

		dist, err := fs.Sub(frontend.Files, "dist")
		if err != nil {
			t.Fatal(err)
		}
		got, err := pagePolicy(dist, "")
		if err != nil {
			t.Fatal(err)
		}
		// The hash is that of the import map. A second one would be a script that
		// the build started to inline.
		if n := strings.Count(got, "'sha256-"); n != 1 {
			t.Errorf("the policy allows %d inline scripts: %s", n, got)
		}
		if !strings.Contains(got, "connect-src 'self';") {
			t.Errorf("without a gateway: %s", got)
		}
	})
	t.Run("gateway", func(t *testing.T) {
		t.Parallel()

		dist := fstest.MapFS{"index.html.br": {Data: brotliCompress(t, `<script type="importmap">{}</script><script type="module" src="/a.js"></script>`)}}
		got, err := pagePolicy(dist, "https://voice.example.com:8443")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"connect-src 'self' https://voice.example.com:8443 wss://voice.example.com:8443;",
			"script-src 'self' 'sha256-RBNvo1WzZ4oRRq0W9+hknpT7T8If536DEMBg9hyq/4o=';",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("no %q in %s", want, got)
			}
		}
	})
	t.Run("no page", func(t *testing.T) {
		t.Parallel()

		if _, err := pagePolicy(fstest.MapFS{}, ""); err == nil {
			t.Error("accepted a build without a page")
		}
	})
}
