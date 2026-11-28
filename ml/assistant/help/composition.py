"""Bounded client prose generation; deterministic guards are not an entailment proof."""
import json
import re
import time
import unicodedata

from proto.assistant import help_pb2
from .composition_actions import command_support
from .context_selection import project_request, question_candidates
from .prompts import POLICY, help_prompt
from .prose_validation import source_bound, validate_claims
from .observability import note_repair, note_validation_error
from .render import control_plan, expand_required, fallback_plan, render_plan
from .validation import PlanError, validate_plan

VERSION = POLICY["version"]
PRIVATE_SCORE = re.compile(POLICY["private_score_pattern"])

TASKS = {
    help_pb2.HELP_MODE_NEXT_STEP: "Что делать дальше по этой заявке?",
    help_pb2.HELP_MODE_REQUIREMENT: "Объясни, какой документ нужен, за какой период и что известно о его проверке. Доступные действия уже показаны под ответом.",
    help_pb2.HELP_MODE_ASSESSMENT: "Объясни актуальную оценку заявки и её ограничения.",
    help_pb2.HELP_MODE_COMPARE_OPTIONS: "Сравни все выбранные рассчитанные варианты с учётом подтверждённой потребности клиента.",
    help_pb2.HELP_MODE_DECISION: "Объясни актуальное решение и следующий доступный шаг.",
    help_pb2.HELP_MODE_CASE_SUMMARY: "Составь резюме существенных фактов заявки и предложи следующий допустимый шаг.",
    help_pb2.HELP_MODE_CHANGES: "Объясни выбранные изменения после обновления заявки.",
}


def compact_question(text):
    # Repeated greetings and pasted sentences add prefill work without new facts.
    return re.sub(r"([^.!?\n]{1,80}[.!?])(?:\s*\1){2,}", r"\1", text)


def validate_text(text, source, limit):
    if not isinstance(text, str) or any(unicodedata.category(c) in ("Cc", "Cf", "Cs") and c not in "\n\t" for c in text):
        raise PlanError("Invalid generated text")
    if any(re.search(p, text.casefold()) for p in POLICY["forbidden_patterns"]):
        raise PlanError("Unsupported product or markup")
    validate_claims(text, source, POLICY)
    if not text.strip() or len(text) > limit:
        raise PlanError("TEXT_LENGTH")


def compose(request, timeout, provider, full_refusals=False, can_retry=None):
    deadline = time.monotonic() + timeout
    original = request.SerializeToString(deterministic=True)
    scoped = project_request(request)
    controlled = control_plan(scoped)
    if controlled is not None:
        return controlled, "", ""
    base = expand_required(fallback_plan(scoped), scoped)
    if scoped.mode == help_pb2.HELP_MODE_QUESTION:
        candidates = question_candidates(scoped, list(scoped.context.statements))
    else:
        selected = {s["statement_id"] for b in base["blocks"] for s in b["selections"]}
        candidates = [s for s in scoped.context.statements if s.id in selected]
    if len(candidates) > (18 if scoped.mode == help_pb2.HELP_MODE_QUESTION else 80):
        raise PlanError("Too many composition facts")
    targets = {s.target_id for s in candidates}
    actions = [a for a in scoped.context.actions if a.target_id in targets]
    analyst = scoped.context.audience == help_pb2.AUDIENCE_ANALYST
    evidence = {e.id: e for e in scoped.context.evidence}
    facts = [{"id": i, "topic": help_pb2.StatementTopic.Name(s.topic).removeprefix("STATEMENT_TOPIC_"),
              "text": next(v.text for v in s.variants if v.id == "detailed"), "required": s.required,
              "sources": [{"kind": help_pb2.EvidenceKind.Name(evidence[key].kind).removeprefix("EVIDENCE_KIND_"),
                           "state": help_pb2.EvidenceState.Name(evidence[key].state).removeprefix("EVIDENCE_STATE_")}
                          for key in s.evidence_ids if key in evidence]}
             for i, s in enumerate(candidates, 1)]
    payload = {"question": PRIVATE_SCORE.sub(r"\1", compact_question(scoped.question)) or TASKS[scoped.mode],
               "context_facts": facts, "context_complete": False,
               "actions": [a.label for a in actions]}
    packet = json.dumps(payload, ensure_ascii=False, separators=(",", ":"))
    if len(packet) > 10000:
        raise PlanError("Composition context too large")
    finance = bool(candidates) and scoped.mode == help_pb2.HELP_MODE_QUESTION and all(
        s.required and s.topic == help_pb2.STATEMENT_TOPIC_AFFORDABILITY for s in candidates)
    limit = (800 if analyst else 180) if scoped.detail == help_pb2.DETAIL_CONCISE else 900
    statuses = ["ANSWERED"]
    if scoped.mode == help_pb2.HELP_MODE_QUESTION:
        statuses += ["OUT_OF_SCOPE", "INSUFFICIENT_DATA"]
        if scoped.context.targets:
            statuses.append("CLARIFY")

    def attempt(budget, length, correction=""):
        schema = {"type": "object", "properties": {
            "status": {"type": "string", "enum": list(statuses)},
            "text": {"type": "string", "maxLength": length},
            "facts": {"type": "array", "items": {"type": "integer", "enum": list(range(1, len(facts) + 1))},
                      "maxItems": 18, "uniqueItems": True}},
            "required": ["status", "text", "facts"], "additionalProperties": False}
        if scoped.mode != help_pb2.HELP_MODE_QUESTION:
            schema["properties"]["facts"]["minItems"] = 1
        prompt = help_prompt(scoped, length, finance, correction)
        result, version = provider(prompt, json.loads(packet), schema, budget)
        if version != POLICY["model_version"]:
            raise PlanError("Unknown model version")
        return _validate_result(scoped, base, candidates, actions, result, statuses, length, full_refusals), version

    try:
        (plan, text), version = attempt(timeout, limit)
    except PlanError as error:
        code = str(error)
        recover_with_facts = code in {
            "Ungrounded number", "Ungrounded financial field", "Ungrounded assertion or action",
            "Unsupported document purpose", "Unsupported notification", "Unsupported case claim", "Unknown button",
        }
        if recover_with_facts:
            note_validation_error(error)
            return base, None, ""
        if code not in POLICY["repair_codes"]:
            raise
        remaining = deadline - time.monotonic()
        if remaining <= 0 or request.SerializeToString(deterministic=True) != original:
            raise
        if can_retry is None or not can_retry():
            note_validation_error(error)
            return base, None, ""
        note_repair("attempted")
        try:
            (plan, text), version = attempt(remaining, min(limit, 120), code)
        except Exception:
            note_repair("failed")
            raise
        note_repair("succeeded")
    return plan, text, version


def _validate_result(request, base, candidates, actions, result, statuses, limit, full_refusals):
    if not isinstance(result, dict) or set(result) != {"status", "text", "facts"} or result["status"] not in statuses:
        raise PlanError("Invalid composition")
    refs, text, status = result["facts"], result["text"], result["status"]
    if not isinstance(refs, list) or len(refs) > 18 or any(type(i) is not int or not 1 <= i <= len(candidates) for i in refs):
        raise PlanError("Invalid composition citations")
    if not isinstance(text, str) or any(unicodedata.category(c) in ("Cc", "Cf", "Cs") and c not in "\n\t" for c in text):
        raise PlanError("Invalid generated text")
    if status == "OUT_OF_SCOPE" or status != "ANSWERED" and not refs:
        if refs:
            raise PlanError("Refusal must not invent fact support")
        if status != "OUT_OF_SCOPE" and base["status"] == "ANSWERED" and all(
                s.topic == help_pb2.STATEMENT_TOPIC_DATA_QUALITY for s in candidates):
            return base, None
        targets = [t.id for t in request.context.targets[:3]] if status == "CLARIFY" else []
        plan = {"status": status, "blocks": [], "action_ids": [], "clarify_target_ids": targets}
        validate_plan(plan, request)
        return plan, ""

    # Missing citations are repairable only when the identical source phrase is
    # independently available. Formatting errors cannot hide an unsupported claim.
    if not refs:
        if text.strip() and any(text.strip() == v.text.strip() for s in candidates for v in s.variants):
            raise PlanError("CITATION_MISSING")
        raise PlanError("Missing composition support")
    cited = [candidates[i - 1] for i in dict.fromkeys(refs)]
    ids = {s.id for s in cited}
    if request.mode == help_pb2.HELP_MODE_COMPARE_OPTIONS:
        covered = {s.target_id for s in cited if s.topic == help_pb2.STATEMENT_TOPIC_OPTION}
        if not set(request.target_ids) <= covered:
            raise PlanError("Omitted selected option")
    targets = {s.target_id for s in cited}
    variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
    kind = {help_pb2.HELP_MODE_COMPARE_OPTIONS: "COMPARISON", help_pb2.HELP_MODE_CHANGES: "CHANGES"}.get(request.mode, "DETAILS")
    plan = {"status": "ANSWERED", "blocks": [{"kind": kind, "selections": [
        {"statement_id": s.id, "variant_id": variant} for s in cited]}],
        "action_ids": [a.id for a in actions if a.target_id in targets][:3], "clarify_target_ids": []}
    validate_plan(plan, request, proposed=True)
    if request.mode != help_pb2.HELP_MODE_QUESTION and not full_refusals:
        main_ids = {s.id for s in candidates if s.topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY}
        if not main_ids <= ids:
            raise PlanError("Omitted selected fact")
        plan = base
    plan = expand_required(plan, request)
    if status != "ANSWERED":
        if len(set(refs)) != len(refs):
            raise PlanError("Invalid composition citations")
        plan["status"] = status
        if status == "CLARIFY":
            plan["clarify_target_ids"] = [t.id for t in request.context.targets if t.id in targets][:3]
        validate_plan(plan, request)
        return plan, ""
    validate_plan(plan, request)
    supported = {s["statement_id"] for b in plan["blocks"] for s in b["selections"]}
    source = POLICY["product"] + " " + " ".join(
        v.text for s in candidates if s.id in supported for v in s.variants)
    source += " " + command_support(text, [a for a in actions if a.id in plan["action_ids"]],
                                    request.context.interface_context, POLICY["disabled_command_patterns"])
    # An unproved paraphrase cannot be repaired as a length/citation defect.
    # Preserve the verified plan and let the server render the supported facts.
    selected_actions = [a for a in actions if a.id in plan["action_ids"]]
    proven = source_bound(text, [s for s in candidates if s.id in supported], selected_actions,
                          request.context.interface_context.commands, POLICY)
    try:
        validate_text(text, source, limit)
    except PlanError as error:
        if str(error) == "TEXT_LENGTH" and text.strip() and not proven:
            raise PlanError("Unsupported case claim") from error
        raise
    if not proven:
        if len(set(refs)) != len(refs):
            raise PlanError("Invalid composition citations")
        return base, None
    if len(set(refs)) != len(refs):
        raise PlanError("CITATION_DUPLICATE")
    return plan, text.strip()


def protected_statement_ids(request):
    # Warnings and financial terms survive regardless of the block chosen remotely.
    protected_topics = {help_pb2.STATEMENT_TOPIC_DATA_QUALITY, help_pb2.STATEMENT_TOPIC_OPTION, help_pb2.STATEMENT_TOPIC_AFFORDABILITY}
    return {s.id for s in request.context.statements if s.required or s.topic in protected_topics or s.id == "s:current-offer"} | {
        key for s in request.context.statements for key in s.companion_ids}


def render_composition(plan, text, request, catalog, model, now):
    if not text:
        reason = "INVALID_MODEL_OUTPUT" if text is None else "NONE"
        return render_plan(plan, request, catalog, help_pb2.RESPONSE_SOURCE_TEMPLATE, "", reason, now)
    response = render_plan(plan, request, catalog, help_pb2.RESPONSE_SOURCE_MODEL, model, "NONE", now, enforce_length=False)
    if response.source != help_pb2.RESPONSE_SOURCE_MODEL:
        return response
    # Keep limitations and required companions verbatim. Metadata and buttons are server-owned.
    keep = []
    protected = protected_statement_ids(request)
    for block in response.blocks:
        items = [i for i in block.items if i.statement_id in protected]
        if items:
            keep.append(help_pb2.Block(kind=block.kind, items=items))
    total_limit = 5000 if request.context.audience == help_pb2.AUDIENCE_ANALYST else 1800
    if len(text) + sum(len(i.text) for b in keep for i in b.items) > total_limit:
        raise PlanError("Composition too long")
    del response.blocks[:]
    response.blocks.add(kind=help_pb2.BLOCK_KIND_SUMMARY).items.add(text=text)
    response.blocks.extend(keep)
    response.prompt_version = VERSION
    return response
