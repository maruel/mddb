// Tests for asset downloading and path generation.

package notion

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maruel/ksid"
)

func TestAssetDownloader(t *testing.T) {
	t.Parallel()

	t.Run("DownloadAsset", func(t *testing.T) {
		t.Parallel()

		t.Run("external URLs pass through", func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "image/png")
				_, err := w.Write([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
				if err != nil {
					t.Errorf("Failed to write response: %v", err)
				}
			}))
			t.Cleanup(server.Close)

			tempDir := t.TempDir()
			downloader := NewAssetDownloader(NewWriter(tempDir, "ws", nil))
			nodeID := ksid.NewID()

			result, err := downloader.DownloadAsset(t.Context(), nodeID, server.URL+"/test.png")
			if err != nil {
				t.Fatalf("DownloadAsset() error = %v", err)
			}

			if result != server.URL+"/test.png" {
				t.Errorf("DownloadAsset() for external URL = %q, want original URL", result)
			}
		})
		t.Run("names stay inside the node directory", func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("data"))
			}))
			t.Cleanup(server.Close)
			target, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			out := t.TempDir()
			if err := os.Mkdir(filepath.Join(out, "ws"), 0o700); err != nil {
				t.Fatal(err)
			}
			downloader := NewAssetDownloader(NewWriter(out, "ws", nil))
			// Route the Notion host to the test server.
			downloader.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				r.URL.Scheme, r.URL.Host = target.Scheme, target.Host
				return http.DefaultTransport.RoundTrip(r)
			})}
			nodeID := ksid.NewID()
			for _, p := range []string{"/a/..%5C..%5Cevil.png", "/a/..%2F..%2Fevil.png", "/a/.."} {
				name, err := downloader.DownloadAsset(t.Context(), nodeID, "https://secure.notion-static.com"+p)
				if err != nil {
					t.Fatalf("%s: %v", p, err)
				}
				if strings.ContainsAny(name, `/\`) || filepath.Base(name) != name || name == ".." {
					t.Errorf("%s: name %q leaves the node directory", p, name)
				}
			}
			if err := downloader.Release(nodeID); err != nil {
				t.Fatal(err)
			}
		})
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestIsNotionAssetURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want bool
	}{
		// Notion-hosted URLs
		{"https://s3.us-west-2.amazonaws.com/bucket/file.png", true},
		{"https://prod-files-secure.s3.us-west-2.amazonaws.com/abc/def.jpg", true},
		{"https://secure.notion-static.com/path/to/file.png", true},
		{"https://www.notion.so/image/test.png", true},

		// External URLs (should not be downloaded)
		{"https://example.com/image.png", false},
		{"https://cdn.example.com/file.jpg", false},
		{"https://github.com/user/repo/raw/image.png", false},
		{"", false},
		{"invalid-url", false},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()

			got := isNotionAssetURL(tt.url)
			if got != tt.want {
				t.Errorf("isNotionAssetURL(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}
