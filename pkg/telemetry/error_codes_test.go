package telemetry

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/twmb/franz-go/pkg/kerr"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

func TestTypedErrorCodesAreSafeAndExported(t *testing.T) {
	for _, tt := range []struct {
		name      string
		err       error
		key, want string
	}{
		{"postgres", fmt.Errorf("secret SQL parameters: %w", &pgconn.PgError{Code: "23502", Message: "secret financial data", Detail: "secret token"}), "sqlstate", "23502"},
		{"kafka", fmt.Errorf("secret broker credentials: %w", kerr.UnknownTopicOrPartition), "kafka_code", "3"},
	} {
		for _, bound := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/bound=%t", tt.name, bound), func(t *testing.T) {
				var output bytes.Buffer
				log := slog.New(NewLogHandler(slog.NewJSONHandler(&output, nil)))
				var logErr any = tt.err
				if bound {
					log = log.With("error", tt.err)
					logErr = nil
				}
				log.Error("partner outbox failed", "operation", "partner.outbox.publish", "event_id", "synthetic-event", "topic", "synthetic.topic", "error", logErr, "payload", "secret payload")
				text := output.String()
				for _, s := range []string{tt.key, tt.want, "partner.outbox.publish", "synthetic-event", "synthetic.topic"} {
					if !strings.Contains(text, s) {
						t.Fatalf("missing %s in %s", s, text)
					}
				}
				if strings.Contains(text, "secret") {
					t.Fatalf("sensitive data leaked: %s", text)
				}
				capture := &agentLogExporter{}
				provider := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(capture)))
				defer func() { _ = provider.Shutdown(t.Context()) }()
				exported := slog.New(NewLogHandler(otelslog.NewHandler("test", otelslog.WithLoggerProvider(provider))))
				if bound {
					exported = exported.With("error", tt.err)
				}
				exported.Error("failed", "error", logErr)
				found := false
				capture.records[0].WalkAttributes(func(a otellog.KeyValue) bool {
					if a.Key == tt.key {
						found = true
					}
					return true
				})
				if !found {
					t.Fatalf("%s lost in OTLP export", tt.key)
				}
			})
		}
	}
}
