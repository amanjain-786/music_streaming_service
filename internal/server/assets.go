package server

// Static files (CSS, JS, icons) are embedded in the binary, so they can't
// change while the server runs. That lets us do the expensive work once, at
// startup, instead of on every request:
//
//   - hash each file (SHA-256, first 10 hex chars) and link to it as
//     /static/app.js?v=3f9a1c07e2. The browser may cache that URL for a year
//     ("immutable"): when the file changes, its hash and so its URL change,
//     and the browser fetches the new one. This is "cache busting".
//   - gzip each text file once, at the best compression level, and keep the
//     result in memory. Compressing per request would repeat the same work
//     thousands of times.
//
// A request without the right ?v= still works: it gets "no-cache" and an
// ETag, so the browser asks "has it changed?" and usually gets a tiny 304.

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

type asset struct {
	body        []byte
	gzipped     []byte // nil when compressing doesn't help (images, already-small files)
	hash        string
	contentType string
}

type assets map[string]*asset // "app.js", "vendor/hls.light-1.7.5.min.js", ...

func loadAssets(fsys fs.FS) (assets, error) {
	all := assets{}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		a := &asset{
			body:        body,
			hash:        hex.EncodeToString(sum[:])[:10],
			contentType: contentTypeFor(name),
		}
		if a.contentType == "" {
			a.contentType = http.DetectContentType(body)
		}
		if compressible(a.contentType) {
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			zw.Write(body)
			zw.Close()
			if buf.Len() < len(body)*9/10 { // only worth it if it saves >10%
				a.gzipped = buf.Bytes()
			}
		}
		all[name] = a
		return nil
	})
	return all, err
}

// knownTypes are fixed here rather than asked of the mime package, because
// on Windows that package reads the registry, which can map .js to text/plain
// (browsers then refuse to run the script).
var knownTypes = map[string]string{
	".js":  "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml",
	".txt": "text/plain; charset=utf-8",
	".png": "image/png",
	".ico": "image/x-icon",
}

func contentTypeFor(name string) string {
	if ct, ok := knownTypes[path.Ext(name)]; ok {
		return ct
	}
	return mime.TypeByExtension(path.Ext(name))
}

// URL is what templates link to: {{asset "app.js"}} -> /static/app.js?v=<hash>.
func (a assets) URL(name string) string {
	if file, ok := a[name]; ok {
		return "/static/" + name + "?v=" + file.hash
	}
	return "/static/" + name // unknown: still a working link, just not cacheable
}

// serve sends one asset, gzipped if the browser accepts it.
func (a assets) serve(w http.ResponseWriter, r *http.Request, name string) {
	file, ok := a[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", file.contentType)
	if r.URL.Query().Get("v") == file.hash {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache") // revalidate with the ETag every time
	}
	body, etag := file.body, `"`+file.hash+`"`
	if file.gzipped != nil {
		h.Add("Vary", "Accept-Encoding") // caches must keep the two versions apart
		if acceptsGzip(r) {
			body, etag = file.gzipped, `"`+file.hash+`-gz"`
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("ETag", etag)
	// ServeContent answers If-None-Match with 304 and handles HEAD.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
}

func (s *Server) staticHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.assets.serve(w, r, strings.TrimPrefix(r.URL.Path, "/static/"))
	})
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	s.assets.serve(w, r, "logo.svg")
}
