"""Bounded labels and payload-free timings for assistant evaluation."""
import functools
import math
import time
from contextlib import contextmanager
from contextvars import ContextVar

from opentelemetry import metrics, trace
from proto.assistant import help_pb2
from .prompts import POLICY
from .provenance import source_category

_METER = metrics.get_meter("smart-credit.assistant")
_STAGE = _METER.create_histogram("smartcredit.assistant.stage.duration", unit="s",
    explicit_bucket_boundaries_advisory=(.001,.005,.01,.025,.05,.1,.25,.5,1,2,5,10,20,40,60,90))
_RESPONSES = _METER.create_counter("smartcredit.assistant.responses")
_VALIDATION_ERRORS = _METER.create_counter("smartcredit.assistant.validation_errors")
_MODEL_CALLS = _METER.create_counter("smartcredit.assistant.model.calls")
_MODEL_TOKENS = _METER.create_counter("smartcredit.assistant.model.tokens")
_REPAIRS = _METER.create_counter("smartcredit.assistant.repairs")
_VALIDATION_CODES = {
    "Unsupported case claim": "UNSUPPORTED_CASE_CLAIM", "Missing inference model": "MODEL_IDENTITY_MISSING",
    "Unexpected inference model": "MODEL_IDENTITY_MISMATCH", "Unsupported notification":"UNSUPPORTED_NOTIFICATION",
    "Contradictory purchase staging":"CONTRADICTORY_PURCHASE_STAGING",
    "Contradictory decision permission":"CONTRADICTORY_DECISION_PERMISSION",
    "Ungrounded vocabulary":"UNGROUNDED_VOCABULARY", "Implementation details":"IMPLEMENTATION_DETAILS",
    "Unsupported document purpose":"UNSUPPORTED_PURPOSE", "Ungrounded financial field":"FINANCIAL_FIELD_MISMATCH", "Ungrounded number":"UNGROUNDED_NUMBER",
    "Ungrounded assertion or action":"UNGROUNDED_ASSERTION", "Unknown button":"UNKNOWN_BUTTON",
    "Unsupported completed action":"UNSUPPORTED_COMPLETED_ACTION", "Unavailable command":"UNAVAILABLE_COMMAND", "Missing composition support":"MISSING_CITATIONS",
    "Invalid composition citations":"INVALID_CITATIONS", "Unsupported product or markup":"UNSUPPORTED_PRODUCT",
    "Financial numbers must remain canonical":"NON_CANONICAL_FINANCIAL_TERMS",
    "Refusal must not invent fact support":"REFUSAL_WITH_CITATIONS", "Omitted selected option":"MISSING_OPTION", "Composition too long":"ANSWER_TOO_LONG",
    "Invalid generated text":"INVALID_TEXT", "Too many composition facts":"CONTEXT_TOO_LARGE",
    "Composition context too large":"CONTEXT_TOO_LARGE",
}
_VALIDATION_CODES.update({code: code for code in POLICY["repair_codes"]})
_CURRENT = ContextVar("assistant_measurements", default=None)
_MODES = {name.removeprefix("HELP_MODE_") for name in help_pb2.HelpMode.keys()} | {"PARSE_QUESTION"}
_STAGES = {"queue", "generation", "validation", "model_load", "prompt_eval", "decode", "model_first_token"}


def response_kind(response, request):
    if response.fallback_reason not in (0, help_pb2.FALLBACK_REASON_NONE):
        return "fallback"
    origin = source_category(response, request)
    return {"template": "rules", "model_fact_selection": "model_selection"}.get(origin, origin)


@contextmanager
def measure_request(role, mode):
    labels = {"role": role if role in ("client", "analyst") else "unknown",
              "mode": mode if mode in _MODES else "UNKNOWN"}
    values = {}
    token = _CURRENT.set((labels, values, []))
    try:
        yield values
    finally:
        for name, seconds in values.items():
            _STAGE.record(seconds, {**labels, "stage": name})
        _CURRENT.reset(token)


@contextmanager
def stage(name):
    started = time.perf_counter()
    try:
        yield
    finally:
        current = _CURRENT.get()
        if current is not None and name in _STAGES:
            current[1][name] = current[1].get(name, 0) + time.perf_counter() - started


def note_failure(reason):
    current = _CURRENT.get()
    if current is not None and reason in ("QUEUE_FULL", "INVALID_MODEL_OUTPUT", "UNSUPPORTED_CATALOG_VERSION"):
        current[0]["failure.reason"] = reason


def note_validation_error(error):
    current = _CURRENT.get()
    if current is not None:
        current[0]["validation.reason"] = _VALIDATION_CODES.get(str(error), "OTHER")


def note_repair(outcome):
    current = _CURRENT.get()
    if current is not None and outcome in ("attempted", "succeeded", "failed"):
        labels = {key: current[0][key] for key in ("role", "mode")}
        _REPAIRS.add(1, {**labels, "outcome": outcome})


def note_model_dispatch(requested=None):
    current = _CURRENT.get()
    if current is None:
        return
    labels, _, attempts = current
    attempt = {}
    if requested == POLICY["model_version"]:
        attempt.update(requested=requested, identity="unobserved")
    attempts.append(attempt)
    _MODEL_CALLS.add(1, {key: labels[key] for key in ("role", "mode")})


def note_model_usage(response):
    current = _CURRENT.get()
    if current is None or not current[2] or not isinstance(response, dict):
        return
    labels, _, attempts = current
    if "requested" in attempts[-1]:
        reported = response.get("model")
        attempts[-1]["identity"] = ("missing" if not reported else
                                    "confirmed" if reported == attempts[-1]["requested"] else "mismatch")
    usage = response.get("usage")
    if isinstance(usage, dict):
        counts = (("prompt", usage.get("prompt_tokens")), ("completion", usage.get("completion_tokens")))
    else:
        counts = (("prompt", response.get("prompt_eval_count")), ("completion", response.get("eval_count")))
    for kind, value in counts:
        if type(value) is int and 0 <= value <= 2**31-1 and kind not in attempts[-1]:
            attempts[-1][kind] = value
            _MODEL_TOKENS.add(value, {"role": labels["role"], "mode": labels["mode"], "kind": kind})


def _usage_trailers():
    attempts = _CURRENT.get()[2]
    totals = {"model-calls": len(attempts)}
    for kind in ("prompt", "completion"):
        counts = [attempt[kind] for attempt in attempts if kind in attempt]
        totals[kind + "-token-samples"] = len(counts)
        if counts or not attempts:
            totals[kind + "-tokens-observed"] = sum(counts)
        if len(counts) == len(attempts):
            totals[kind + "-tokens"] = sum(counts)
    span = trace.get_current_span()
    for key, value in totals.items():
        span.set_attribute("assistant." + key.replace("-", "_"), value)
    if attempts and "requested" in attempts[-1]:
        totals["requested-model"] = attempts[-1]["requested"]
        totals["model-identity"] = attempts[-1]["identity"]
    return tuple(("assistant-" + name, str(value)) for name, value in totals.items())


def _timing_trailers(values):
    timing = tuple((f"assistant-{name.replace('_','-')}-ms", f"{seconds*1000:.3f}") for name,seconds in sorted(values.items()))
    code = _CURRENT.get()[0].get("validation.reason")
    return timing + ((("assistant-validation-error",code),) if code else ())


def first_model_token(seconds):
    current = _CURRENT.get()
    if current is not None and math.isfinite(seconds) and 0 <= seconds <= 3600:
        current[1].setdefault("model_first_token", seconds)


def model_timings(result):
    current = _CURRENT.get()
    if current is None or not isinstance(result, dict):
        return
    for field, name in (("load_duration", "model_load"), ("prompt_eval_duration", "prompt_eval"), ("eval_duration", "decode")):
        value = result.get(field)
        if type(value) in (int, float) and math.isfinite(value) and 0 <= value <= 3600 * 1e9:
            current[1][name] = current[1].get(name, 0) + value / 1e9


@contextmanager
def observe_parse(audience, context):
    role = {help_pb2.AUDIENCE_CLIENT: "client", help_pb2.AUDIENCE_ANALYST: "analyst"}.get(audience, "unknown")
    with measure_request(role, "PARSE_QUESTION") as values:
        try:
            yield
        finally:
            context.set_trailing_metadata(_timing_trailers(values) + _usage_trailers())


def observed_help(call):
    @functools.wraps(call)
    def invoke(self, request, context):
        role = {help_pb2.AUDIENCE_CLIENT:"client", help_pb2.AUDIENCE_ANALYST:"analyst"}.get(request.context.audience, "unknown")
        mode = help_pb2.HelpMode.Name(request.mode).removeprefix("HELP_MODE_") if request.mode in help_pb2.HelpMode.values() else "UNKNOWN"
        labels = {"role":role, "mode":mode}
        with measure_request(role, mode) as values:
            result = None
            try:
                result = call(self, request, context)
                return result
            finally:
                failure = _CURRENT.get()[0].get("failure.reason")
                errors = (("assistant-error", failure),) if result is None and failure else ()
                context.set_trailing_metadata(errors + _timing_trailers(values) + _usage_trailers())
                validation_reason = _CURRENT.get()[0].get("validation.reason")
                if validation_reason:
                    _VALIDATION_ERRORS.add(1, {**labels,"reason":validation_reason})
                kind = response_kind(result, request) if result is not None else "error"
                reason = help_pb2.FallbackReason.Name(result.fallback_reason) if result is not None and result.fallback_reason in help_pb2.FallbackReason.values() else _CURRENT.get()[0].get("failure.reason", "UNKNOWN")
                _RESPONSES.add(1, {**labels, "response.kind":kind, "reason":reason})
    return invoke
