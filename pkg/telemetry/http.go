package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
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

type requestFailureKey struct{}

func RecordHTTPError(ctx context.Context, err error) {
	if failure, ok := ctx.Value(requestFailureKey{}).(*error); ok {
		*failure = err
	}
}

func SetRoute(ctx context.Context, pattern string) {
	if route, ok := ctx.Value(routeKey{}).(*string); ok && pattern != "" {
		*route = pattern
	}
}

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
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	logger = logger.With("component", "http")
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
		var failure error
		ctx = context.WithValue(ctx, requestFailureKey{}, &failure)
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
			outcome, level := outcomeSuccess, slog.LevelInfo
			switch {
			case status >= 500:
				outcome, level = outcomeError, slog.LevelError
				span.SetStatus(codes.Error, "server error")
			case status >= 400:
				outcome = "client_error"
			}
			requests.Add(ctx, 1, metric.WithAttributeSet(attrs))
			duration.Record(ctx, elapsed.Seconds(), metric.WithAttributeSet(attrs))
			fields := []any{
				"operation", "http.request", "outcome", outcome, logMethod, method,
				"route", route, "status", status, "duration_ms", elapsed.Milliseconds(),
			}
			if id := response.Header().Get("X-Trace-ID"); id != "" {
				fields = append(fields, "request_id", id)
			}
			if failure != nil {
				fields = append(fields, "error", failure)
			}
			logger.Log(ctx, level, "HTTP request completed", fields...)
		}()
		serveHTTPWithRecovery(next, response, r.WithContext(ctx), logger)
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

func serveHTTPWithRecovery(next http.Handler, w chimiddleware.WrapResponseWriter, r *http.Request, logger *slog.Logger) {
	defer func() {
		if value := recover(); value != nil {
			if err, ok := value.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(http.ErrAbortHandler)
			}
			logger.ErrorContext(r.Context(), "HTTP handler panicked", "operation", "http.recover", "stack", string(debug.Stack()))
			if w.Status() != 0 {
				panic(http.ErrAbortHandler)
			}
			for key := range w.Header() {
				w.Header().Del(key)
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Internal Server Error","status":500,"code":"INTERNAL_ERROR"}`))
		}
	}()
	next.ServeHTTP(w, r)
}
