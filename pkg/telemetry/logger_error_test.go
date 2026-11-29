package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

type logErrorValue struct{ err error }

func (v logErrorValue) LogValue() slog.Value { return slog.AnyValue(v.err) }

func TestConcreteErrorTypesReachBothLogOutputs(t *testing.T) {
	private := "private-query-and-submitted-value"
	databaseErr := &pgconn.PgError{Message: private, Detail: private}
	parseErr := &json.SyntaxError{Offset: 42}
	for _, test := range []struct {
		name  string
		value any
		want  string
	}{
		{"concrete", databaseErr, "*pgconn.PgError"},
		{"wrapped", fmt.Errorf("%s: %w", private, databaseErr), "*pgconn.PgError"},
		{"nested", fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", databaseErr)), "*pgconn.PgError"},
		{"joined", errors.Join(fmt.Errorf("query: %w", databaseErr), parseErr), "*pgconn.PgError, *json.SyntaxError"},
		{"multiple wraps", fmt.Errorf("query: %w; parse: %w", databaseErr, parseErr), "*pgconn.PgError, *json.SyntaxError"},
		{"duplicate types", errors.Join(databaseErr, databaseErr), "*pgconn.PgError"},
		{"log value", logErrorValue{fmt.Errorf("query: %w", databaseErr)}, "*pgconn.PgError"},
		{"nil", nil, ""},
		{"not an error", private, ""},
	} {
		for _, bound := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/bound=%t", test.name, bound), func(t *testing.T) {
				var output bytes.Buffer
				capture := &agentLogExporter{}
				provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(capture)))
				t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
				logger := slog.New(NewLogHandler(slog.NewMultiHandler(
					slog.NewJSONHandler(&output, nil),
					otelslog.NewHandler("test", otelslog.WithLoggerProvider(provider)),
				)))
				if bound {
					logger.With("error", test.value).Error("operation failed")
				} else {
					logger.Error("operation failed", "error", test.value)
				}

				var record map[string]any
				if err := json.Unmarshal(output.Bytes(), &record); err != nil {
					t.Fatal(err)
				}
				got, present := record["error_type"]
				if test.want == "" {
					if present {
						t.Errorf("unexpected error_type: %v", got)
					}
				} else if got != test.want {
					t.Errorf("stdout error_type = %v, want %q", got, test.want)
				}
				if record["level"] != "ERROR" || record["msg"] != "operation failed" {
					t.Errorf("missing error level or message: %s", &output)
				}
				if _, present := record["error"]; present || strings.Contains(output.String(), private) {
					t.Errorf("error details leaked to stdout: %s", &output)
				}

				if len(capture.records) != 1 {
					t.Fatalf("exported records = %d, want 1", len(capture.records))
				}
				if capture.records[0].Severity() != otellog.SeverityError {
					t.Errorf("exported severity = %v, want ERROR", capture.records[0].Severity())
				}
				exportedType := ""
				capture.records[0].WalkAttributes(func(attr otellog.KeyValue) bool {
					if attr.Key == "error_type" {
						exportedType = attr.Value.AsString()
					}
					if attr.Key == "error" || strings.Contains(attr.Value.String(), private) {
						t.Errorf("error details leaked to OTLP: %v", attr)
					}
					return true
				})
				if exportedType != test.want {
					t.Errorf("OTLP error_type = %q, want %q", exportedType, test.want)
				}
			})
		}
	}
}
