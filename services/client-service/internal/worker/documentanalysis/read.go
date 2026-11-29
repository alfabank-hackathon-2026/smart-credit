package documentanalysis

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantrpc"
	parser "github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	assistantpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

const maxImageBytes = 3 << 20

func documentMedia(data []byte, input parser.Input) string {
	media, _, _ := mime.ParseMediaType(input.ContentType)
	if media == "" || media == "application/octet-stream" {
		media, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	}
	return media
}

func (w *Worker) readDocument(ctx context.Context, data []byte, input parser.Input) (parser.Report, error) {
	switch documentMedia(data, input) {
	case "application/pdf":
		if w.extractorURL != "" {
			return parser.ReadPDF(ctx, data, input, w.extractorURL, func(ctx context.Context, page int) (string, error) {
				if w.assistantTarget == "" {
					return "", errors.New("visual inference unavailable")
				}
				raster, err := renderPDFPage(ctx, data, page)
				if err != nil {
					return "", err
				}
				return w.readPage(ctx, raster)
			})
		}
	case "image/png", "image/jpeg":
		if w.assistantTarget != "" {
			transcript, err := w.readPage(ctx, data)
			if err == nil {
				return parser.VisualReport(transcript, input), nil
			}
			if ctx.Err() != nil {
				return parser.Report{}, ctx.Err()
			}
		}
	}
	return parser.AnalyzeDocument(ctx, data, input, w.extractorURL)
}

func (w *Worker) fallbackDocument(ctx context.Context, data []byte, input parser.Input, original parser.Report) (parser.Report, error) {
	for _, check := range original.Checks {
		if check.Code == "ocr" {
			return original, nil
		}
	}
	if w.extractorURL == "" {
		return original, nil
	}
	var recovered parser.Report
	var err error
	switch documentMedia(data, input) {
	case "application/pdf":
		recovered, err = parser.OCRPDF(ctx, data, input, w.extractorURL)
	case "image/png", "image/jpeg":
		recovered, err = parser.AnalyzeDocument(ctx, data, input, w.extractorURL)
	default:
		return original, nil
	}
	if err != nil || (recovered.OpenText == nil && recovered.ExtractedText == "" && (original.ExtractedText != "" || original.OpenText != nil)) {
		return original, err
	}
	// A different OCR reading does not resolve an already disputed visual field.
	// Line references belong to one transcription and may move between readings.
	for _, check := range original.Checks {
		if !strings.HasPrefix(check.Code, "model_conflict_") || slices.ContainsFunc(recovered.Checks, func(c parser.Check) bool { return c.Code == check.Code }) {
			continue
		}
		if recovered.OpenText != nil || original.OpenText != nil || recovered.ExtractedText != original.ExtractedText {
			check.Source = ""
		}
		recovered.Checks = append(recovered.Checks, check)
	}
	return recovered, nil
}

func renderPDFPage(ctx context.Context, data []byte, page int) ([]byte, error) {
	renderCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	n := strconv.Itoa(page)
	cmd := exec.CommandContext(renderCtx, "pdftoppm", "-f", n, "-l", n, "-singlefile", "-scale-to", "1800", "-jpeg", "-")
	cmd.Env = []string{"LANG=C"}
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	raster, err := io.ReadAll(io.LimitReader(output, maxImageBytes+1))
	if err != nil || len(raster) > maxImageBytes {
		cancel()
		_ = cmd.Wait()
		return nil, errors.New("could not render a bounded PDF page")
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return raster, nil
}

func (w *Worker) readPage(ctx context.Context, raster []byte) (string, error) {
	if len(raster) > maxImageBytes {
		return "", errors.New("image exceeds vision request size")
	}
	size, _, err := image.DecodeConfig(bytes.NewReader(raster))
	if err != nil || size.Width <= 0 || size.Height <= 0 || size.Width > 16_000_000/size.Height {
		return "", errors.New("unsupported image dimensions")
	}
	conn, err := assistantrpc.Dial(w.assistantTarget)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	pageCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	reply, err := assistantpb.NewAssistantServiceClient(conn).ReadDocumentPage(pageCtx, &assistantpb.DocumentPageRequest{Image: raster})
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(reply.GetText())
	if reply.GetModelVersion() != "qwen2.5vl:3b" || text == "" || strings.ContainsRune(text, 0) || len(text) > 24000 {
		return "", errors.New("invalid page transcription")
	}
	return text, nil
}
