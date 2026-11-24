package telemetry

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestConfiguredLevelFiltersBothOutputs(t *testing.T) {
	level, err := ParseLogLevel(" warn ")
	if err != nil || level != slog.LevelWarn {
		t.Fatalf("configured level = %v, error = %v", level, err)
	}
	var stdout, exported bytes.Buffer
	logger := slog.New(logHandler{level: level, next: slog.NewMultiHandler(
		slog.NewJSONHandler(&stdout, nil), slog.NewJSONHandler(&exported, nil),
	)}).With("component", "http", "entity", "application")
	logger.Info("filtered")
	logger.Warn("visible")
	for _, output := range []string{stdout.String(), exported.String()} {
		if strings.Contains(output, "filtered") || !strings.Contains(output, "visible") ||
			!strings.Contains(output, `"entity":"application"`) {
			t.Fatalf("unexpected log output: %s", output)
		}
	}
	if _, err := ParseLogLevel("verbose"); err == nil {
		t.Fatal("expected an invalid LOG_LEVEL error")
	}
}
