package documentdelivery

import (
	"bytes"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPDFEnvelopeAndLimit(t *testing.T) {
	for _, content := range [][]byte{nil, []byte("statement.txt"), []byte("%PDF-bad\n%%EOF"), []byte("%PDF-1.4\ntruncated"), bytes.Repeat([]byte("x"), MaxSize+1)} {
		if ValidPDFUpload(content) {
			t.Fatalf("invalid PDF accepted (%d bytes)", len(content))
		}
	}
	for _, content := range []string{"%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n", "%PDF-2.0\r\n%%EOF"} {
		if !ValidPDFUpload([]byte(content)) {
			t.Fatal("PDF envelope rejected")
		}
	}
}

func TestPDFViewingDownloadAndSafeNames(t *testing.T) {
	for _, download := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		Headers(recorder, "../Выписка\r\nX-Injected: yes.pdf", []byte("%PDF-1.7\n%%EOF"), "application/octet-stream", download)
		kind, params, err := mime.ParseMediaType(recorder.Header().Get("Content-Disposition"))
		want := "inline"
		if download {
			want = "attachment"
		}
		if err != nil || kind != want || strings.ContainsAny(params["filename"], "\r\n/") || recorder.Header().Get("Content-Type") != "application/pdf" {
			t.Fatalf("unsafe headers: %v, %v", recorder.Header(), err)
		}
	}
	recorder := httptest.NewRecorder()
	Headers(recorder, "history.txt", []byte("historic document"), "text/plain; charset=utf-8", false)
	if recorder.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(recorder.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("historic format changed")
	}
}

func TestDownloadPreference(t *testing.T) {
	for _, query := range []string{"", "?download=true"} {
		Preference(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			if Download(r.Context()) != (query != "") {
				t.Fatal("download preference lost")
			}
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/document"+query, nil))
	}
}
