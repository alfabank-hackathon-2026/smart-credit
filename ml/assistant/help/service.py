import threading
from datetime import datetime, timezone

import grpc
from proto.assistant import help_pb2, help_pb2_grpc

from .composition import compose, render_composition
from .guidance import MODEL_BUDGET_SECONDS, GuidanceProviderError, guide
from .observability import observed_help, stage, note_failure, note_validation_error
from .planner import can_answer_next_step_directly, plan_answer
from .render import fallback, fallback_plan, limited_fallback, render_plan
from .validation import InputError, PlanError, validate_plan, validate_request


class HelpService(help_pb2_grpc.AssistantHelpServiceServicer):
    def __init__(self, provider, catalog, clock=None, max_inflight: int = 2, timeout_error=TimeoutError, output_error=ValueError, client_generation=False, generation=False, ready=None):
        self.ready = ready or (lambda:True)
        self.generation = generation
        self.client_generation = client_generation
        def measured_provider(*args, **kwargs):
            with stage("generation"):
                return provider(*args, **kwargs)
        self.provider = measured_provider
        self.catalog = catalog
        self.clock = clock or (lambda: datetime.now(timezone.utc))
        self.timeout_error = timeout_error
        self.output_error = output_error
        self.slots = threading.BoundedSemaphore(max_inflight)

    @observed_help
    def Help(self, request, context):
        if not request.HasField("context"):
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, "Missing context")
        if self.catalog is None or request.context.catalog_version != self.catalog["version"]:
            context.set_trailing_metadata((("assistant-error", "UNSUPPORTED_CATALOG_VERSION"),))
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "UNSUPPORTED_CATALOG_VERSION")
        now = self.clock()
        try:
            with stage("validation"):
                validate_request(request, self.catalog, now)
        except InputError as exc:
            if str(exc) in ("Input too large", "Context collection limit exceeded"):
                return limited_fallback(request, self.catalog, now)
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, str(exc))
        if not context.is_active():
            context.abort(grpc.StatusCode.CANCELLED, "Request cancelled")
        if request.context.freshness == help_pb2.FRESHNESS_STALE:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "CONTEXT_EXPIRED")
        verified_plan = fallback_plan(request)
        if verified_plan["status"] == "INSUFFICIENT_DATA" and not self.generation:
            return self._fallback(request, context, "NO_SUPPORTED_CONTEXT")
        composing = self.generation or (self.client_generation and request.context.audience == help_pb2.AUDIENCE_CLIENT)
        if not composing and can_answer_next_step_directly(request):
            return self._fallback(request, context, "NONE")
        if not self.ready():
            return self._fallback(request,context,"MODEL_UNAVAILABLE")
        remaining = context.time_remaining()
        timeout = min(MODEL_BUDGET_SECONDS, remaining - 0.3) if remaining is not None else MODEL_BUDGET_SECONDS
        if timeout <= 0:
            return self._fallback(request, context, "MODEL_TIMEOUT")
        with stage("queue"):
            acquired = self.slots.acquire(timeout=min(0.1, timeout))
        if not acquired:
            return self._fallback(request, context, "QUEUE_FULL")
        try:
            try:
                text = ""
                if composing:
                    plan, text, model_version = compose(request, timeout, self.provider, full_refusals=self.generation)
                else:
                    plan, model_version = plan_answer(request, timeout, self.provider)
            except self.timeout_error:
                return self._fallback(request, context, "MODEL_TIMEOUT")
            except (self.output_error, PlanError) as error:
                note_validation_error(error)
                return self._fallback(request, context, "INVALID_MODEL_OUTPUT")
            except Exception:
                return self._fallback(request, context, "MODEL_UNAVAILABLE")
        finally:
            self.slots.release()
        if not context.is_active():
            context.abort(grpc.StatusCode.CANCELLED, "Request cancelled")
        now = self.clock()
        if request.context.valid_until.ToDatetime(tzinfo=timezone.utc) <= now:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "CONTEXT_EXPIRED")
        try:
            with stage("validation"):
                validate_plan(plan, request)
                if composing:
                    return render_composition(plan, text, request, self.catalog, model_version, now)
                return render_plan(plan, request, self.catalog, help_pb2.RESPONSE_SOURCE_MODEL, model_version, "NONE", now)
        except (PlanError, TypeError, ValueError, KeyError) as error:
            note_validation_error(error)
            return self._fallback(request, context, "INVALID_MODEL_OUTPUT")

    def _fallback(self, request, context, reason):
        if self.generation and reason in ("QUEUE_FULL", "INVALID_MODEL_OUTPUT"):
            note_failure(reason)
            context.set_trailing_metadata((("assistant-error", reason),))
            code = grpc.StatusCode.RESOURCE_EXHAUSTED if reason == "QUEUE_FULL" else grpc.StatusCode.DATA_LOSS
            context.abort(code, reason)
        now = self.clock()
        if not context.is_active():
            context.abort(grpc.StatusCode.CANCELLED, "Request cancelled")
        if request.context.valid_until.ToDatetime(tzinfo=timezone.utc) <= now:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "CONTEXT_EXPIRED")
        return fallback(request, self.catalog, reason, now)

    def Guide(self, request, context):
        remaining = context.time_remaining()
        timeout = min(MODEL_BUDGET_SECONDS, remaining - 0.3) if remaining is not None else MODEL_BUDGET_SECONDS

        def classify(prompt, facts, schema, budget):
            if budget <= 0 or not context.is_active():
                raise GuidanceProviderError("MODEL_TIMEOUT")
            if not self.slots.acquire(blocking=False):
                raise GuidanceProviderError("QUEUE_FULL")
            try:
                return self.provider(prompt, facts, schema, budget)
            except self.timeout_error as exc:
                raise GuidanceProviderError("MODEL_TIMEOUT") from exc
            except self.output_error as exc:
                raise GuidanceProviderError("INVALID_MODEL_OUTPUT") from exc
            except Exception as exc:
                raise GuidanceProviderError("MODEL_UNAVAILABLE") from exc
            finally:
                self.slots.release()

        return guide(request, classify, timeout)
