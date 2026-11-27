package assistanthelp

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

var helpHTTPStage, _ = otel.Meter("smart-credit.assistant").Float64Histogram("smartcredit.assistant.http.stage.duration", metric.WithUnit("s"), metric.WithExplicitBucketBoundaries(.001, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 20, 40, 60))

type httpStage struct {
	name     string
	duration time.Duration
}
type httpMeasurements struct {
	started  time.Time
	audience pb.Audience
	mode     string
	stages   []httpStage
}

func (m *httpMeasurements) record(name string, started time.Time) {
	m.stages = append(m.stages, httpStage{name, time.Since(started)})
}

func (m *httpMeasurements) headers(w http.ResponseWriter) {
	entries := make([]string, 0, len(m.stages))
	for _, s := range m.stages {
		entries = append(entries, fmt.Sprintf("%s;dur=%.3f", s.name, float64(s.duration)/float64(time.Millisecond)))
	}
	w.Header().Set("Server-Timing", strings.Join(entries, ", "))
}

func (m *httpMeasurements) finish(ctx context.Context) {
	m.record("backend_total", m.started)
	role := "client"
	if m.audience == pb.Audience_AUDIENCE_ANALYST {
		role = "analyst"
	}
	mode := "UNKNOWN"
	if _, ok := pb.HelpMode_value["HELP_MODE_"+m.mode]; ok {
		mode = m.mode
	} else if m.mode == "CONTEXT" {
		mode = m.mode
	}
	for _, s := range m.stages {
		helpHTTPStage.Record(ctx, s.duration.Seconds(), metric.WithAttributes(attribute.String("role", role), attribute.String("mode", mode), attribute.String("stage", s.name)))
	}
}
