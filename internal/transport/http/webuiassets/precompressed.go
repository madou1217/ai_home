package webuiassets

import (
	"net/http"
	"path"
	"strconv"
	"strings"
)

// Only immutable build outputs have precompressed representations. Never
// compress HTML, the service worker, management data or dynamic responses.
func canPrecompress(target string) bool {
	switch strings.ToLower(path.Ext(target)) {
	case ".js", ".mjs", ".css":
		return isImmutable(target)
	}
	return false
}

// An explicit coding (even q=0) takes precedence over the wildcard. Prefer
// gzip on a tie, but never override an explicit preference for identity.
func acceptedEncodings(header http.Header) (gzip, identity float64) {
	gzip, identity, wildcard := -1.0, -1.0, -1.0
	for _, line := range header.Values("Accept-Encoding") {
		for _, part := range strings.Split(line, ",") {
			name, params, hasParams := strings.Cut(part, ";")
			weight := 1.0
			if hasParams {
				key, raw, _ := strings.Cut(params, "=")
				value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
				if err != nil || !strings.EqualFold(strings.TrimSpace(key), "q") || !(value >= 0 && value <= 1) {
					weight = 0
				} else {
					weight = value
				}
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip", "x-gzip":
				gzip = max(gzip, weight)
			case "identity":
				identity = max(identity, weight)
			case "*":
				wildcard = max(wildcard, weight)
			}
		}
	}
	if gzip < 0 {
		gzip = max(0, wildcard)
	}
	if identity < 0 {
		identity = 1
		if wildcard == 0 {
			identity = 0
		}
	}
	return gzip, identity
}

// Leave byte ranges on the original representation. The suffix uses the
// source ETag, so an old sidecar cannot shadow a changed source file.
func (handler *Handler) servePrecompressed(w http.ResponseWriter, r *http.Request, target, etag string) bool {
	w.Header().Add("Vary", "Accept-Encoding")
	gzip, identity := acceptedEncodings(r.Header)
	if gzip > 0 && gzip >= identity && (r.Header.Get("Range") == "" || identity == 0) {
		name := target + "." + strings.Trim(etag, `"`) + ".gz"
		if handler.serveGzipFile(w, r, target, name) {
			return true
		}
	}
	if identity == 0 {
		w.Header().Del("ETag")
		writePlain(w, r, http.StatusNotAcceptable, "No acceptable asset encoding")
		return true
	}
	return false
}

func (handler *Handler) serveGzipFile(w http.ResponseWriter, r *http.Request, target, name string) bool {
	file, err := handler.files.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return false
	}
	tag, body, err := handler.prepareAssetStream(name, file, info)
	if err != nil {
		return false
	}
	// If only gzip is acceptable, ignore Range and return the full encoded
	// representation. Do not modify the caller's headers.
	if r.Header.Get("Range") != "" {
		r = r.Clone(r.Context())
		r.Header.Del("Range")
		r.Header.Del("If-Range")
	}
	w.Header().Set("ETag", tag)
	http.ServeContent(gzipAssetWriter{w, info.Size()}, r, path.Base(target), info.ModTime(), body)
	return true
}

// Set the representation headers only for a successful GET/HEAD. 304, 412
// and other conditional responses must not advertise a gzip body.
type gzipAssetWriter struct {
	http.ResponseWriter
	size int64
}

func (w gzipAssetWriter) WriteHeader(code int) {
	if code == http.StatusOK {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.FormatInt(w.size, 10))
		w.Header().Del("Accept-Ranges")
	}
	w.ResponseWriter.WriteHeader(code)
}
