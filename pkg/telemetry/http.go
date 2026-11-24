package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type routeKey struct{}

func SetRoute(ctx context.Context, pattern string) {
	if route, ok := ctx.Value(routeKey{}).(*string); ok && pattern != "" {
		*route = pattern
	}
}

// CaptureRoute captures the matched pattern even when chi cloned the request.
func CaptureRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if route := chi.RouteContext(r.Context()); route != nil {
				SetRoute(r.Context(), route.RoutePattern())
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func HTTP(next http.Handler, logger *slog.Logger) http.Handler {
	return withHTTP(next, otel.Tracer(scope), logger)
}

func withHTTP(next http.Handler, tracer trace.Tracer, logger *slog.Logger) http.Handler {
	meter := otel.Meter(scope)
	requests, err := meter.Int64Counter("http.server.requests")
	metricError(err)
	duration, err := meter.Float64Histogram("http.server.request.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 30))
	metricError(err)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		started := time.Now()
		method := httpMethod(r.Method)
		parent := traceContext.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer.Start(parent, method, trace.WithSpanKind(trace.SpanKindServer))
		route := "unmatched"
		ctx = context.WithValue(ctx, routeKey{}, &route)
		response := chimiddleware.NewWrapResponseWriter(w, r.ProtoMajor)
		completed := false
		defer func() {
			defer span.End()
			elapsed := time.Since(started)
			status := response.Status()
			if !completed {
				status = http.StatusInternalServerError
			} else if status == 0 {
				status = http.StatusOK
			}
			span.SetName(method + " " + route)
			attrs := attribute.NewSet(attribute.String("http.request.method", method),
				attribute.String("http.route", route), attribute.Int("http.response.status_code", status))
			span.SetAttributes(attrs.ToSlice()...)
			outcome := outcomeSuccess
			switch {
			case status >= 500:
				outcome = outcomeError
				span.SetStatus(codes.Error, "server error")
			case status >= 400:
				outcome = "client_error"
			}
			requests.Add(ctx, 1, metric.WithAttributeSet(attrs))
			duration.Record(ctx, elapsed.Seconds(), metric.WithAttributeSet(attrs))
			logger.InfoContext(ctx, "HTTP request completed", "operation", "http.request", "outcome", outcome,
				"method", method, "route", route, "status", status, "duration_ms", elapsed.Milliseconds())
		}()
		next.ServeHTTP(response, r.WithContext(ctx))
		completed = true
	})
}

func httpMethod(method string) string {
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return method
	default:
		return "_OTHER"
	}
}

type httpTransport struct {
	next      http.RoundTripper
	operation string
}

// HTTPTransport propagates context for named internal calls without exporting
// URLs, query strings or headers as telemetry attributes.
func HTTPTransport(operation string) http.RoundTripper {
	return httpTransport{next: http.DefaultTransport, operation: operation}
}

func (transport httpTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx, span := otel.Tracer(scope).Start(r.Context(), transport.operation, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	request := r.Clone(ctx)
	traceContext.Inject(ctx, propagation.HeaderCarrier(request.Header))
	response, err := transport.next.RoundTrip(request)
	if response != nil {
		span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
	}
	if err != nil || response != nil && response.StatusCode >= 400 {
		span.SetStatus(codes.Error, "HTTP dependency error")
	}
	return response, err
}
