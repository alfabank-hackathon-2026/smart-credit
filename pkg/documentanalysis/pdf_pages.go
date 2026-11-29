package documentanalysis

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
)

type PageReader func(context.Context, int) (string, error)

type tikaOptions struct {
	strategy string
	reread   bool
	page     PageReader
}

// ReadPDF keeps searchable text and renders pages with images or without a text layer.
func ReadPDF(ctx context.Context, data []byte, input Input, url string, page PageReader) (Report, error) {
	return processPDFPages(ctx, data, input, func(pageData []byte, n int) (Report, error) {
		report, err := readPDFPart(ctx, pageData, input, url, func(ctx context.Context, index int) (string, error) {
			return page(ctx, n+index-1)
		})
		if (err != nil || report.ExtractedText == "") && ctx.Err() == nil {
			return ocrPDFPart(ctx, pageData, input, url)
		}
		return report, err
	})
}

func readPDFPart(ctx context.Context, data []byte, input Input, url string, page PageReader) (Report, error) {
	report, err := extractWithTika(ctx, data, input, url, "application/pdf", tikaOptions{strategy: "no_ocr", page: page})
	if err != nil || len(report.Checks) != 1 || report.Checks[0].Code != "qwen_vision" || input.DocumentType != "BUSINESS_PLAN" {
		return report, err
	}
	uncertain := uncertainScanCodes(report.ExtractedText)
	if len(uncertain) == 0 {
		return report, nil
	}
	second, err := ocrPDFPart(ctx, data, input, url)
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if err == nil && hasOCRCheck(second) {
		report.ExtractedText = reconcileScanCodes(report.ExtractedText, second.ExtractedText, uncertain)
	}
	remaining := uncertainScanCodes(report.ExtractedText)
	if len(remaining) < len(uncertain) {
		report.Checks = append(report.Checks, Check{Code: "scan_code_verified", Label: "Коды документа", Status: "passed", Message: "Написание кода подтверждено повторным распознаванием."})
	}
	for _, item := range []struct{ key, label string }{{currencyKey, currencyLabel}, {scanPurposeKey, "Цель кредита"}} {
		if line, ok := remaining[item.key]; ok {
			report.Checks = append(report.Checks, Check{Code: "model_conflict_" + item.key, Label: item.label, Status: statusUnknown, Source: "Строка " + strconv.Itoa(line.index+1), Message: "Написание кода не удалось подтвердить. Сверьте его с оригиналом."})
		}
	}
	return report, nil
}

// OCRPDF re-reads the original pages using the local Tesseract engine.
func OCRPDF(ctx context.Context, data []byte, input Input, url string) (Report, error) {
	return processPDFPages(ctx, data, input, func(pageData []byte, _ int) (Report, error) {
		return ocrPDFPart(ctx, pageData, input, url)
	})
}

func ocrPDFPart(ctx context.Context, data []byte, input Input, url string) (Report, error) {
	return extractWithTika(ctx, data, input, url, "application/pdf", tikaOptions{strategy: ocrOnlyStrategy, reread: true})
}

// VisualReport retains the manual-verification status for image-derived text.
func VisualReport(text string, input Input) Report {
	r := extractedReport(text, input, tikaFormat, true)
	markVision(&r)
	return r
}

func visionCheck() Check {
	return Check{Code: "qwen_vision", Label: "Чтение изображения", Status: statusUnknown, Message: "Текст прочитан по изображению. Сверьте реквизиты с оригиналом."}
}

func markVision(r *Report) {
	for i, check := range r.Checks {
		if check.Code == ocrCheck {
			r.Checks[i] = visionCheck()
		}
	}
}

func readPDFPages(ctx context.Context, source string, input Input, root map[string]json.RawMessage, read PageReader) (Report, error) {
	return decodePDFPages(ctx, strings.NewReader(source), input, root, read)
}

func decodePDFPages(ctx context.Context, source io.Reader, input Input, root map[string]json.RawMessage, read PageReader) (Report, error) {
	dec := xml.NewDecoder(source)
	var parts strings.Builder
	var declared string
	_ = json.Unmarshal(root["xmpTPg:NPages"], &declared)
	pages := 0
	visual := false
	inBody := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Report{}, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !inBody && start.Name.Local == "meta" {
			key := xmlAttribute(start, "name")
			if strings.HasPrefix(key, "X-TIKA:EXCEPTION:") {
				return Report{}, errors.New("incomplete PDF extraction")
			}
			if key == "xmpTPg:NPages" && declared == "" {
				declared = xmlAttribute(start, "content")
			}
		}
		if start.Name.Local == bodyElement {
			inBody = true
		}
		if !inBody || start.Name.Local != "div" {
			continue
		}
		if xmlAttribute(start, "class") != "page" {
			continue
		}
		pages++
		var section struct {
			XML string `xml:",innerxml"`
		}
		if err := dec.DecodeElement(&section, &start); err != nil {
			return Report{}, err
		}
		native, _, err := tikaBody("<body>" + section.XML + "</body>")
		if err != nil {
			return Report{}, err
		}
		if native == "" || strings.Contains(section.XML, "<img ") {
			transcript, err := read(ctx, pages)
			if err != nil {
				return Report{}, err
			}
			native = mergeTranscription(native, transcript)
			visual = true
		}
		if native != "" {
			if parts.Len() > 0 {
				parts.WriteByte('\n')
			}
			parts.WriteString(native)
		}
	}
	count, _ := strconv.Atoi(declared)
	if pages == 0 || count != 0 && pages != count || parts.Len() == 0 {
		return Report{}, errors.New("incomplete PDF pages")
	}
	if visual {
		return VisualReport(parts.String(), input), nil
	}
	return extractedReport(parts.String(), input, tikaFormat, false), nil
}

// Preserve native numbers and searchable captions on mixed pages.
func mergeTranscription(native, transcript string) string {
	if native == "" {
		return strings.TrimSpace(transcript)
	}
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(native, "\n") {
		seen[strings.TrimSpace(line)] = true
	}
	var merged strings.Builder
	merged.WriteString(native)
	for line := range strings.SplitSeq(transcript, "\n") {
		if line = strings.TrimSpace(line); line != "" && !seen[line] {
			merged.WriteByte('\n')
			merged.WriteString(line)
		}
	}
	return merged.String()
}
