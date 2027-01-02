// Precompressed static file handler for embedded frontend assets; process-wide content types.
//
// At build time, each file in dist/ is brotli-compressed at maximum quality
// and the original is deleted, so only .br files are embedded. This handler
// serves .br directly when the client accepts it, and lazily transcodes to
// gzip, zstd, or uncompressed for other clients, caching the result.

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// init overrides the process-wide type, by lowercase extension, of the files of
// a frontend build and of common uploaded assets. The operating system's types
// take precedence over the defaults of the mime package, and a program can
// change them in the Windows registry. Browsers refuse a script or a style that
// has a type such as text/plain. See also [content.AssetMIMEType].
func init() {
	if err := errors.Join(
		mime.AddExtensionType(".aac", "audio/aac"),
		mime.AddExtensionType(".avif", "image/avif"),
		mime.AddExtensionType(".css", "text/css; charset=utf-8"),
		mime.AddExtensionType(".csv", "text/csv; charset=utf-8"),
		mime.AddExtensionType(".flac", "audio/flac"),
		mime.AddExtensionType(".gif", "image/gif"),
		mime.AddExtensionType(".html", "text/html; charset=utf-8"),
		mime.AddExtensionType(".jpeg", "image/jpeg"),
		mime.AddExtensionType(".jpg", "image/jpeg"),
		mime.AddExtensionType(".js", "text/javascript; charset=utf-8"),
		mime.AddExtensionType(".json", "application/json"),
		mime.AddExtensionType(".jsonl", "application/jsonl"),
		mime.AddExtensionType(".md", "text/markdown; charset=utf-8"),
		mime.AddExtensionType(".mp3", "audio/mpeg"),
		mime.AddExtensionType(".mp4", "video/mp4"),
		mime.AddExtensionType(".pdf", "application/pdf"),
		mime.AddExtensionType(".png", "image/png"),
		mime.AddExtensionType(".svg", "image/svg+xml"),
		mime.AddExtensionType(".txt", "text/plain; charset=utf-8"),
		mime.AddExtensionType(".wav", "audio/wav"),
		mime.AddExtensionType(".webm", "video/webm"),
		mime.AddExtensionType(".webp", "image/webp"),
	); err != nil {
		panic(err)
	}
}

// transcodeEntry holds a lazily-computed transcoded variant.
type transcodeEntry struct {
	once sync.Once
	data []byte
	err  error
}

// newStaticHandler returns an http.HandlerFunc that serves precompressed
// static files from dist with SPA fallback to index.html.
//
// Only .br files exist on disk. The handler serves brotli directly when
// accepted, and lazily transcodes to zstd/gzip/identity otherwise.
// [compressMiddleware] declares that responses vary by Accept-Encoding.
//
// Every response has the policy csp, which governs the page and the service
// worker.
func newStaticHandler(dist fs.FS, csp string) http.HandlerFunc {
	// cache maps "path\x00encoding" → *transcodeEntry.
	var cache sync.Map

	return func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		w.Header().Set("Content-Security-Policy", csp)

		p := r.URL.Path
		if p == "/" {
			p = "/index.html"
		}
		clean := strings.TrimPrefix(path.Clean(p), "/")

		// SPA fallback: if the .br file doesn't exist, serve index.html.
		if _, err := fs.Stat(dist, clean+".br"); err != nil {
			// Static asset paths that should 404 rather than fall through to SPA.
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				http.NotFound(w, r)
				return
			}
			clean = "index.html"
		}

		ct := mime.TypeByExtension(filepath.Ext(clean))

		enc, ok := negotiateEncoding(strings.Join(r.Header.Values("Accept-Encoding"), ","), []string{"br", "zstd", "gzip", "identity"})
		if !ok {
			http.Error(w, "no acceptable content encoding", http.StatusNotAcceptable)
			return
		}
		// Fast path: serve .br directly.
		if enc == "br" {
			serveBrotli(w, r, dist, clean, ct)
			return
		}

		data, err := transcode(&cache, dist, clean, enc)
		if err != nil {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", ct)
		if enc != "identity" {
			w.Header().Set("Content-Encoding", enc)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		setCacheHeaders(w, "/"+clean)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

// inlineScript matches a script element without a src attribute. The build
// writes its tags on one line.
var inlineScript = regexp.MustCompile(`(?s)<script(?:\s+type="[a-z]+")?>(.*?)</script>`)

// pagePolicy returns the Content-Security-Policy of the web interface in dist.
// Its main purpose is that no script of a page, a record or an imported file
// runs, should one get past the sanitizer.
//
// gateway is the origin of an external voice gateway, or empty.
func pagePolicy(dist fs.FS, gateway string) (string, error) {
	index, err := doTranscode(dist, "index.html", "identity")
	if err != nil {
		return "", fmt.Errorf("read index.html: %w", err)
	}
	// The import map of the build is the only inline script.
	scripts := []string{"script-src 'self'"}
	for _, m := range inlineScript.FindAllSubmatch(index, -1) {
		sum := sha256.Sum256(m[1])
		scripts = append(scripts, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	connect := "'self'"
	if gateway != "" {
		// The browser requests a ticket, then opens a WebSocket.
		connect += " " + gateway + " " + strings.Replace(gateway, "http", "ws", 1)
	}
	return strings.Join([]string{
		"default-src 'none'",
		"base-uri 'none'",
		"connect-src " + connect,
		"font-src https://fonts.gstatic.com",
		"form-action 'self'",
		"frame-ancestors 'none'",
		// Markdown, covers and avatars show images from any site.
		"img-src * data:",
		"manifest-src 'self'",
		"media-src *",
		strings.Join(scripts, " "),
		// Diagrams and Markdown have style attributes.
		"style-src-attr 'unsafe-inline'",
		"style-src-elem 'self' https://fonts.googleapis.com",
		"worker-src 'self'",
	}, "; "), nil
}

// serveBrotli serves a .br file directly from the embedded FS.
func serveBrotli(w http.ResponseWriter, r *http.Request, dist fs.FS, clean, ct string) {
	f, err := dist.Open(clean + ".br")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Encoding", "br")
	w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	setCacheHeaders(w, "/"+clean)
	content, ok := f.(io.ReadSeeker)
	if !ok {
		http.Error(w, "embedded asset is not seekable", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, clean, stat.ModTime(), content)
}

// transcode decompresses the .br file and re-compresses to the target
// encoding, caching the result for subsequent requests.
func transcode(cache *sync.Map, dist fs.FS, clean, enc string) ([]byte, error) {
	key := clean + "\x00" + enc
	val, _ := cache.LoadOrStore(key, &transcodeEntry{})
	entry, ok := val.(*transcodeEntry)
	if !ok {
		return nil, fmt.Errorf("transcode cache holds %T", val)
	}
	entry.once.Do(func() {
		entry.data, entry.err = doTranscode(dist, clean, enc)
	})
	return entry.data, entry.err
}

// doTranscode performs the actual decompress-then-recompress.
func doTranscode(dist fs.FS, clean, enc string) ([]byte, error) {
	f, err := dist.Open(clean + ".br")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(brotli.NewReader(f))
	if err != nil {
		return nil, err
	}

	if enc == "identity" {
		return raw, nil
	}

	var buf bytes.Buffer
	switch enc {
	case "zstd":
		w, err := zstd.NewWriter(&buf, zstd.WithEncoderLevel(zstd.SpeedBestCompression))
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(raw); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
	case "gzip":
		w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(raw); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// containsDot checks if a path contains a dot (file extension).
func containsDot(p string) bool {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return false
		}
		if p[i] == '.' {
			return true
		}
	}
	return false
}

// setCacheHeaders sets Cache-Control headers based on file path.
// Caching strategy:
//   - /assets/* (Vite hashed files): immutable, 1 year
//   - workbox-*.js (hashed): immutable, 1 year
//   - sw.js, registerSW.js: no-cache (service workers must be fresh)
//   - icons (png, svg, ico): 1 hour
//   - other files with extensions: 1 hour
func setCacheHeaders(w http.ResponseWriter, urlPath string) {
	// Vite-hashed assets under /assets/ - immutable, cache 1 year
	if strings.HasPrefix(urlPath, "/assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}

	// Get the filename from the path
	filename := urlPath
	if _, after, ok := strings.CutLast(urlPath, "/"); ok {
		filename = after
	}

	// Service worker files must always be revalidated
	if filename == "sw.js" || filename == "registerSW.js" {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		return
	}

	// The SPA document names the hashed asset bundle, so it must always be
	// revalidated. A cached index.html keeps serving the bundle from the previous
	// deploy for its max-age (longer behind a shared cache), so a new build can
	// stay invisible to clients that already loaded the old one.
	if filename == "index.html" {
		w.Header().Set("Cache-Control", "no-cache")
		return
	}

	// Workbox runtime is hashed, can be cached long-term
	if strings.HasPrefix(filename, "workbox-") && strings.HasSuffix(filename, ".js") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}

	// Icons and static images - cache 1 hour (increase later)
	if strings.HasSuffix(filename, ".png") || strings.HasSuffix(filename, ".svg") || strings.HasSuffix(filename, ".ico") {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		return
	}

	// Other files with extensions - default 1 hour cache
	if containsDot(urlPath) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
}

type encodingPreference struct {
	name    string
	quality float64
}

// negotiateEncoding applies RFC 9110 quality weights and explicit exclusions.
// preferred breaks equal-weight ties; identity is implicit only as a fallback.
func negotiateEncoding(header string, preferred []string) (string, bool) {
	var prefs []encodingPreference
	for part := range strings.SplitSeq(header, ",") {
		name, params, _ := strings.Cut(part, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		q := 1.0
		for param := range strings.SplitSeq(params, ";") {
			key, value, found := strings.Cut(param, "=")
			if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
				continue
			}
			value = strings.TrimSpace(value)
			q = 0
			if value == "" || len(value) > 5 || (value[0] != '0' && value[0] != '1') || (len(value) > 1 && value[1] != '.') {
				break
			}
			if parsed, err := strconv.ParseFloat(value, 64); err == nil && parsed >= 0 && parsed <= 1 {
				q = parsed
			}
		}
		prefs = append(prefs, encodingPreference{name: name, quality: q})
	}
	quality := func(name string) (float64, bool) {
		q, found := 1.0, false
		for _, p := range prefs {
			if p.name == name {
				q, found = min(q, p.quality), true
			}
		}
		return q, found
	}
	wildcard, hasWildcard := quality("*")
	best, bestQuality := "", 0.0
	for _, name := range preferred {
		q, explicit := quality(name)
		if !explicit {
			q = 0
			if hasWildcard {
				q = wildcard
			}
			if name == "identity" && (!hasWildcard || wildcard > 0) {
				// An unspecified identity preference permits fallback without
				// outranking an explicitly accepted compression format.
				q = 0.001
			}
		}
		if q > bestQuality {
			best, bestQuality = name, q
		}
	}
	return best, bestQuality > 0
}
