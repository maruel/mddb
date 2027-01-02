// Response compression middleware for API endpoints.
//
// Compresses responses using zstd, brotli, or gzip at fast compression
// levels. SSE streams are compressed with per-event flushing to preserve
// real-time delivery. Skips responses that already have a Content-Encoding
// (precompressed static files) or offer byte ranges (uploaded files), HEAD
// requests, and bodyless statuses.

package server

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"

	"github.com/gomodedev/gomode/devicelogin"
)

// compressMiddleware returns a handler that compresses responses based on
// the client's Accept-Encoding header. log receives finalization failures.
func compressMiddleware(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only compression is bypassed; all request protections remain in the outer stack.
		if r.URL.Path == devicelogin.PollPath {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		enc, ok := negotiateEncoding(strings.Join(r.Header.Values("Accept-Encoding"), ","), []string{"zstd", "br", "gzip", "identity"})
		if !ok {
			http.Error(w, "no acceptable content encoding", http.StatusNotAcceptable)
			return
		}
		if enc == "identity" || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}

		cw := &compressWriter{
			ResponseWriter: w,
			encoding:       enc,
		}
		ctx := r.Context()
		defer func() {
			if err := cw.finish(); err != nil {
				// The status may already be committed; report the transport
				// failure without rewriting it.
				log.ErrorContext(ctx, "response compression finalization failed", "m", r.Method, "p", r.URL.Path, "encoding", cw.encoding, "err", err)
			}
		}()
		next.ServeHTTP(cw, r)
	})
}

// compressWriter wraps http.ResponseWriter to compress the response body.
type compressWriter struct {
	http.ResponseWriter

	encoding     string
	writer       io.WriteCloser
	headerSent   bool
	skipCompress bool
}

func (cw *compressWriter) WriteHeader(code int) {
	// Informational statuses precede the final response, or hand the
	// connection over for 101. Pass them through without Content-Encoding.
	if code >= 100 && code < 200 {
		cw.ResponseWriter.WriteHeader(code)
		return
	}
	// The compressor's framing bytes are not permitted on 204 and 304; closing
	// it fails with http.ErrBodyNotAllowed.
	if code == http.StatusNoContent || code == http.StatusNotModified {
		cw.skipCompress = true
		cw.headerSent = true
	}
	cw.initOnce()
	cw.ResponseWriter.WriteHeader(code)
}

func (cw *compressWriter) Write(b []byte) (int, error) {
	cw.initOnce()
	if cw.skipCompress {
		return cw.ResponseWriter.Write(b)
	}
	return cw.writer.Write(b)
}

// Flush flushes compressed data to the wire. Calls initOnce so that
// Content-Encoding is set before the first flush sends headers.
func (cw *compressWriter) Flush() {
	_ = cw.FlushError()
}

// FlushError flushes compressed data to the wire and returns the compressor's
// or the connection's flush error.
func (cw *compressWriter) FlushError() error {
	cw.initOnce()
	var err error
	if cw.writer != nil {
		if f, ok := cw.writer.(interface{ Flush() error }); ok {
			err = f.Flush()
		}
	}
	if flushErr := http.NewResponseController(cw.ResponseWriter).Flush(); flushErr != nil && !errors.Is(flushErr, http.ErrNotSupported) {
		err = errors.Join(err, flushErr)
	}
	return err
}

// Unwrap returns the underlying ResponseWriter for http.ResponseController.
func (cw *compressWriter) Unwrap() http.ResponseWriter {
	return cw.ResponseWriter
}

// initOnce inspects response headers to decide whether to compress.
// Called once before the first Write, WriteHeader, or Flush.
func (cw *compressWriter) initOnce() {
	if cw.headerSent {
		return
	}
	cw.headerSent = true

	h := cw.Header()

	// Skip if the handler already set Content-Encoding (precompressed static).
	if h.Get("Content-Encoding") != "" {
		cw.skipCompress = true
		return
	}

	// A range counts the bytes of the response as sent, so a client can combine
	// several only when each has the same encoding. Compression depends on the
	// request.
	if h.Get("Accept-Ranges") != "" {
		cw.skipCompress = true
		return
	}

	// Compressed size differs from original; remove Content-Length.
	h.Del("Content-Length")
	h.Set("Content-Encoding", cw.encoding)

	switch cw.encoding {
	case "zstd":
		enc, _ := zstd.NewWriter(cw.ResponseWriter, zstd.WithEncoderLevel(zstd.SpeedFastest))
		cw.writer = enc
	case "br":
		cw.writer = brotli.NewWriterLevel(cw.ResponseWriter, 1)
	case "gzip":
		gz, _ := gzip.NewWriterLevel(cw.ResponseWriter, gzip.BestSpeed)
		cw.writer = gz
	}
}

// finish flushes and closes the compressor, returning its final write error.
func (cw *compressWriter) finish() error {
	if cw.writer == nil {
		return nil
	}
	return cw.writer.Close()
}
