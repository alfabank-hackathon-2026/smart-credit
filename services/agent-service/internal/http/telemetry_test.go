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
	handler := New(nil, nil, time.Second, nil, nil, nil, nil)
	routes := []struct{ path, label string }{
		{"/agent/assignments/11111111-1111-4111-8111-111111111111", "/agent/assignments/{assignment_id}"},
		{"/agent/assignments/11111111-1111-4111-8111-111111111111/workspace/documents/22222222-2222-4222-8222-222222222222", "/agent/assignments/{assignment_id}/workspace/documents/{document_id}"},
		{"/agent/coins", "/agent/coins"},
	}
	for _, route := range routes {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, route.path, nil))
	}
	spans := recorder.Ended()
	if len(spans) != len(routes) {
		t.Fatalf("want %d request spans, got %d", len(routes), len(spans))
	}
	for i, route := range routes {
		found := false
		for _, a := range spans[i].Attributes() {
			if string(a.Key) == "http.route" {
				found = true
				if a.Value.AsString() != route.label {
					t.Errorf("route=%s want=%s", a.Value.AsString(), route.label)
				}
			}
		}
		if !found {
			t.Error("missing route attribute")
		}
	}
}
