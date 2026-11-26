package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTelemetryUsesSafeRoutesForUnauthorizedRequests(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	old := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(old); _ = provider.Shutdown(t.Context()) })
	handler := New(nil, nil, time.Second, nil, nil, nil)
	for _, path := range []string{"/agent/assignments/11111111-1111-4111-8111-111111111111", "/agent/assignments/11111111-1111-4111-8111-111111111111/workspace/documents/22222222-2222-4222-8222-222222222222"} {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	spans := recorder.Ended()
	if len(spans) != 2 {
		t.Fatalf("want two request spans, got %d", len(spans))
	}
	for i, want := range []string{"/agent/assignments/{assignment_id}", "/agent/assignments/{assignment_id}/workspace/documents/{document_id}"} {
		found := false
		for _, a := range spans[i].Attributes() {
			if string(a.Key) == "http.route" {
				found = true
				if a.Value.AsString() != want {
					t.Errorf("route=%s want=%s", a.Value.AsString(), want)
				}
			}
		}
		if !found {
			t.Error("missing route attribute")
		}
	}
}
