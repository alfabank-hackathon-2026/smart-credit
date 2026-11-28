// Package documentdelivery shares safe headers for authenticated original files.
package documentdelivery

import (
	"bytes"
	"context"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"
)

const MaxSize = 5 * 1024 * 1024

type downloadKey struct{}

// Preference is independent of generated query models so existing strict
// handlers and the streaming workflow routes use the same download behavior.
func Preference(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A private lookup can become visible after handoff or disappear on revocation.
		if strings.HasSuffix(r.URL.Path, "/analysis") {
			w.Header().Set("Cache-Control", "no-store")
		}
		ctx := context.WithValue(r.Context(), downloadKey{}, r.URL.Query().Get("download") == "true")
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func Download(ctx context.Context) bool { value, _ := ctx.Value(downloadKey{}).(bool); return value }

func IsPDF(content []byte) bool { return bytes.HasPrefix(content, []byte("%PDF-")) }

// Validate the format envelope, without interpreting or trusting PDF contents.
func ValidPDFUpload(content []byte) bool {
	if len(content) < 14 || len(content) > MaxSize || !IsPDF(content) {
		return false
	}
	version := string(content[5:8])
	if version != "2.0" && (version < "1.0" || version > "1.7" || version[1] != '.') {
		return false
	}
	if content[8] != '\r' && content[8] != '\n' {
		return false
	}
	return bytes.HasSuffix(bytes.TrimSpace(content), []byte("%%EOF"))
}

func Headers(w http.ResponseWriter, name string, content []byte, fallback string, download bool) {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if strings.TrimSpace(name) == "" || name == "." || name == ".." {
		name = "document"
	}
	disposition := "attachment"
	if IsPDF(content) {
		fallback = "application/pdf"
		if !download {
			disposition = "inline"
		}
	}
	w.Header().Set("Content-Type", fallback)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}
