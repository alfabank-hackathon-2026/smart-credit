package content

import (
	"net/http/httptest"
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestDocumentContentTypes(t *testing.T) {
	for _, tc := range []struct{ name, contentType string }{
		{"file.txt", "text/plain; charset=utf-8"},
		{"file.csv", "text/csv; charset=utf-8"},
		{"FILE.PDF", "application/pdf"},
		{"file.png", "image/png"},
		{"file.jpg", "image/jpeg"},
		{"file.jpeg", "image/jpeg"},
		{"file.doc", "application/msword"},
		{"file.docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{"file.xls", "application/vnd.ms-excel"},
		{"file.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		{"file.unknown", "application/octet-stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			response := documentResponse{DocumentContent: model.DocumentContent{FileName: tc.name, Content: []byte{0, 0xff, 10}}}
			if err := response.VisitGetInternalApplicationDocumentContentResponse(recorder); err != nil {
				t.Fatal(err)
			}
			if got := recorder.Header().Get("Content-Type"); got != tc.contentType {
				t.Fatalf("content type=%q, want %q", got, tc.contentType)
			}
		})
	}
}
