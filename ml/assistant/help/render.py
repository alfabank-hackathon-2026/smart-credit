from datetime import timezone
from proto.assistant import help_pb2

from .context_selection import advisor_composition, assessment_factor_question, project_request, question_control, topic_names
from .prompts import POLICY
from .validation import BLOCK, STATUS, PlanError, has_primary_context, relevant_statement


_REASON = {
    "NONE": help_pb2.FALLBACK_REASON_NONE,
    "MODEL_UNAVAILABLE": help_pb2.FALLBACK_REASON_MODEL_UNAVAILABLE,
    "MODEL_TIMEOUT": help_pb2.FALLBACK_REASON_MODEL_TIMEOUT,
    "INVALID_MODEL_OUTPUT": help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT,
    "QUEUE_FULL": help_pb2.FALLBACK_REASON_QUEUE_FULL,
    "INPUT_TOO_LARGE": help_pb2.FALLBACK_REASON_INPUT_TOO_LARGE,
    "NO_SUPPORTED_CONTEXT": help_pb2.FALLBACK_REASON_NO_SUPPORTED_CONTEXT,
}


def _main_block(request):
    return {help_pb2.HELP_MODE_CASE_SUMMARY: "SUMMARY", help_pb2.HELP_MODE_COMPARE_OPTIONS: "COMPARISON",
            help_pb2.HELP_MODE_CHANGES: "CHANGES"}.get(request.mode, "DETAILS")


def expand_required(plan: dict, request) -> dict:
    if plan["status"] in ("OUT_OF_SCOPE", "INSUFFICIENT_DATA", "CLARIFY"):
        return plan
    statements = {item.id: item for item in request.context.statements}
    blocks = [{"kind": item["kind"], "selections": list(item["selections"])} for item in plan["blocks"]]
    seen = {selection["statement_id"] for block in blocks for selection in block["selections"]}
    pending = [item.id for item in request.context.statements if item.required and relevant_statement(item, request)]
    pending += [selection["statement_id"] for block in blocks for selection in block["selections"]]
    while pending:
        key = pending.pop(0)
        item = statements[key]
        if key not in seen:
            kind = "LIMITATIONS" if item.topic == help_pb2.STATEMENT_TOPIC_DATA_QUALITY else _main_block(request)
            block = next((block for block in blocks if block["kind"] == kind), None)
            if block is None:
                block = {"kind": kind, "selections": []}
                blocks.append(block)
            variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
            block["selections"].append({"statement_id": key, "variant_id": variant})
            seen.add(key)
        pending.extend(linked for linked in item.companion_ids if linked not in seen)
    return {**plan, "blocks": blocks}


def question_topics(question: str) -> tuple[str, ...]:
    return tuple(topic_names(question))


def control_plan(request):
    status = None
    targets = []
    if request.mode == help_pb2.HELP_MODE_QUESTION:
        status = question_control(request.question)
        if not status and not request.target_ids and not topic_names(request.question) and not advisor_composition(request):
            status = "CLARIFY"
        if not status and not request.context.statements:
            status = "INSUFFICIENT_DATA"
        if status == "CLARIFY":
            targets = [t.id for t in request.context.targets[:3] if t.id in request.target_ids]
            if not targets:
                status = "INSUFFICIENT_DATA"
    elif not has_primary_context(request):
        status = "INSUFFICIENT_DATA"
    if status:
        return {"status": status, "blocks": [], "action_ids": [], "clarify_target_ids": targets}
    return None


def workflow_plan(request):
    if request.mode != help_pb2.HELP_MODE_NEXT_STEP or request.target_ids or not request.context.HasField("interface_context"):
        return None
    step = next((item for item in request.context.statements if item.id == "s:application" and item.topic == help_pb2.STATEMENT_TOPIC_NEXT_STEP), None)
    if step is None:
        return None
    variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
    return {
        "status": "ANSWERED",
        "blocks": [{"kind": "NEXT_STEPS", "selections": [{"statement_id": step.id, "variant_id": variant}]}],
        "action_ids": [action.id for action in request.context.actions if action.id == "open:application"],
        "clarify_target_ids": [],
    }


def fallback_plan(request) -> dict:
    controlled = control_plan(request)
    if controlled is not None:
        return controlled
    if advisor_composition(request):
        if all(not s.required for s in request.context.statements):
            return {"status": "INSUFFICIENT_DATA", "blocks": [], "action_ids": [], "clarify_target_ids": []}
        variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
        selections = [{"statement_id": s.id, "variant_id": variant} for s in request.context.statements]
        return {"status": "ANSWERED", "blocks": [{"kind": "DETAILS", "selections": selections}],
                "action_ids": [a.id for a in request.context.actions], "clarify_target_ids": []}
    workflow = workflow_plan(request)
    if workflow is not None:
        return workflow
    if request.mode == help_pb2.HELP_MODE_QUESTION:
        topics = question_topics(request.question)
        if topics and request.context.statements and all(s.topic == help_pb2.STATEMENT_TOPIC_DATA_QUALITY for s in request.context.statements):
            topics = ("DATA_QUALITY",)
        if topics:
            items = sorted(request.context.statements, key=lambda item: (-item.priority, item.id))
            groups = [[item for item in items if relevant_statement(item, request) and
                       help_pb2.StatementTopic.Name(item.topic).removeprefix("STATEMENT_TOPIC_") == topic]
                      for topic in topics]
            if not request.target_ids and assessment_factor_question(request.question):
                ranked = [group[0] for group in groups if group] + [item for group in groups for item in group[1:]]
            else:
                ranked = [item for group in groups for item in group]
            selected = [{"statement_id": item.id, "variant_id": "detailed"} for item in ranked[:3]]
            if selected:
                ids = {r["statement_id"] for r in selected[:3]}
                targets = {item.target_id for item in request.context.statements if item.id in ids}
                return {"status": "ANSWERED", "blocks": [{"kind": "DETAILS", "selections": selected[:3]}],
                        "action_ids": [a.id for a in request.context.actions if a.target_id in targets][:3], "clarify_target_ids": []}
        targets = [item.id for item in request.context.targets[:3]]
        next_step = next((item for item in request.context.statements if item.topic == help_pb2.STATEMENT_TOPIC_NEXT_STEP), None)
        blocks = [{"kind": "NEXT_STEPS", "selections": [{"statement_id": next_step.id, "variant_id": "concise"}]}] if next_step else []
        return {"status": "CLARIFY" if targets else "INSUFFICIENT_DATA", "blocks": blocks, "action_ids": [], "clarify_target_ids": targets}
    if not has_primary_context(request):
        return {"status": "INSUFFICIENT_DATA", "blocks": [], "action_ids": [], "clarify_target_ids": []}
    selected = []
    chosen = set(request.target_ids)
    items = sorted(request.context.statements, key=lambda item: (not item.required, item.target_id not in chosen, -item.priority, item.id))
    for item in items:
        if relevant_statement(item, request) and (item.required or not chosen or item.target_id in chosen):
            selected.append({"statement_id": item.id, "variant_id": "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"})
        if len(selected) >= 18:
            break
    if not selected:
        return {"status": "INSUFFICIENT_DATA", "blocks": [], "action_ids": [], "clarify_target_ids": []}
    statements = {item.id: item for item in request.context.statements}
    main = [item for item in selected if statements[item["statement_id"]].topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY]
    limits = [item for item in selected if statements[item["statement_id"]].topic == help_pb2.STATEMENT_TOPIC_DATA_QUALITY]
    kind = _main_block(request)
    blocks = []
    if main:
        blocks.append({"kind": kind, "selections": main})
    if limits:
        blocks.append({"kind": "LIMITATIONS", "selections": limits})
    status = "PARTIAL" if request.mode == help_pb2.HELP_MODE_CASE_SUMMARY and limits else "ANSWERED"
    selected_targets = {statements[item["statement_id"]].target_id for item in main}
    action_ids = [item.id for item in request.context.actions if item.target_id in selected_targets][:3]
    return {"status": status, "blocks": blocks, "action_ids": action_ids, "clarify_target_ids": []}


def _plan_proto(plan: dict):
    result = help_pb2.AnswerPlan(status=STATUS[plan["status"]])
    for block in plan["blocks"]:
        result.blocks.add(kind=BLOCK[block["kind"]], selections=[help_pb2.Selection(**selection) for selection in block["selections"]])
    result.action_ids.extend(plan["action_ids"])
    result.clarify_target_ids.extend(plan["clarify_target_ids"])
    return result


def render_plan(plan: dict, request, catalog: dict, source: int, model_version: str, reason: str, now, *, enforce_length=True) -> help_pb2.HelpResponse:
    if source == help_pb2.RESPONSE_SOURCE_MODEL:
        if model_version != POLICY["model_version"] or reason != "NONE":
            raise PlanError("Unknown model version")
        if plan["status"] in ("OUT_OF_SCOPE", "CLARIFY", "INSUFFICIENT_DATA"):
            source, model_version = help_pb2.RESPONSE_SOURCE_TEMPLATE, ""
    elif source != help_pb2.RESPONSE_SOURCE_TEMPLATE or model_version:
        raise PlanError("Invalid response source")
    expanded = expand_required(plan, request)
    context = request.context
    statements = {item.id: item for item in context.statements}
    actions = {item.id: item for item in context.actions}
    targets = {item.id: item for item in context.targets}
    evidence = {item.id: item for item in context.evidence}
    response = help_pb2.HelpResponse(
        request_id=request.request_id,
        context_id=context.context_id,
        source_revision=context.source_revision,
        valid_until=context.valid_until,
        status=STATUS[expanded["status"]],
        source=source,
        model_version=model_version,
        prompt_version=POLICY["plan_version"] if source == help_pb2.RESPONSE_SOURCE_MODEL else POLICY["template_version"],
        catalog_version=catalog["version"],
        fallback_reason=_REASON[reason],
        plan=_plan_proto(expanded),
    )
    response.generated_at.FromDatetime(now.astimezone(timezone.utc))
    used = set()
    for block in expanded["blocks"]:
        rendered = response.blocks.add(kind=BLOCK[block["kind"]])
        for selection in block["selections"]:
            statement = statements[selection["statement_id"]]
            text = next(variant.text for variant in statement.variants if variant.id == selection["variant_id"])
            rendered.items.add(statement_id=statement.id, text=text, evidence_ids=statement.evidence_ids)
            used.update(statement.evidence_ids)
    if expanded["status"] in ("CLARIFY", "INSUFFICIENT_DATA", "OUT_OF_SCOPE"):
        response.blocks.add(kind=help_pb2.BLOCK_KIND_SUMMARY).items.add(text=catalog["phrases"][expanded["status"]])
    response.actions.extend(actions[key] for key in expanded["action_ids"])
    response.clarify_targets.extend(targets[key] for key in expanded["clarify_target_ids"])
    response.evidence.extend(evidence[key] for key in sorted(used))
    limit = 1800 if context.audience == help_pb2.AUDIENCE_CLIENT else 5000
    if enforce_length and sum(len(item.text) for block in response.blocks for item in block.items) > limit:
        response.ClearField("blocks")
        response.ClearField("evidence")
        response.ClearField("actions")
        response.ClearField("clarify_targets")
        response.blocks.add(kind=help_pb2.BLOCK_KIND_SUMMARY).items.add(text=catalog["phrases"]["LIMITED"])
        response.status = help_pb2.ANSWER_STATUS_PARTIAL
        response.source = help_pb2.RESPONSE_SOURCE_TEMPLATE
        response.prompt_version = POLICY["template_version"]
        response.model_version = ""
        response.plan.CopyFrom(_plan_proto({"status": "PARTIAL", "blocks": [], "action_ids": [], "clarify_target_ids": []}))
    return response


def fallback(request, catalog: dict, reason: str, now) -> help_pb2.HelpResponse:
    request = project_request(request)
    return render_plan(fallback_plan(request), request, catalog, help_pb2.RESPONSE_SOURCE_TEMPLATE, "", reason, now)


def limited_fallback(request, catalog: dict, now) -> help_pb2.HelpResponse:
    plan = {"status": "INSUFFICIENT_DATA", "blocks": [], "action_ids": [], "clarify_target_ids": []}
    return render_plan(plan, request, catalog, help_pb2.RESPONSE_SOURCE_TEMPLATE, "", "INPUT_TOO_LARGE", now)
