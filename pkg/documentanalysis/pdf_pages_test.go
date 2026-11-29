package documentanalysis

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestReadPDFPagesInOriginalOrder(t *testing.T) {
	input := Input{DocumentType: "BUSINESS_PLAN"}
	source := `<html><body><div class="page"><p>Первая страница</p></div>
	<div class="page"><p>Раздел 2</p><img src="embedded:image0.jpg"/></div>
	<div class="page"><table><tr><td>Срок кредита</td><td>33 месяца</td></tr></table></div></body></html>`
	calls := 0
	read := func(_ context.Context, n int) (string, error) {
		calls++
		if n != 2 {
			t.Fatalf("unexpected raster page %d", n)
		}
		return "Раздел 2\nВалюта: RUB", nil
	}
	r, err := readPDFPages(t.Context(), source, input, map[string]json.RawMessage{"xmpTPg:NPages": json.RawMessage(`"3"`)}, read)
	if err != nil || calls != 1 || r.ExtractedText != "Первая страница\nРаздел 2\nВалюта: RUB\nСрок кредита | 33 месяца" || len(r.Checks) != 1 || r.Checks[0].Code != "qwen_vision" {
		t.Fatalf("report=%+v calls=%d err=%v", r, calls, err)
	}
	for name, check := range map[string]struct {
		count string
		read  PageReader
	}{
		"missing page":       {`"4"`, read},
		"vision unavailable": {`"3"`, func(context.Context, int) (string, error) { return "", errors.New("vision unavailable") }},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := readPDFPages(t.Context(), source, input, map[string]json.RawMessage{"xmpTPg:NPages": json.RawMessage(check.count)}, check.read)
			if err == nil || r.ExtractedText != "" {
				t.Fatal("incomplete report returned", r, err)
			}
		})
	}
}

func TestReadPDFPageWithoutSearchableTextOrEmbeddedImage(t *testing.T) {
	source := `<body><div class="page"><p>План</p></div><div class="page"><p/></div></body>`
	report, err := readPDFPages(t.Context(), source, Input{}, nil, func(_ context.Context, page int) (string, error) {
		if page != 2 {
			t.Fatalf("unexpected page %d", page)
		}
		return "Срок кредита: 33 месяца", nil
	})
	if err != nil || report.ExtractedText != "План\nСрок кредита: 33 месяца" {
		t.Fatal(report, err)
	}
}

func TestConfirmUncertainVisionCodeFromSamePDFLine(t *testing.T) {
	const native = `<html><body><div class="page"><img src="embedded:image0.jpg"/></div></body></html>`
	for _, tc := range []struct{ name, ocr, expected, check string }{
		{"confirmed", "Цель кредита: WORKING_CAPITAL", "Цель кредита: WORKING_CAPITAL", "scan_code_verified"},
		{"other purpose", "Цель кредита: INVESTMENT", "Цель кредита: WORKING CAPITAL", "model_conflict_purpose"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var xml string
				switch requests.Add(1) {
				case 1:
					if r.Header.Get("X-Tika-PDFOcrStrategy") != "no_ocr" || r.Header.Get("X-Tika-OCRskipOcr") != "true" {
						t.Error("OCR ran before vision")
					}
					xml = native
				case 2:
					if r.Header.Get("X-Tika-PDFOcrStrategy") != "ocr_only" {
						t.Error("missing independent OCR")
					}
					xml = "<html><body><p>" + tc.ocr + "</p></body></html>"
				default:
					t.Error("unexpected extra reading")
				}
				_ = json.NewEncoder(w).Encode([]map[string]string{{"X-TIKA:content": xml}})
			}))
			defer srv.Close()
			report, err := ReadPDF(t.Context(), []byte("%PDF"), Input{DocumentType: "BUSINESS_PLAN"}, srv.URL, func(context.Context, int) (string, error) {
				return "Цель кредита: WORKING CAPITAL", nil
			})
			if err != nil || report.ExtractedText != tc.expected || len(report.Checks) != 2 || report.Checks[1].Code != tc.check {
				t.Fatal(report, err)
			}
		})
	}
}
