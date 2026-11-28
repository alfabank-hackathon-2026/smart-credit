package documentanalysis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtractionUsesOnlyBodyAndPreservesTableColumns(t *testing.T) {
	source := `<html><head><title>Different account</title></head><body><p>Statement</p>
	<table><tr><td><p>101</p></td><td/><td>250000</td></tr></table>
	<div class="embedded"><p>Another account</p></div><div class="ocr">Scan</div></body></html>`
	body, scanned, err := tikaBody(source)
	if err != nil || !scanned || body != "Statement\n101 |  | 250000\nScan" {
		t.Fatalf("body %q, OCR %t, error %v", body, scanned, err)
	}
}

func TestAnalyzeDocumentUsesBoundedLocalExtraction(t *testing.T) {
	input := Input{DocumentType: "BUSINESS_PLAN", ContentType: "application/pdf"}
	for _, tc := range []struct {
		name       string
		status     int
		metadata   map[string]string
		code, text string
		retry      bool
	}{
		{"table", 200, map[string]string{"X-TIKA:content": "<html><body><table><tr><td>Срок кредита</td><td>18 месяцев</td></tr></table></body></html>"}, "extraction", "Срок кредита | 18 месяцев", false},
		{"scan", 200, map[string]string{"X-TIKA:content": `<html><body><div class="ocr">Сумма: 100</div></body></html>`}, "ocr", "Сумма: 100", false},
		{"incomplete", 200, map[string]string{"X-TIKA:EXCEPTION:write_limit_reached": "true", "X-TIKA:content": "<html><body>partial</body></html>"}, "limit", "", false},
		{"encrypted", 422, nil, "extraction", "", false},
		{"busy", 503, nil, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/rmeta/xml" || r.Method != http.MethodPut {
					t.Errorf("unexpected extractor request %v %v", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode([]map[string]string{tc.metadata})
			}))
			defer server.Close()
			report, err := AnalyzeDocument(t.Context(), []byte("%PDF-1.7"), input, server.URL)
			if (err != nil) != tc.retry {
				t.Fatalf("error %v", err)
			}
			if !tc.retry && (len(report.Checks) != 1 || report.Checks[0].Code != tc.code || report.ExtractedText != tc.text) {
				t.Fatalf("report %+v", report)
			}
		})
	}
}

func TestAnalyzeBoundedPlainCSV(t *testing.T) {
	in := Input{ContentType: plainMedia, DocumentType: "BUSINESS_PLAN"}
	report, err := AnalyzeDocument(t.Context(), []byte("Показатель;Значение\nСрок кредита;18 месяцев\n"), in, "")
	if err != nil || report.Format != "document-text" || !strings.Contains(report.ExtractedText, "Срок кредита | 18 месяцев") {
		t.Fatal(report, err)
	}
	report, err = AnalyzeDocument(t.Context(), []byte(strings.Repeat("x", maxExtractedBytes+1)), in, "")
	if err != nil || report.ExtractedText != "" || len(report.Checks) != 1 || report.Checks[0].Code != "limit" {
		t.Fatal(report, err)
	}
}
