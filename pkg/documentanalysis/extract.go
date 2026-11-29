package documentanalysis

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Small transcripts can travel inline. Larger transcripts are processed in full.
const (
	ocrOnlyStrategy = "ocr_only"
	inlineTextBytes = 100000
	plainMedia      = "text/plain"
	csvMedia        = "text/csv"
	tikaFormat      = "Apache Tika"
	ocrCheck        = "ocr"
)

var extractorHTTP = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

func extractedReport(text string, input Input, format string, ocr bool) Report {
	text = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	r := Report{Format: format, State: statePartial, Fields: []Field{}, Checks: []Check{}}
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
	r = genericExtraction(format, ocr)
	r.ExtractedText = text
	return r
}

func genericExtraction(format string, ocr bool) Report {
	r := Report{Format: format, State: statePartial, Fields: []Field{}, Checks: []Check{}}
	if ocr {
		r.unknown(ocrCheck, "Распознавание скана", "Текст распознан по изображению. Сверьте цифры с оригиналом.")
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
		// Uploaders can legitimately identify a CSV as plain text.
		if text, ok := csvText(data); ok {
			return extractedReport(text, input, "document-text", false), nil
		}
		return extractedReport(string(data), input, "document-text", false), nil
	}
	if extractorURL == "" {
		return report, nil
	}
	first, err := extractWithTika(ctx, data, input, extractorURL, media, tikaOptions{})
	if err != nil || media != "application/pdf" || input.DocumentType != "BUSINESS_PLAN" || !hasOCRCheck(first) {
		return first, err
	}
	fields := uncertainScanCodes(first.ExtractedText)
	if len(fields) == 0 {
		return first, nil
	}
	// Leave time for the worker to persist the first reading if the optional pass stalls.
	budget := 15 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)-time.Second)
	}
	if budget <= 0 {
		return first, ctx.Err()
	}
	retryCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	second, err := extractWithTika(retryCtx, data, input, extractorURL, media, tikaOptions{reread: true})
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if err == nil && hasOCRCheck(second) {
		first.ExtractedText = reconcileScanCodes(first.ExtractedText, second.ExtractedText, fields)
	}
	return first, nil
}

func extractWithTika(ctx context.Context, data []byte, input Input, extractorURL, media string, options tikaOptions) (Report, error) {
	httpCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	req, err := tikaRequest(httpCtx, data, strings.TrimRight(extractorURL, "/")+"/rmeta/xml", "application/json", options)
	if err != nil {
		return Report{}, err
	}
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
		return extractXMLResponse(ctx, data, input, extractorURL, media, options)
	}
	var documents []map[string]json.RawMessage
	if err := json.Unmarshal(response, &documents); err != nil || len(documents) == 0 {
		return Report{}, errors.New("invalid extractor response")
	}
	root := documents[0]
	ocr := strings.HasPrefix(media, "image/") || options.strategy == ocrOnlyStrategy
	for key, value := range root {
		if strings.HasPrefix(key, "X-TIKA:EXCEPTION:") {
			if strings.Contains(key, "write_limit") {
				return extractXMLResponse(ctx, data, input, extractorURL, media, options)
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
	if options.page != nil {
		return readPDFPages(ctx, text, input, root, options.page)
	}
	body, scanned, err := tikaBody(text)
	if err != nil {
		return Report{}, err
	}
	return completedTikaReport(body, input, ocr || scanned, options.strategy == ocrOnlyStrategy && strings.Contains(text, `class="page"`)), nil
}

func tikaRequest(ctx context.Context, data []byte, endpoint, accept string, options tikaOptions) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", accept)
	req.Header.Set("X-Tika-OCRLanguage", "rus+eng")
	req.Header.Set("X-Tika-PDFOcrStrategy", "auto")
	req.Header.Set("X-Tika-Skip-Embedded", "true")
	req.Header.Set("writeLimit", "-1")
	if options.strategy != "" {
		req.Header.Set("X-Tika-PDFOcrStrategy", options.strategy)
	}
	if options.page != nil {
		req.Header.Set("X-Tika-PDFextractInlineImages", "true")
		req.Header.Set("X-Tika-OCRskipOcr", "true")
	}
	if options.reread {
		req.Header.Set("X-Tika-PDFOcrDPI", "150")
		req.Header.Set("X-Tika-OCRPageSegMode", "3")
	}
	return req, nil
}

// An oversized rmeta envelope or a Tika write-limit marker triggers a second,
// streaming root XHTML request. Dropping metadata must never drop body text.
func extractXMLResponse(ctx context.Context, data []byte, input Input, url, media string, options tikaOptions) (Report, error) {
	httpCtx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	req, err := tikaRequest(httpCtx, data, strings.TrimRight(url, "/")+"/tika", "text/xml", options)
	if err != nil {
		return Report{}, err
	}
	res, err := extractorHTTP.Do(req)
	if err != nil {
		return Report{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return Report{}, errors.New("incomplete extractor response")
	}
	reader := bufio.NewReader(res.Body)
	// Tika's text/xml writer declares XML 1.1. Its XHTML document body is
	// compatible with the Go XML decoder. Keep its strict structural checks.
	const decl = `<?xml version="1.1"`
	var xmlReader io.Reader = reader
	if prefix, _ := reader.Peek(len(decl)); string(prefix) == decl {
		if _, err := reader.Discard(len(decl)); err != nil {
			return Report{}, err
		}
		xmlReader = io.MultiReader(strings.NewReader(`<?xml version="1.0"`), reader)
	}
	if options.page != nil {
		return decodePDFPages(ctx, xmlReader, input, nil, options.page)
	}
	body, scanned, err := decodeTikaBody(xmlReader)
	if err != nil {
		return Report{}, err
	}
	return completedTikaReport(body, input, scanned || options.strategy == ocrOnlyStrategy || strings.HasPrefix(media, "image/"), options.strategy == ocrOnlyStrategy), nil
}

func completedTikaReport(text string, input Input, ocr, canBeBlank bool) Report {
	report := extractedReport(text, input, tikaFormat, ocr)
	if text == "" && canBeBlank {
		report.Checks[0].Code = "empty_page"
	}
	return report
}
