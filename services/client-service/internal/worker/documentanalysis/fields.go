package documentanalysis

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantrpc"
	parser "github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	assistantpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

const (
	checkUnknown  = "unknown"
	maxChunkLines = 100
	maxChunkBytes = 6000
	// The RPC accepts quotes up to 180 Unicode code points plus nearby labels.
	overlapBytes = 1024
)

var fieldLabels = map[string]string{
	"inn": "ИНН", "owner": "Владелец", "purpose": "Цель", "currency": "Валюта", "amount": "Запрошенная сумма",
	"term": "Срок", "revenue": "Выручка", "profit": "Прибыль",
}

type documentChunk struct {
	lines  []string
	source []lineFragment
}

type lineFragment struct {
	number, start int
	continued     bool
}

// Feed each bounded request as soon as it is ready, including for a source line
// larger than the read buffer. Consecutive fragments overlap to keep complete quotes.
func readDocumentChunks(ctx context.Context, src io.Reader, visit func(documentChunk) error) error {
	reader := bufio.NewReaderSize(src, 2*maxChunkBytes)
	var chunk documentChunk
	used, number, offset := 0, 1, 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Consume complete buffered lines before fetching more source bytes.
		window, err := reader.Peek(min(reader.Buffered(), maxChunkBytes))
		end := bytes.IndexByte(window, '\n')
		if end < 0 && len(window) < maxChunkBytes {
			window, err = reader.Peek(maxChunkBytes)
			end = bytes.IndexByte(window, '\n')
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(window) == 0 {
			break
		}
		continued := end < 0 && err == nil
		if continued {
			end = fragmentEnd(window)
		} else if end < 0 {
			end = len(window)
		}
		if !utf8.Valid(window[:end]) || (continued && end <= overlapBytes) {
			return errors.New("invalid UTF-8 in document transcript")
		}
		if len(bytes.TrimSpace(window[:end])) > 0 {
			if len(chunk.lines) == maxChunkLines || used+end+1 > maxChunkBytes {
				if err := visit(chunk); err != nil {
					return err
				}
				chunk = documentChunk{}
				used = 0
			}
			chunk.lines = append(chunk.lines, string(window[:end]))
			chunk.source = append(chunk.source, lineFragment{number: number, start: offset, continued: continued})
			used += end + 1
		}
		var advance int
		if continued {
			advance = end - overlapBytes
			for !utf8.RuneStart(window[advance]) {
				advance++
			}
			offset += advance
		} else {
			advance = min(end+1, len(window))
			offset = 0
			number++
		}
		if _, err := reader.Discard(advance); err != nil {
			return err
		}
	}
	if len(chunk.lines) > 0 {
		return visit(chunk)
	}
	return nil
}

func fragmentEnd(window []byte) int {
	end := len(window) - 1
	for end > 0 && !utf8.RuneStart(window[end]) {
		end--
	}
	if space := bytes.LastIndexAny(window[:end], " \t"); space > end/2 {
		return space + 1
	}
	return end
}

type parseChunkRPC func(context.Context, *assistantpb.ParseDocumentRequest, ...grpc.CallOption) (*assistantpb.ParseDocumentResponse, error)

type fieldEvidence struct {
	field        parser.Field
	firstLine    int
	conflictLine int
	ambiguous    bool
}

// Discard a quote at an artificial cut: it may be part of a longer number or name.
// The overlapping neighbor can supply the complete quote with its surrounding text.
func (c documentChunk) supports(n int, value string) bool {
	fragment := c.lines[n]
	ref := c.source[n]
	if ref.start > 0 {
		fragment = strings.TrimLeft(fragment, " \t")
		_, size := utf8.DecodeRuneInString(fragment)
		fragment = fragment[size:]
	}
	if ref.continued {
		fragment = strings.TrimRight(fragment, " \t")
		_, size := utf8.DecodeLastRuneInString(fragment)
		fragment = fragment[:len(fragment)-size]
	}
	return strings.Contains(fragment, value)
}

// Group different spellings of the same exact decimal while retaining the source text.
func compareValue(key, value string) string {
	switch key {
	case "amount", "profit", "revenue":
		value = strings.Join(strings.Fields(value), "")
		value = strings.ReplaceAll(value, ",", ".")
		if strings.Contains(value, ".") {
			value = strings.TrimSuffix(strings.TrimRight(value, "0"), ".")
		}
	}
	return value
}

func (w *Worker) parseFields(ctx context.Context, report *parser.Report) error {
	conn, err := assistantrpc.Dial(w.assistantTarget)
	if err != nil {
		return err
	}
	defer conn.Close()
	return parseDocumentChunksWithConcurrency(ctx, report, assistantpb.NewAssistantServiceClient(conn).ParseDocument, w.documentChunkConcurrency)
}

type pendingChunk struct {
	source documentChunk
	reply  *assistantpb.ParseDocumentResponse
	done   chan struct{}
}

func parseDocumentChunksWithConcurrency(ctx context.Context, report *parser.Report, call parseChunkRPC, limit int) error {
	var text io.Reader = strings.NewReader(report.ExtractedText)
	if report.OpenText != nil {
		src, err := report.OpenText()
		if err != nil {
			return err
		}
		defer src.Close()
		text = src
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	fields := make(map[string]fieldEvidence)
	limit = max(1, limit)
	var pending []*pendingChunk
	// Read-ahead and retained replies are bounded even when the first request is slow.
	// Only this goroutine merges evidence, always in the order of the original text.
	mergeOldest := func() {
		p := pending[0]
		pending = pending[1:]
		<-p.done
		if p.reply != nil {
			mergeChunk(fields, p.source, p.reply)
		}
	}
	err := readDocumentChunks(ctx, text, func(chunk documentChunk) error {
		if len(pending) == limit {
			mergeOldest()
		}
		if err := context.Cause(ctx); err != nil {
			return err
		}
		p := &pendingChunk{source: chunk, done: make(chan struct{})}
		pending = append(pending, p)
		go func() {
			defer close(p.done)
			modelCtx, stop := context.WithTimeout(ctx, 50*time.Second)
			defer stop()
			reply, err := call(modelCtx, &assistantpb.ParseDocumentRequest{Lines: chunk.lines})
			if err != nil {
				cancel(err)
				return
			}
			if reply.GetModelVersion() != "qwen2.5:7b" {
				cancel(errors.New("unexpected document parser model"))
				return
			}
			p.reply = reply
		}()
		return nil
	})
	if err != nil {
		cancel(err)
	}
	for len(pending) > 0 {
		mergeOldest()
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	publishFields(report, fields)
	return nil
}

// Keep the exact source for each accepted value across all independent model calls.
func mergeChunk(fields map[string]fieldEvidence, chunk documentChunk, reply *assistantpb.ParseDocumentResponse) {
	for _, key := range reply.GetAmbiguousKeys() {
		if _, ok := fieldLabels[key]; ok {
			e := fields[key]
			e.ambiguous = true
			fields[key] = e
		}
	}
	for _, f := range reply.GetFields() {
		label := fieldLabels[f.GetKey()]
		n := int(f.GetLine())
		if label == "" || n < 1 || n > len(chunk.lines) || f.GetValue() == "" || !chunk.supports(n-1, f.GetValue()) {
			continue
		}
		line := chunk.source[n-1].number
		e := fields[f.Key]
		if e.firstLine == 0 {
			e.firstLine = line
			e.field = parser.Field{Key: f.Key, Label: label, Value: f.Value, Source: fmt.Sprintf("Строка %d", line), Raw: chunk.lines[n-1]}
		} else if compareValue(f.Key, e.field.Value) != compareValue(f.Key, f.Value) && !e.ambiguous {
			e.ambiguous = true
			e.conflictLine = line
		}
		fields[f.Key] = e
	}
}

// Publish only when every chunk succeeded, including on the final retry.
func publishFields(report *parser.Report, fields map[string]fieldEvidence) {
	// A literal match in a transcription cannot clear a conflict found while
	// comparing that transcription to the image. Keep the original source/check.
	for _, check := range report.Checks {
		if key, ok := strings.CutPrefix(check.Code, "model_conflict_"); ok {
			delete(fields, key)
		}
	}
	var found []parser.Field
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		e := fields[key]
		if e.ambiguous {
			check := parser.Check{Code: "model_conflict_" + key, Label: fieldLabels[key], Status: checkUnknown, Message: "Значение поля неоднозначно. Сверьте его по оригиналу."}
			if e.conflictLine > 0 {
				check.Source = fmt.Sprintf("Строка %d, Строка %d", e.firstLine, e.conflictLine)
			}
			report.Checks = append(report.Checks, check)
		} else {
			found = append(found, e.field)
		}
	}
	slices.SortStableFunc(found, func(a, b parser.Field) int { return fields[a.Key].firstLine - fields[b.Key].firstLine })
	report.Fields = append(report.Fields, found...)
	check := parser.Check{Code: "qwen_fields", Label: "Разбор реквизитов", Status: "passed", Message: "Реквизиты извлечены с указанием исходных строк."}
	if len(found) == 0 {
		check.Status = checkUnknown
		check.Message = "В прочитанном тексте не удалось однозначно выделить реквизиты."
	}
	report.Checks = append(report.Checks, check)
}
