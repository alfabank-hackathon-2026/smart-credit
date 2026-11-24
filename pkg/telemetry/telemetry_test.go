package telemetry

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

func TestHTTPUsesMatchedRouteAndCorrelatesLogs(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(NewLogHandler(slog.NewJSONHandler(&output, nil)))
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	router := chi.NewRouter()
	router.Use(CaptureRoute)
	router.Post("/applications/{id}", func(w http.ResponseWriter, r *http.Request) {
		logger.InfoContext(r.Context(), "application submitted", "token", "test-secret")
		w.WriteHeader(http.StatusAccepted)
	})

	handler := withHTTP(router, provider.Tracer("test"), logger)
	request := httptest.NewRequest("POST", "/applications/private-id?token=hidden", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d", response.Code)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "POST /applications/{id}" {
		t.Fatalf("unexpected spans: %v", spans)
	}
	for _, want := range []string{`"trace_id":"` + spans[0].SpanContext().TraceID().String(), "/applications/{id}"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("logs missing %q: %s", want, &output)
		}
	}
	for _, forbidden := range []string{"private-id", "test-secret", "hidden"} {
		if strings.Contains(output.String(), forbidden) {
			t.Errorf("logs disclosed %q: %s", forbidden, &output)
		}
	}
}

func TestHTTPLogsOneCompletionAtTheResponseLevel(t *testing.T) {
	for _, test := range []struct {
		status int
		level  string
	}{
		{http.StatusBadRequest, "INFO"},
		{http.StatusInternalServerError, "ERROR"},
	} {
		t.Run(http.StatusText(test.status), func(t *testing.T) {
			var output bytes.Buffer
			logger := slog.New(NewLogHandler(slog.NewJSONHandler(&output, nil)))
			handler := HTTP(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
			}), logger)
			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))

			if got := strings.Count(output.String(), "\n"); got != 1 {
				t.Fatalf("got %d records, want one completion: %s", got, &output)
			}
			if !strings.Contains(output.String(), `"level":"`+test.level+`"`) {
				t.Errorf("completion level should be %s: %s", test.level, &output)
			}
		})
	}
}

func TestHTTPRecoversWithoutLoggingPanicValue(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(NewLogHandler(slog.NewJSONHandler(&output, nil)))
	handler := HTTP(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("private-panic-value")
	}), logger)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/", nil))

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", response.Code)
	}
	if strings.Contains(output.String()+response.Body.String(), "private-panic-value") {
		t.Fatal("panic value was disclosed")
	}
	if !strings.Contains(output.String(), `"stack":`) {
		t.Errorf("recovery log missing stack: %s", &output)
	}
}

func TestTraceHeadersRoundTripWithoutBaggage(t *testing.T) {
	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: [16]byte{1}, SpanID: [8]byte{2}, TraceFlags: trace.FlagsSampled,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), parent)
	traceparent, tracestate := TraceHeaders(ctx)
	restored := trace.SpanContextFromContext(WithTraceHeaders(context.Background(), traceparent, tracestate))
	if !restored.IsRemote() || restored.TraceID() != parent.TraceID() || restored.SpanID() != parent.SpanID() {
		t.Fatalf("restored context = %v", restored)
	}
	if got := trace.SpanContextFromContext(WithTraceHeaders(context.Background(), "invalid", "")); got.IsValid() {
		t.Fatal("invalid traceparent was accepted")
	}
}

func TestGRPCClientPropagatesWithNoExistingMetadata(t *testing.T) {
	provider := sdktrace.NewTracerProvider()
	ctx, parent := provider.Tracer("test").Start(context.Background(), "parent")
	defer parent.End()
	invoke := func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		md, _ := metadata.FromOutgoingContext(ctx)
		headers := md.Get("traceparent")
		if len(headers) != 1 {
			t.Fatalf("expected one traceparent, got %q", headers)
		}
		remote := WithTraceHeaders(context.Background(), headers[0], "")
		if trace.SpanContextFromContext(remote).TraceID() != parent.SpanContext().TraceID() {
			t.Fatal("outgoing traceparent does not belong to the initiating trace")
		}
		return nil
	}
	if err := GRPCClient(ctx, "/test.Service/Call", nil, nil, nil, invoke); err != nil {
		t.Fatal(err)
	}
}
