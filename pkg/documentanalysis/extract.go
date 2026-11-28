package documentanalysis

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Bound retained source text independently of the upload limit and the HTTP response budget.
const (
	maxExtractedBytes = 100000
	plainMedia        = "text/plain"
	csvMedia          = "text/csv"
	tikaFormat        = "Apache Tika"
)

var extractorHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

func extractionLimit() Report {
	r := Report{Fields: []Field{}, Checks: []Check{}}
	r.unknown("limit", "Объём текста", "Документ превышает лимит проверки. Приложите отдельную выписку за нужный период.")
	return r
}

func extractedReport(text string, input Input, format string, ocr bool) Report {
	text = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if len(text) > maxExtractedBytes {
		return extractionLimit()
	}
	r := Report{Format: format, State: "partial", Fields: []Field{}, Checks: []Check{}}
	if text == "" {
		r.unknown("extraction", "Чтение оригинала", "В файле не удалось извлечь читаемый текст. Приложите читаемую копию.")
		return r
	}
	if !ocr {
		if formal, ok := analyzeTable(text, input); ok {
			formal.ExtractedText = text
			return formal
		}
		plain := input
		plain.ContentType = plainMedia
		if formal := Analyze([]byte(text), plain); formal.Format != "" {
			formal.ExtractedText = text
			return formal
		}
	}
	r.ExtractedText = text
	if ocr {
		r.unknown("ocr", "Распознавание скана", "Текст распознан по изображению. Сверьте цифры с оригиналом.")
	} else {
		r.add("extraction", "Чтение оригинала", "passed", "Извлечён текст для сверки с заявкой.", "")
	}
	return r
}

func csvText(data []byte) (string, bool) {
	for _, sep := range []rune{',', ';', '\t'} {
		r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
		r.Comma = sep
		rows, err := r.ReadAll()
		if err != nil || len(rows) == 0 || len(rows[0]) < 2 {
			continue
		}
		var text strings.Builder
		for _, row := range rows {
			text.WriteString(strings.Join(row, " | "))
			text.WriteByte('\n')
		}
		return text.String(), true
	}
	return "", false
}

// AnalyzeDocument uses the formal profile directly when possible. The local Tika service
// interprets binary containers and reports when OCR was necessary. Only the root document
// is submitted for review; embedded attachments do not constitute a newer statement.
func AnalyzeDocument(ctx context.Context, data []byte, input Input, extractorURL string) (Report, error) {
	report := Analyze(data, input)
	if report.Format != "" || len(data) == 0 {
		return report, nil
	}
	media, _, _ := mime.ParseMediaType(input.ContentType)
	if media == "" || media == "application/octet-stream" {
		media, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	}
	if (media == plainMedia || media == csvMedia) && utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
		if len(data) > maxExtractedBytes {
			return extractionLimit(), nil
		}
		// Uploaders can legitimately identify a CSV as plain text.
		if text, ok := csvText(data); ok {
			return extractedReport(text, input, "document-text", false), nil
		}
		return extractedReport(string(data), input, "document-text", false), nil
	}
	if extractorURL == "" {
		return report, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, strings.TrimRight(extractorURL, "/")+"/rmeta/xml", bytes.NewReader(data))
	if err != nil {
		return Report{}, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Tika-OCRLanguage", "rus+eng")
	req.Header.Set("X-Tika-PDFOcrStrategy", "auto")
	req.Header.Set("X-Tika-Skip-Embedded", "true")
	req.Header.Set("writeLimit", "100000")
	res, err := extractorHTTP.Do(req)
	if err != nil {
		return Report{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnprocessableEntity || res.StatusCode == http.StatusUnsupportedMediaType {
		return extractedReport("", input, tikaFormat, false), nil
	}
	if res.StatusCode != http.StatusOK {
		return Report{}, errors.New("extractor unavailable")
	}
	const responseLimit = 1 << 20
	response, err := io.ReadAll(io.LimitReader(res.Body, responseLimit+1))
	if err != nil {
		return Report{}, err
	}
	if len(response) > responseLimit {
		return extractionLimit(), nil
	}
	var documents []map[string]json.RawMessage
	if err := json.Unmarshal(response, &documents); err != nil || len(documents) == 0 {
		return Report{}, errors.New("invalid extractor response")
	}
	root := documents[0]
	ocr := strings.HasPrefix(media, "image/")
	for key, value := range root {
		if strings.HasPrefix(key, "X-TIKA:EXCEPTION:") {
			if strings.Contains(key, "write_limit") {
				return extractionLimit(), nil
			}
			return extractedReport("", input, tikaFormat, false), nil
		}
		if strings.HasPrefix(key, "X-TIKA:Parsed-By") && bytes.Contains(value, []byte("TesseractOCRParser")) {
			ocr = true
		}
	}
	var text string
	if val, ok := root["X-TIKA:content"]; ok {
		if err := json.Unmarshal(val, &text); err != nil {
			return Report{}, err
		}
	}
	body, scanned, err := tikaBody(text)
	if err != nil {
		return Report{}, err
	}
	return extractedReport(body, input, tikaFormat, ocr || scanned), nil
}
