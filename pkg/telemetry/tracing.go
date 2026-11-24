package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	goruntime "go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

const (
	scope             = "smart-credit"
	traceparentHeader = "traceparent"
	tracestateHeader  = "tracestate"
	outcomeSuccess    = "success"
	outcomeError      = "error"
)

var traceContext propagation.TraceContext

func Start(service string) (*slog.Logger, func(), error) {
	level, err := ParseLogLevel(os.Getenv("LOG_LEVEL"))
	if err != nil {
		return nil, nil, err
	}
	version := env("APP_VERSION", "dev")
	environment := env("APP_ENVIRONMENT", "local")
	stdout := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})
	logger := logHandler{next: stdout, level: level}
	local := slog.New(logger).With("service.name", service, "component", "telemetry")
	stop := func() {}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		res := resource.NewSchemaless(
			attribute.String("service.name", service),
			attribute.String("service.version", version),
			attribute.String("deployment.environment.name", environment),
			attribute.String("service.instance.id", env("HOSTNAME", service)),
		)
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {
			local.Warn("telemetry export failed")
		}))
		var shutdown []func(context.Context) error
		traceExporter, err := otlptracegrpc.New(ctx, otlptracegrpc.WithTimeout(2*time.Second))
		if err == nil {
			provider := sdktrace.NewTracerProvider(
				sdktrace.WithResource(res),
				sdktrace.WithBatcher(traceExporter, sdktrace.WithMaxQueueSize(1024), sdktrace.WithExportTimeout(2*time.Second)),
			)
			otel.SetTracerProvider(provider)
			shutdown = append(shutdown, provider.Shutdown)
		} else {
			local.Warn("trace exporter could not start")
		}
		metricExporter, err := otlpmetricgrpc.New(ctx, otlpmetricgrpc.WithTimeout(2*time.Second))
		if err == nil {
			provider := sdkmetric.NewMeterProvider(
				sdkmetric.WithResource(res),
				sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metricExporter, sdkmetric.WithInterval(10*time.Second), sdkmetric.WithTimeout(3*time.Second))),
			)
			otel.SetMeterProvider(provider)
			observeProcess(provider.Meter(scope))
			shutdown = append(shutdown, provider.Shutdown)
			if err := goruntime.Start(goruntime.WithMeterProvider(provider)); err != nil {
				local.Warn("runtime metrics could not start")
			}
		} else {
			local.Warn("metric exporter could not start")
		}
		logExporter, err := otlploggrpc.New(ctx, otlploggrpc.WithTimeout(2*time.Second))
		if err == nil {
			provider := sdklog.NewLoggerProvider(
				sdklog.WithResource(res),
				sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter, sdklog.WithMaxQueueSize(1024), sdklog.WithExportTimeout(2*time.Second))),
			)
			logger.next = slog.NewMultiHandler(stdout, otelslog.NewHandler(scope, otelslog.WithLoggerProvider(provider)))
			shutdown = append(shutdown, provider.Shutdown)
		} else {
			local.Warn("log exporter could not start")
		}
		stop = func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var err error
			for _, closeProvider := range shutdown {
				err = errors.Join(err, closeProvider(ctx))
			}
			if err != nil {
				local.Warn("telemetry shutdown did not finish")
			}
		}
	}
	result := slog.New(logger).With("service.name", service, "service.version", version, "environment", environment)
	result.Debug("service logging initialized", "component", "telemetry")
	return result, stop, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func TraceHeaders(ctx context.Context) (string, string) {
	carrier := make(propagation.MapCarrier)
	traceContext.Inject(ctx, carrier)
	return carrier.Get(traceparentHeader), carrier.Get(tracestateHeader)
}

func WithTraceHeaders(ctx context.Context, parent, state string) context.Context {
	return traceContext.Extract(ctx, propagation.MapCarrier{traceparentHeader: parent, tracestateHeader: state})
}

func metricError(err error) {
	if err != nil {
		otel.Handle(fmt.Errorf("create telemetry instrument: %w", err))
	}
}
