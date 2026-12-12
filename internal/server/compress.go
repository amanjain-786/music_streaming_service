package server

// gzip compression for everything the server generates: HTML pages, JSON,
// HLS playlists. Text compresses very well (the library page shrinks to
// about a fifth), which matters most on slow mobile connections.
//
// What is NOT compressed:
//   - audio, video and HLS chunks: AAC/MP3/H.264 are already compressed, so
//     gzip would burn CPU to save ~0 bytes;
//   - static files: assets.go sends those pre-compressed;
//   - Range requests: byte ranges refer to the uncompressed file, so the two
//     don't mix (and only media uses ranges);
//   - responses with no body (204, 304).
//
// The decision is made when the handler sends its headers, because only then
// do we know the Content-Type.

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

// gzip writers are reused: each one holds ~250 KB of buffers.
var gzipWriters = sync.Pool{New: func() any {
	zw, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
	return zw
}}

func compressResponses(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !acceptsGzip(r) || r.Header.Get("Range") != "" {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{ResponseWriter: w}
		defer cw.finish()
		next.ServeHTTP(cw, r)
	})
}

type compressWriter struct {
	http.ResponseWriter
	decided bool
	zw      *gzip.Writer // nil: passing through uncompressed
}

func (c *compressWriter) WriteHeader(status int) {
	if !c.decided {
		c.decide(status, nil)
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *compressWriter) Write(p []byte) (int, error) {
	if !c.decided {
		c.decide(http.StatusOK, p)
		c.ResponseWriter.WriteHeader(http.StatusOK)
	}
	if c.zw != nil {
		return c.zw.Write(p)
	}
	return c.ResponseWriter.Write(p)
}

func (c *compressWriter) decide(status int, firstWrite []byte) {
	c.decided = true
	h := c.Header()
	if h.Get("Content-Type") == "" && firstWrite != nil {
		// net/http would sniff the type itself; we need it now to decide.
		h.Set("Content-Type", http.DetectContentType(firstWrite))
	}
	if status < 200 || status == http.StatusNoContent || status == http.StatusNotModified ||
		h.Get("Content-Encoding") != "" || !compressible(h.Get("Content-Type")) {
		return
	}
	h.Del("Content-Length") // the compressed length isn't known yet
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	c.zw = gzipWriters.Get().(*gzip.Writer)
	c.zw.Reset(c.ResponseWriter)
}

func (c *compressWriter) finish() {
	if c.zw != nil {
		c.zw.Close() // writes the gzip trailer
		gzipWriters.Put(c.zw)
	}
}

// Unwrap lets http.ResponseController reach the real writer.
func (c *compressWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		if strings.TrimSpace(strings.SplitN(part, ";", 2)[0]) == "gzip" {
			return true
		}
	}
	return false
}

// compressible lists the content types worth gzipping: text formats.
func compressible(contentType string) bool {
	ct := strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0])
	switch {
	case strings.HasPrefix(ct, "text/"):
		return true
	case ct == "application/json", ct == "application/javascript", ct == "text/javascript",
		ct == "application/vnd.apple.mpegurl", ct == "image/svg+xml":
		return true
	}
	return false
}
