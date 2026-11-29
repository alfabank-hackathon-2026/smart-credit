package documentanalysis

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type pdfPartParser func(data []byte, firstPage int) (Report, error)

// Poppler isolates the original pages so the extractor's HTTP budget only applies
// to one page. Keep only the current page and its transcription in memory.
func processPDFPages(ctx context.Context, data []byte, input Input, parse pdfPartParser) (Report, error) {
	if input.ScratchDir == "" {
		return parse(data, 1)
	}
	dir, err := os.MkdirTemp(input.ScratchDir, "pdf-")
	if err != nil {
		return Report{}, err
	}
	source := filepath.Join(dir, "source.pdf")
	if err := os.WriteFile(source, data, 0o600); err != nil {
		return Report{}, err
	}
	count, err := pdfPageCount(ctx, source)
	if err != nil {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		// Tika can still read some protected originals and development hosts without Poppler.
		count = 1
	}
	transcript, err := os.CreateTemp(dir, "transcript-")
	if err != nil {
		return Report{}, err
	}
	defer transcript.Close()
	pages := pdfTranscript{out: bufio.NewWriter(transcript), path: transcript.Name()}
	for page := 1; page <= count; page++ {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		part := data
		if count > 1 {
			part, err = splitPDFPage(ctx, source, dir, page)
			if err != nil {
				if ctx.Err() != nil {
					return Report{}, ctx.Err()
				}
				// A file can expose its page count while disallowing page export.
				// Restart from the original so no partial page set is published.
				whole, readErr := parse(data, 1)
				if readErr != nil || whole.ExtractedText == "" {
					return whole, readErr
				}
				if err := transcript.Truncate(0); err != nil {
					return Report{}, err
				}
				if _, err := transcript.Seek(0, io.SeekStart); err != nil {
					return Report{}, err
				}
				pages = pdfTranscript{out: bufio.NewWriter(transcript), path: transcript.Name()}
				if err := pages.append(whole); err != nil {
					return Report{}, err
				}
				return pages.finish(input)
			}
		}
		report, err := parse(part, page)
		if err != nil {
			return Report{}, err
		}
		if report.ExtractedText == "" {
			if count == 1 {
				return report, nil
			}
			if containsCheck(report.Checks, "empty_page") {
				continue
			}
			return Report{}, errors.New("missing PDF page transcription")
		}
		if err := pages.append(report); err != nil {
			return Report{}, err
		}
	}
	return pages.finish(input)
}

type pdfTranscript struct {
	out                  *bufio.Writer
	path                 string
	total, lines         int
	scan, vision, formal bool
	checks               []Check
}

func (p *pdfTranscript) append(report Report) error {
	p.scan = p.scan || hasOCRCheck(report)
	p.vision = p.vision || containsCheck(report.Checks, "qwen_vision")
	p.formal = p.formal || (report.Format != "" && report.Format != tikaFormat)
	for _, check := range report.Checks {
		if !strings.HasPrefix(check.Code, "model_conflict_") && check.Code != "scan_code_verified" {
			continue
		}
		if containsCheck(p.checks, check.Code) {
			continue
		}
		if ref, ok := strings.CutPrefix(check.Source, "Строка "); ok {
			if n, err := strconv.Atoi(ref); err == nil {
				check.Source = "Строка " + strconv.Itoa(p.lines+n)
			}
		}
		p.checks = append(p.checks, check)
	}
	if p.total > 0 {
		if err := p.out.WriteByte('\n'); err != nil {
			return err
		}
		p.total++
	}
	n, err := p.out.WriteString(report.ExtractedText)
	p.total += n
	p.lines += strings.Count(report.ExtractedText, "\n") + 1
	return err
}

func (p *pdfTranscript) finish(input Input) (Report, error) {
	if err := p.out.Flush(); err != nil {
		return Report{}, err
	}
	imageText := p.scan || p.vision
	r := genericExtraction(tikaFormat, imageText)
	if p.total <= inlineTextBytes || (p.formal && !imageText) {
		body, err := os.ReadFile(p.path)
		if err != nil {
			return Report{}, err
		}
		r = extractedReport(string(body), input, tikaFormat, imageText)
	}
	if p.total > inlineTextBytes && r.Format == tikaFormat {
		r.ExtractedText = ""
		path := p.path
		r.OpenText = func() (io.ReadCloser, error) { return os.Open(path) }
	}
	if p.vision {
		if p.scan {
			r.Checks = append(r.Checks, visionCheck())
		} else {
			markVision(&r)
		}
	}
	r.Checks = append(r.Checks, p.checks...)
	return r, nil
}

func containsCheck(checks []Check, code string) bool {
	for _, c := range checks {
		if c.Code == code {
			return true
		}
	}
	return false
}

func pdfPageCount(ctx context.Context, source string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdfinfo", source)
	cmd.Env = []string{"LC_ALL=C"}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	count := 0
	// Ignore user metadata, including very long lines. Only a unique Pages field is usable.
	reader := bufio.NewReader(stdout)
	for {
		line, prefix, err := reader.ReadLine()
		if !prefix && strings.HasPrefix(string(line), "Pages:") {
			value, parseErr := strconv.Atoi(strings.TrimSpace(string(line[len("Pages:"):])))
			if parseErr != nil || value < 1 || count != 0 {
				cancel()
				_ = cmd.Wait()
				return 0, errors.New("invalid PDF page count")
			}
			count = value
		}
		for prefix && err == nil {
			_, prefix, err = reader.ReadLine()
		}
		if err != nil {
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, errors.New("missing PDF page count")
	}
	return count, nil
}

func splitPDFPage(ctx context.Context, source, dir string, page int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	n := strconv.Itoa(page)
	cmd := exec.CommandContext(ctx, "pdfseparate", "-f", n, "-l", n, source, filepath.Join(dir, "part-%d.pdf"))
	cmd.Env = []string{"LC_ALL=C"}
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "part-"+n+".pdf")
	defer os.Remove(path)
	return os.ReadFile(path)
}
