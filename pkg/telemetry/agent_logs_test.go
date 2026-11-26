package telemetry

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

func TestAgentCorrelationFieldsSurviveSanitization(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(NewLogHandler(slog.NewJSONHandler(&output, nil))).With("assistance_id", "synthetic-assistance")
	logger.Info("assistance event processed", "correlation_id", "synthetic-correlation", "authorization", "synthetic-secret", "financial_payload", "synthetic-financials")
	text := output.String()
	for _, field := range []string{`"assistance_id":"synthetic-assistance"`, `"correlation_id":"synthetic-correlation"`} {
		if !strings.Contains(text, field) {
			t.Errorf("missing safe correlation field %s in %s", field, text)
		}
	}
	for _, forbidden := range []string{"synthetic-secret", "synthetic-financials"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("sensitive attribute leaked: %s", text)
		}
	}
}

// Exercise the real slog → OpenTelemetry bridge: JSONHandler alone marshals UUIDs differently.
func TestUUIDIdentifiersAreStringsInExportedLogs(t *testing.T) {
	capture := &agentLogExporter{}
	provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(capture)))
	defer func() { _ = provider.Shutdown(context.Background()) }()
	id := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	logger := slog.New(NewLogHandler(otelslog.NewHandler("test", otelslog.WithLoggerProvider(provider)))).With("assistance_id", id)
	logger.Info("event", "event_id", id)
	if len(capture.records) != 1 {
		t.Fatalf("records=%d", len(capture.records))
	}
	count := 0
	capture.records[0].WalkAttributes(func(a otellog.KeyValue) bool {
		if a.Key == "assistance_id" || a.Key == "event_id" {
			count++
			if a.Value.Kind() != otellog.KindString || a.Value.AsString() != id.String() {
				t.Errorf("%s must be UUID string, got %v", a.Key, a.Value)
			}
		}
		return true
	})
	if count != 2 {
		t.Fatalf("missing identifier attributes: %d", count)
	}
}

type agentLogExporter struct{ records []sdklog.Record }

func (e *agentLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.records = append(e.records, records...)
	return nil
}
func (*agentLogExporter) Shutdown(context.Context) error   { return nil }
func (*agentLogExporter) ForceFlush(context.Context) error { return nil }
