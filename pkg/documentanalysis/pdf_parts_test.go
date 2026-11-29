package documentanalysis

import (
	"bufio"
	"io"
	"os"
	"strings"
	"testing"
)

func TestLargePDFTranscriptKeepsTheLastPageAndAbsoluteSources(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "transcript-")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	pages := pdfTranscript{out: bufio.NewWriter(file), path: file.Name()}
	first := strings.Repeat("Проверены документы.\n", 7000) + "Заключение"
	if err := pages.append(extractedReport(first, Input{}, tikaFormat, false)); err != nil {
		t.Fatal(err)
	}
	tail := "Сумма кредита: 7643910 RUB\nСрок кредита: 47 месяцев"
	second := VisualReport(tail, Input{})
	second.Checks = append(second.Checks, Check{Code: "model_conflict_purpose", Source: "Строка 2", Status: statusUnknown})
	if err := pages.append(second); err != nil {
		t.Fatal(err)
	}
	report, err := pages.finish(Input{})
	if err != nil || report.OpenText == nil || report.ExtractedText != "" {
		t.Fatal("large transcript was truncated or inlined", err)
	}
	for i := 0; i < 2; i++ {
		r, err := report.OpenText()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || string(data) != first+"\n"+tail {
			t.Fatal("transcript does not match", err)
		}
	}
	if !containsCheck(report.Checks, "qwen_vision") || report.Checks[len(report.Checks)-1].Source != "Строка 7003" {
		t.Fatalf("wrong combined checks: %+v", report.Checks)
	}
}

func TestMixedVisionAndOCRPreserveBothOrigins(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "transcript-")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	pages := pdfTranscript{out: bufio.NewWriter(file), path: file.Name()}
	for _, report := range []Report{VisualReport("Лист 1", Input{}), extractedReport("Лист 2", Input{}, tikaFormat, true)} {
		if err := pages.append(report); err != nil {
			t.Fatal(err)
		}
	}
	report, err := pages.finish(Input{})
	if err != nil || report.ExtractedText != "Лист 1\nЛист 2" || !hasOCRCheck(report) || !containsCheck(report.Checks, "qwen_vision") {
		t.Fatal(report, err)
	}
}
