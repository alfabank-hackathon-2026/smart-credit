package documentanalysis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
		{"incomplete", 200, map[string]string{"X-TIKA:EXCEPTION:write_limit_reached": "true", "X-TIKA:content": "<html><body>partial</body></html>"}, "extraction", "Полный текст", false},
		{"encrypted", 422, nil, "extraction", "", false},
		{"busy", 503, nil, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "incomplete" && r.URL.Path == "/tika" {
					_, _ = w.Write([]byte(`<?xml version="1.1"?><html><body><p>Полный текст</p></body></html>`))
					return
				}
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
	report, err = AnalyzeDocument(t.Context(), []byte(strings.Repeat("x", inlineTextBytes+1)), in, "")
	if err != nil || len(report.ExtractedText) != inlineTextBytes+1 || len(report.Checks) != 1 || report.Checks[0].Code != "extraction" {
		t.Fatal(report, err)
	}
}

func TestBusinessPlanScanCodeReread(t *testing.T) {
	const unclear = "Валюта: КУВ\nЦель кредита: WORKING CAPITAL\nСумма: 1200000"
	const clear = "Валюта: RUB\nЦель кредита: WORKING_CAPITAL\nСумма: 1200000"
	for _, tc := range []struct {
		name, docType, first, second, want string
		ocr                                bool
		calls                              int
	}{
		{"confirmed codes only", "BUSINESS_PLAN", unclear, strings.Replace(clear, "1200000", "5000", 1), clear, true, 2},
		{"second unavailable", "BUSINESS_PLAN", unclear, "", unclear, true, 2},
		{"second disagrees", "BUSINESS_PLAN", unclear, "Валюта: USD\nЦель кредита: INVESTMENT\nСумма: 5000", unclear, true, 2},
		{"text layer", "BUSINESS_PLAN", unclear, "", unclear, false, 1},
		{"other document", "BANK_STATEMENT", unclear, "", unclear, true, 1},
		{"clear first pass", "BUSINESS_PLAN", clear, "", clear, true, 1},
		{"other currency", "BUSINESS_PLAN", "Валюта: USD", "", "Валюта: USD", true, 1},
		{"duplicate field", "BUSINESS_PLAN", "Валюта: КУВ\nВалюта: USD", "", "Валюта: КУВ\nВалюта: USD", true, 1},
		{"shifted field", "BUSINESS_PLAN", "Валюта: КУВ", "Раздел 2\nВалюта: RUB", "Валюта: КУВ", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				value := tc.first
				if n > 1 {
					if r.Header.Get("X-Tika-PDFOcrDPI") != "150" || r.Header.Get("X-Tika-OCRPageSegMode") != "3" {
						t.Error("missing alternate OCR configuration")
					}
					value = tc.second
					if value == "" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
				}
				body := "<p>" + value + "</p>"
				if tc.ocr {
					body = `<div class="ocr">` + body + "</div>"
				}
				_ = json.NewEncoder(w).Encode([]map[string]string{{"X-TIKA:content": "<html><body>" + body + "</body></html>"}})
			}))
			defer server.Close()
			got, err := AnalyzeDocument(t.Context(), []byte("%PDF-1.7"), Input{DocumentType: tc.docType, ContentType: "application/pdf"}, server.URL)
			if err != nil || int(calls.Load()) != tc.calls || got.ExtractedText != tc.want || hasOCRCheck(got) != tc.ocr {
				t.Fatalf("calls=%d report=%+v err=%v", calls.Load(), got, err)
			}
		})
	}
}

func TestLargeExtractorEnvelopeRereadsWholeBody(t *testing.T) {
	const tail = "Срок кредита: 47 месяцев"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/rmeta/xml":
			_ = json.NewEncoder(w).Encode([]map[string]string{{"dc:description": strings.Repeat("x", 1<<20), "X-TIKA:content": "<body>partial</body>"}})
		case "/tika":
			_, _ = w.Write([]byte(`<?xml version="1.1"?><html><body><p>Начало</p><p>` + tail + `</p></body></html>`))
		default:
			t.Error("unexpected path", r.URL.Path)
		}
	}))
	defer server.Close()
	report, err := AnalyzeDocument(t.Context(), []byte("%PDF-test"), Input{ContentType: "application/pdf"}, server.URL)
	if err != nil || report.ExtractedText != "Начало\n"+tail || requests.Load() != 2 {
		t.Fatal(report, err, requests.Load())
	}
}
