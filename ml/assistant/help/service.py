import threading
from datetime import datetime, timezone

import grpc
from proto.assistant import help_pb2, help_pb2_grpc

from .advisor_prose import knowledge_facts
from .context_selection import project_request
from .composition import compose, render_composition
from .guidance import MODEL_BUDGET_SECONDS, GuidanceProviderError, guide
from .observability import observed_help, observe_parse, stage, note_failure, note_validation_error
from .planner import can_answer_next_step_directly, has_single_factor, plan_answer, structured_task
from .question_intent import parse_question, valid_question
from .render import fallback, fallback_plan, render_plan, control_plan, workflow_plan
from .routes import ENABLED_ROUTES, help_route
from .validation import InputError, PlanError, validate_plan, validate_request


class HelpService(help_pb2_grpc.AssistantHelpServiceServicer):
    def __init__(self, provider, catalog, clock=None, max_inflight: int = 2, timeout_error=TimeoutError, output_error=ValueError, client_generation=False, generation=False, ready=None, inference_enabled=True, retry_authorized=None, routes=ENABLED_ROUTES):
        self.ready = ready or (lambda:True)
        self.inference_enabled = inference_enabled
        self.routes = routes
        self.retry_authorized = retry_authorized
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
            note_failure("UNSUPPORTED_CATALOG_VERSION")
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "UNSUPPORTED_CATALOG_VERSION")
        now = self.clock()
        try:
            with stage("validation"):
                validate_request(request, self.catalog, now)
        except InputError as exc:
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, str(exc))
        if not context.is_active():
            context.abort(grpc.StatusCode.CANCELLED, "Request cancelled")
        if request.context.freshness == help_pb2.FRESHNESS_STALE:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, "CONTEXT_EXPIRED")
        request = project_request(request)
        if control_plan(request) is not None or workflow_plan(request) is not None:
            return self._fallback(request, context, "NONE")
        verified_plan = fallback_plan(request)
        if verified_plan["status"] == "INSUFFICIENT_DATA" and not self.generation:
            return self._fallback(request, context, "NO_SUPPORTED_CONTEXT")
        composing = self.generation or (self.client_generation and request.context.audience == help_pb2.AUDIENCE_CLIENT)
        if composing and structured_task(request):
            composing = False
        if has_single_factor(request) or (not composing and can_answer_next_step_directly(request)):
            return self._fallback(request, context, "NONE")
        if not self.inference_enabled or help_route(request, composing) not in self.routes:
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
                    def can_retry():
                        return (self.retry_authorized is not None and self.inference_enabled and self.ready() and context.is_active()
                                and request.context.valid_until.ToDatetime(tzinfo=timezone.utc) > self.clock()
                                and self.retry_authorized(request))

                    plan, text, model_version = compose(request, timeout, self.provider,
                                                        full_refusals=self.generation, can_retry=can_retry)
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
        if knowledge_facts(request):
            plan = {"status": "INSUFFICIENT_DATA", "blocks": [], "action_ids": [], "clarify_target_ids": []}
            return render_plan(plan, request, self.catalog, help_pb2.RESPONSE_SOURCE_TEMPLATE, "", reason, now)
        return fallback(request, self.catalog, reason, now)

    def ParseQuestion(self, request, context):
        with observe_parse(request.audience, context):
            if request.audience not in (help_pb2.AUDIENCE_CLIENT, help_pb2.AUDIENCE_ANALYST) or not valid_question(request.question):
                context.abort(grpc.StatusCode.INVALID_ARGUMENT, "Invalid question")
            if not self.inference_enabled or "finance-selector" not in self.routes or not self.ready():
                context.abort(grpc.StatusCode.UNAVAILABLE, "Intent parser unavailable")
            remaining = context.time_remaining()
            timeout = min(MODEL_BUDGET_SECONDS, remaining - 0.3) if remaining is not None else MODEL_BUDGET_SECONDS
            if timeout <= 0 or not context.is_active():
                context.abort(grpc.StatusCode.DEADLINE_EXCEEDED, "Intent parser deadline")
            if not self.slots.acquire(blocking=False):
                context.abort(grpc.StatusCode.RESOURCE_EXHAUSTED, "Intent parser busy")
            try:
                return parse_question(request.question, self.provider, timeout)
            except self.timeout_error:
                context.abort(grpc.StatusCode.DEADLINE_EXCEEDED, "Intent parser deadline")
            except (self.output_error, PlanError):
                context.abort(grpc.StatusCode.DATA_LOSS, "Invalid intent plan")
            except Exception:
                context.abort(grpc.StatusCode.UNAVAILABLE, "Intent parser unavailable")
            finally:
                self.slots.release()

    def Guide(self, request, context):
        remaining = context.time_remaining()
        timeout = min(MODEL_BUDGET_SECONDS, remaining - 0.3) if remaining is not None else MODEL_BUDGET_SECONDS

        def classify(prompt, facts, schema, budget):
            if not self.inference_enabled or "guide" not in self.routes or not self.ready():
                raise GuidanceProviderError("MODEL_UNAVAILABLE")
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
