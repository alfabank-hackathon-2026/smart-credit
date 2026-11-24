"""Shared, payload-free telemetry for the Python gRPC services."""

import functools
import json
import logging
import os
import socket
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

import grpc
from opentelemetry import metrics, trace
from opentelemetry.exporter.otlp.proto.grpc._log_exporter import OTLPLogExporter
from opentelemetry.exporter.otlp.proto.grpc.metric_exporter import OTLPMetricExporter
from opentelemetry.exporter.otlp.proto.grpc.trace_exporter import OTLPSpanExporter
from opentelemetry.sdk._logs import LoggerProvider, LoggingHandler
from opentelemetry.sdk._logs.export import BatchLogRecordProcessor
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import PeriodicExportingMetricReader
from opentelemetry.sdk.resources import Resource
from opentelemetry.sdk.trace import TracerProvider
from opentelemetry.sdk.trace.export import BatchSpanProcessor
from opentelemetry.trace import SpanKind, Status, StatusCode
from opentelemetry.trace.propagation.tracecontext import TraceContextTextMapPropagator

_LOG = logging.getLogger("smart_credit_telemetry")
_TRACER = trace.get_tracer("smart-credit")
_METER = metrics.get_meter("smart-credit")
_DURATION_BUCKETS = (
    0.001,
    0.005,
    0.01,
    0.025,
    0.05,
    0.1,
    0.25,
    0.5,
    1,
    2,
    5,
    10,
    20,
    40,
    60,
)
_DURATION = _METER.create_histogram(
    "smartcredit.operation.duration",
    unit="s",
    explicit_bucket_boundaries_advisory=_DURATION_BUCKETS,
)
_COUNT = _METER.create_counter("smartcredit.operations")
_RPC_QUEUE = _METER.create_histogram(
    "smartcredit.rpc.queue.duration",
    unit="s",
    explicit_bucket_boundaries_advisory=_DURATION_BUCKETS,
)
_FALLBACKS = _METER.create_counter("smartcredit.llm.fallbacks")
_LLM_INFLIGHT = _METER.create_up_down_counter("smartcredit.llm.inflight")
_PROPAGATOR = TraceContextTextMapPropagator()
_PROCESS_START = time.time()


class _JSONFormatter(logging.Formatter):
    def __init__(self, labels):
        super().__init__()
        self._labels = labels

    def format(self, record):
        fields = {
            **self._labels,
            "timestamp": datetime.fromtimestamp(
                record.created, timezone.utc
            ).isoformat(),
            "level": record.levelname,
            "message": record.getMessage(),
        }
        if fields["message"].startswith("{"):
            try:
                decoded = json.loads(fields["message"])
            except ValueError:
                decoded = {}
            if isinstance(decoded, dict):
                for name in (
                    "event",
                    "operation",
                    "outcome",
                    "duration_ms",
                    "application_id",
                    "model_version",
                    "feature_schema_version",
                    "config_checksum",
                ):
                    if name in decoded:
                        fields[name] = decoded[name]
                if "event" in fields:
                    del fields["message"]
        for name in ("operation", "outcome", "duration_ms"):
            if hasattr(record, name):
                fields[name] = getattr(record, name)
        span = trace.get_current_span().get_span_context()
        if span.is_valid:
            fields["trace_id"] = f"{span.trace_id:032x}"
            fields["span_id"] = f"{span.span_id:016x}"
        return json.dumps(fields, ensure_ascii=False, separators=(",", ":"))


def start(service):
    """Keep stdout available and start bounded OTLP processors when configured."""
    name = os.getenv("LOG_LEVEL", "").strip().upper() or "INFO"
    levels = {"DEBUG": logging.DEBUG, "INFO": logging.INFO, "WARN": logging.WARNING, "ERROR": logging.ERROR}
    if name not in levels:
        raise SystemExit(f"LOG_LEVEL must be DEBUG, INFO, WARN or ERROR; got {name!r}")
    level = levels[name]
    labels = {
        "service.name": service,
        "service.version": os.getenv("APP_VERSION", "dev"),
        "environment": os.getenv("APP_ENVIRONMENT", "local"),
    }
    handler = logging.StreamHandler(sys.stdout)
    handler.setLevel(level)
    handler.setFormatter(_JSONFormatter(labels))
    logging.basicConfig(level=level, handlers=[handler])

    if not os.getenv("OTEL_EXPORTER_OTLP_ENDPOINT"):
        return lambda: None
    resource = Resource(
        {
            "service.name": service,
            "service.version": labels["service.version"],
            "deployment.environment.name": labels["environment"],
            "service.instance.id": socket.gethostname(),
        }
    )
    tracer = TracerProvider(resource=resource)
    tracer.add_span_processor(
        BatchSpanProcessor(OTLPSpanExporter(timeout=2), max_queue_size=1024)
    )
    trace.set_tracer_provider(tracer)
    reader = PeriodicExportingMetricReader(
        OTLPMetricExporter(timeout=2),
        export_interval_millis=10000,
        export_timeout_millis=3000,
    )
    meter = MeterProvider(metric_readers=[reader], resource=resource)
    metrics.set_meter_provider(meter)
    _observe_process(meter.get_meter("smart-credit"))

    logs = LoggerProvider(resource=resource)
    logs.add_log_record_processor(
        BatchLogRecordProcessor(OTLPLogExporter(timeout=2), max_queue_size=1024)
    )
    otlp_logs = LoggingHandler(level=level, logger_provider=logs)
    _LOG.addHandler(otlp_logs)

    def stop():
        _LOG.removeHandler(otlp_logs)
        logs.shutdown()
        meter.shutdown(timeout_millis=3000)
        tracer.shutdown()

    return stop


def _observe_process(meter):
    def cpu(_options):
        times = os.times()
        yield metrics.Observation(times.user + times.system)

    def rss(_options):
        try:
            fields = (
                Path("/proc/self/status").read_text().split("\nVmRSS:", 1)[1].split()
            )
            yield metrics.Observation(int(fields[0]) * 1024)
        except (OSError, IndexError, ValueError):
            return

    meter.create_observable_counter("smartcredit.process.cpu.time", [cpu], unit="s")
    meter.create_observable_gauge("smartcredit.process.memory.rss", [rss], unit="By")
    meter.create_observable_gauge(
        "smartcredit.process.start.time",
        [lambda _options: [metrics.Observation(_PROCESS_START)]],
        unit="s",
    )


def _record(span, kind, operation, outcome, started):
    elapsed = time.perf_counter() - started
    attrs = {"operation.kind": kind, "operation.name": operation, "outcome": outcome}
    _DURATION.record(elapsed, attrs)
    _COUNT.add(1, attrs)
    if outcome in ("error", "timeout"):
        span.set_status(Status(StatusCode.ERROR, kind + " failed"))
    if _LOG.handlers:
        _LOG.info(
            "Operation completed",
            extra={
                "operation": operation,
                "outcome": outcome,
                "duration_ms": round(elapsed * 1000, 3),
            },
        )


class ServerTelemetry(grpc.ServerInterceptor):
    def __init__(self, fallback_reason=None):
        self._fallback_reason = fallback_reason

    def intercept_service(self, continuation, details):
        handler = continuation(details)
        if handler is None or handler.unary_unary is None:
            return handler
        queued = time.perf_counter()
        parent = _PROPAGATOR.extract(dict(details.invocation_metadata or ()))

        def invoke(request, context):
            started = time.perf_counter()
            method = details.method
            _RPC_QUEUE.record(started - queued, {"operation.name": method})
            with _TRACER.start_as_current_span(
                method,
                context=parent,
                kind=SpanKind.SERVER,
                record_exception=False,
                set_status_on_exception=False,
            ) as span:
                outcome = "error"
                try:
                    response = handler.unary_unary(request, context)
                    reason = (
                        self._fallback_reason(response) if self._fallback_reason else ""
                    )
                    if reason:
                        _FALLBACKS.add(1, {"operation.name": method, "reason": reason})
                    outcome = "fallback" if reason else "success"
                    return response
                finally:
                    _record(span, "grpc.server", method, outcome, started)

        return grpc.unary_unary_rpc_method_handler(
            invoke,
            request_deserializer=handler.request_deserializer,
            response_serializer=handler.response_serializer,
        )


def observe_model(call):
    @functools.wraps(call)
    def instrumented(*args, **kwargs):
        started = time.perf_counter()
        _LLM_INFLIGHT.add(1)
        with _TRACER.start_as_current_span(
            "llm.generate",
            kind=SpanKind.CLIENT,
            record_exception=False,
            set_status_on_exception=False,
        ) as span:
            outcome = "error"
            try:
                response = call(*args, **kwargs)
                outcome = "success"
                return response
            except Exception as error:
                if type(error).__name__ == "ModelTimeout":
                    outcome = "timeout"
                raise
            finally:
                _LLM_INFLIGHT.add(-1)
                _record(span, "llm.client", "llm.generate", outcome, started)

    return instrumented
