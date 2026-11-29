package documentanalysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/local"

	parser "github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	assistantpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func parseDocumentChunks(ctx context.Context, report *parser.Report, call parseChunkRPC) error {
	return parseDocumentChunksWithConcurrency(ctx, report, call, 1)
}

func collectChunks(t *testing.T, text string) []documentChunk {
	t.Helper()
	var chunks []documentChunk
	err := readDocumentChunks(t.Context(), strings.NewReader(text), func(chunk documentChunk) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return chunks
}

func TestDocumentChunksCoverSource(t *testing.T) {
	lines := []string{"", strings.Repeat("Длинная строка с кириллицей ", 800) + "Конец", "", "Сумма кредита: 765000 RUB"}
	chunks := collectChunks(t, strings.Join(lines, "\n"))
	if len(chunks) < 2 {
		t.Fatal("expected multiple requests")
	}
	next := 0
	for _, chunk := range chunks {
		size := 0
		for j, s := range chunk.lines {
			size += len(s) + 1
			if !utf8.ValidString(s) || len(s) == 0 {
				t.Fatal("invalid fragment")
			}
			i, start := chunk.source[j].number, chunk.source[j].start
			if !strings.HasPrefix(lines[i-1][start:], s) {
				t.Fatalf("wrong line %d", i)
			}
			if i == 2 {
				if start > next {
					t.Fatal("gap in source line")
				}
				next = max(next, start+len(s))
			}
		}
		if size > maxChunkBytes || len(chunk.lines) > maxChunkLines {
			t.Fatal("oversized RPC")
		}
	}
	last := chunks[len(chunks)-1].source
	if next != len(lines[1]) || last[len(last)-1].number != 4 {
		t.Fatal("tail not read")
	}
}

func TestIgnoreTruncatedMoneyAtFragmentBoundary(t *testing.T) {
	const amount = "7654321"
	// An unusually long token forces a cut within the number.
	line := strings.Repeat("x", maxChunkBytes-4) + ":" + amount + " RUB"
	lines := []string{line}
	chunks := collectChunks(t, strings.Join(lines, "\n"))
	if len(chunks) != 2 {
		t.Fatalf("unexpected chunk count: %d", len(chunks))
	}
	if chunks[0].supports(0, "76") || !chunks[1].supports(0, amount) {
		t.Fatal("published a clipped quote or lost the complete amount")
	}
}

func TestWholeDocumentFieldEvidence(t *testing.T) {
	lines := make([]string, 0, 220)
	for i := range 220 {
		lines = append(lines, fmt.Sprintf("Раздел %03d", i))
	}
	lines[0] = "Сумма кредита: 1 000,00"
	lines[19] = "Валюта: RUB"
	lines[111] = "Сумма кредита: 1000"
	lines[160] = "Валюта: USD"
	lines[218] = "Срок: 24 месяца"
	lines[219] = "Прибыль: 1000"
	makeCall := func(failTail bool) parseChunkRPC {
		return func(ctx context.Context, r *assistantpb.ParseDocumentRequest, _ ...grpc.CallOption) (*assistantpb.ParseDocumentResponse, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("missing batch deadline")
			}
			result := &assistantpb.ParseDocumentResponse{ModelVersion: "qwen2.5:7b"}
			for i, line := range r.Lines {
				key, value := "", ""
				switch line {
				case lines[0]:
					key, value = "amount", "1 000,00"
				case lines[19]:
					key, value = "currency", "RUB"
				case lines[111]:
					key, value = "amount", "1000"
					result.AmbiguousKeys = []string{"profit"}
				case lines[160]:
					key, value = "currency", "USD"
				case lines[218]:
					key, value = "term", "24"
					if failTail {
						return nil, errors.New("model unavailable")
					}
				case lines[219]:
					key, value = "profit", "1000"
				}
				if key != "" {
					result.Fields = append(result.Fields, &assistantpb.DocumentField{Key: key, Value: value, Line: uint32(i + 1)})
				}
			}
			return result, nil
		}
	}
	report := parser.Report{ExtractedText: strings.Join(lines, "\n")}
	if err := parseDocumentChunks(t.Context(), &report, makeCall(true)); err == nil || len(report.Fields) != 0 || len(report.Checks) != 0 {
		t.Fatal("partial attempt leaked")
	}
	if err := parseDocumentChunks(t.Context(), &report, makeCall(false)); err != nil {
		t.Fatal(err)
	}
	if len(report.Fields) != 2 || report.Fields[0].Source != "Строка 1" || report.Fields[1].Key != "term" || report.Fields[1].Source != "Строка 219" {
		t.Fatalf("unexpected fields: %+v", report.Fields)
	}
	for _, code := range []string{"model_conflict_currency", "model_conflict_profit", "qwen_fields"} {
		if !slices.ContainsFunc(report.Checks, func(c parser.Check) bool { return c.Code == code }) {
			t.Fatalf("missing check %s in %+v", code, report.Checks)
		}
	}
}

func TestParallelChunksKeepFirstSourceAndBoundReadAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const first = "Сумма кредита: 1 000,00 RUB"
		const second = "Сумма кредита: 1000 USD"
		const last = "Срок кредита: 47 месяцев"
		filler := strings.Repeat("Строка\n", maxChunkLines-1)
		report := parser.Report{ExtractedText: first + "\n" + filler + second + "\n" + filler + last}
		releaseFirst := make(chan struct{})
		var started atomic.Int32
		call := func(ctx context.Context, req *assistantpb.ParseDocumentRequest, _ ...grpc.CallOption) (*assistantpb.ParseDocumentResponse, error) {
			started.Add(1)
			result := &assistantpb.ParseDocumentResponse{ModelVersion: "qwen2.5:7b"}
			switch req.Lines[0] {
			case first:
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				result.Fields = []*assistantpb.DocumentField{{Key: "amount", Line: 1, Value: "1 000,00"}, {Key: "currency", Line: 1, Value: "RUB"}}
			case second:
				result.Fields = []*assistantpb.DocumentField{{Key: "amount", Line: 1, Value: "1000"}, {Key: "currency", Line: 1, Value: "USD"}}
			case last:
				result.Fields = []*assistantpb.DocumentField{{Key: "term", Line: 1, Value: "47"}}
			}
			return result, nil
		}
		done := make(chan error, 1)
		go func() { done <- parseDocumentChunksWithConcurrency(t.Context(), &report, call, 2) }()
		synctest.Wait()
		if n := started.Load(); n != 2 {
			t.Errorf("started %d chunks while the first was outstanding, want 2", n)
		}
		close(releaseFirst)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if len(report.Fields) != 2 || report.Fields[0].Raw != first || report.Fields[1].Source != "Строка 201" || report.Fields[1].Value != "47" {
			t.Fatalf("wrong ordered evidence: %+v", report.Fields)
		}
		if len(report.Checks) == 0 || report.Checks[0].Code != "model_conflict_currency" || report.Checks[0].Source != "Строка 1, Строка 101" {
			t.Fatalf("wrong conflict source: %+v", report.Checks)
		}
	})
}

func TestParallelChunkFailureCancelsAndJoinsOutstandingCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original := parser.Check{Code: "extraction"}
		report := parser.Report{ExtractedText: "first\n" + strings.Repeat("line\n", maxChunkLines-1) + "last", Checks: []parser.Check{original}}
		firstStarted := make(chan struct{})
		var firstFinished atomic.Bool
		failure := errors.New("inference refused")
		call := func(ctx context.Context, req *assistantpb.ParseDocumentRequest, _ ...grpc.CallOption) (*assistantpb.ParseDocumentResponse, error) {
			if req.Lines[0] == "first" {
				close(firstStarted)
				<-ctx.Done()
				firstFinished.Store(true)
				return nil, ctx.Err()
			}
			<-firstStarted
			return nil, failure
		}
		err := parseDocumentChunksWithConcurrency(t.Context(), &report, call, 2)
		if !errors.Is(err, failure) || !firstFinished.Load() || len(report.Fields) != 0 || !slices.Equal(report.Checks, []parser.Check{original}) {
			t.Fatalf("incomplete rollback: err=%v, joined=%t, fields=%+v checks=%+v", err, firstFinished.Load(), report.Fields, report.Checks)
		}
	})
}

type tailParser struct {
	assistantpb.UnimplementedAssistantServiceServer
}

func (tailParser) ParseDocument(_ context.Context, req *assistantpb.ParseDocumentRequest) (*assistantpb.ParseDocumentResponse, error) {
	reply := &assistantpb.ParseDocumentResponse{ModelVersion: "qwen2.5:7b"}
	for i, line := range req.Lines {
		if strings.Contains(line, "19 месяцев") {
			reply.Fields = append(reply.Fields, &assistantpb.DocumentField{Key: "term", Line: uint32(i + 1), Value: "19"})
		}
	}
	return reply, nil
}

func TestLastAttemptStillRunsModel(t *testing.T) {
	// Keep the UDS path short, including on macOS.
	dir, err := os.MkdirTemp("/tmp", "sc-doc-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(local.NewCredentials()))
	assistantpb.RegisterAssistantServiceServer(server, tailParser{})
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()

	// A short caller deadline on a retry must still allow every batch to run.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	w := New(nil, nil).WithAssistant("unix:" + socket)
	data := []byte(strings.Repeat("Раздел\n", 210) + "Срок кредита: 19 месяцев")
	r, err := w.analyzeOriginal(ctx, data, parser.Input{ContentType: "text/plain", DocumentType: "BUSINESS_PLAN"}, maxAttempts)
	if err != nil || len(r.Fields) != 1 || r.Fields[0].Source != "Строка 211" || r.Fields[0].Value != "19" {
		t.Fatalf("last attempt: report=%+v err=%v", r, err)
	}
}

func TestStreamedTextUsesBoundedEvidence(t *testing.T) {
	const tail = "Срок кредита: 19 месяцев"
	text := strings.Repeat("Строка отчёта\n", 6000) + strings.Repeat("фрагмент ", 2400) + tail
	path := filepath.Join(t.TempDir(), "transcript.txt")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	report := parser.Report{OpenText: func() (io.ReadCloser, error) { return os.Open(path) }}
	seen := 0
	err := parseDocumentChunks(t.Context(), &report, func(ctx context.Context, req *assistantpb.ParseDocumentRequest, _ ...grpc.CallOption) (*assistantpb.ParseDocumentResponse, error) {
		seen++
		return (tailParser{}).ParseDocument(ctx, req)
	})
	if err != nil || seen < 60 || len(report.Fields) != 1 || report.ExtractedText != "" {
		t.Fatalf("streamed output: seen=%d fields=%+v err=%v", seen, report.Fields, err)
	}
	f := report.Fields[0]
	if f.Source != "Строка 6001" || len(f.Raw) >= maxChunkBytes || !strings.Contains(f.Raw, tail) {
		t.Fatalf("wrong tail citation: %s (%d bytes)", f.Source, len(f.Raw))
	}
	inline, err := restoreInlineText(t.Context(), report)
	if err != nil || inline.OpenText != nil || inline.ExtractedText != text {
		t.Fatal("fallback did not retain the complete transcript", err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := restoreInlineText(cancelled, report); !errors.Is(err, context.Canceled) {
		t.Fatal("fallback ignored cancellation", err)
	}
}

func TestChunkReaderStopsAtFirstError(t *testing.T) {
	text := strings.Repeat("Раздел\n", 40000)
	source := &io.LimitedReader{R: strings.NewReader(text), N: int64(len(text))}
	stop := errors.New("model error")
	err := readDocumentChunks(t.Context(), source, func(documentChunk) error { return stop })
	if !errors.Is(err, stop) || int64(len(text))-source.N > 2*maxChunkBytes {
		t.Fatalf("consumed past the failed batch: bytes=%d err=%v", int64(len(text))-source.N, err)
	}
}

func TestVisualConflictSurvivesFieldExtraction(t *testing.T) {
	const text = "Цель кредита: WORKING CAPITAL\nВалюта: RUB\nСрок кредита: 15 месяцев"
	check := parser.Check{Code: "model_conflict_purpose", Status: "unknown", Source: "Строка 1"}
	report := parser.Report{ExtractedText: text, Checks: []parser.Check{check}}
	call := func(context.Context, *assistantpb.ParseDocumentRequest, ...grpc.CallOption) (*assistantpb.ParseDocumentResponse, error) {
		return &assistantpb.ParseDocumentResponse{ModelVersion: "qwen2.5:7b", Fields: []*assistantpb.DocumentField{
			{Key: "purpose", Line: 1, Value: "WORKING CAPITAL"}, {Key: "currency", Line: 2, Value: "RUB"}, {Key: "term", Line: 3, Value: "15"},
		}}, nil
	}
	if err := parseDocumentChunks(t.Context(), &report, call); err != nil {
		t.Fatal(err)
	}
	if len(report.Fields) != 2 || report.Fields[0].Key != "currency" || report.Fields[1].Key != "term" ||
		len(report.Checks) != 2 || report.Checks[0] != check || report.Checks[1].Code != "qwen_fields" {
		t.Fatalf("visual check discarded or duplicated: %+v", report)
	}
}

func TestOCRFallbackPreservesVisualConflict(t *testing.T) {
	const code = "model_conflict_purpose"
	const originalText = "Цель: WORKING CAPITAL"
	old := parser.Report{ExtractedText: originalText, Checks: []parser.Check{
		{Code: code, Label: "Цель кредита", Status: "unknown", Source: "Строка 1"},
	}}
	for _, tc := range []struct {
		name, text, want, source string
		spooled                  bool
	}{
		{"unchanged inline transcript", originalText, originalText, "Строка 1", false},
		{"replaced inline transcript", "Бизнес-план\nЦель: INVESTMENT", "Бизнес-план\nЦель: INVESTMENT", "", false},
		{"empty OCR keeps original file and its citation", "", originalText, "Строка 1", true},
		{"replacement of spooled source clears old citation", originalText, originalText, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := old
			if tc.spooled {
				path := filepath.Join(t.TempDir(), "text")
				if err := os.WriteFile(path, []byte(originalText), 0o600); err != nil {
					t.Fatal(err)
				}
				original.ExtractedText = ""
				original.OpenText = func() (io.ReadCloser, error) { return os.Open(path) }
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode([]map[string]string{{"X-TIKA:content": "<html><body><p>" + tc.text + "</p></body></html>"}})
			}))
			defer server.Close()
			w := New(nil, nil).WithExtractor(server.URL)
			r, err := w.fallbackDocument(t.Context(), []byte("%PDF-1.7"), parser.Input{ContentType: "application/pdf"}, original)
			if err != nil {
				t.Fatal(err)
			}
			if tc.spooled && tc.text == "" && r.OpenText == nil {
				t.Fatal("empty OCR replaced the saved original")
			}
			r, err = restoreInlineText(t.Context(), r)
			pos := slices.IndexFunc(r.Checks, func(c parser.Check) bool { return c.Code == code })
			if err != nil || pos == -1 || r.Checks[pos].Source != tc.source || r.ExtractedText != tc.want {
				t.Fatalf("lost conflict or retained a stale line: %+v, %v", r, err)
			}
		})
	}
}
