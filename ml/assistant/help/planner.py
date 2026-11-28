from proto.assistant import help_pb2

from .context_selection import advisor_composition, assessment_factor_question, project_request, source_review_question
from .prompts import POLICY, selector_prompt
from .render import expand_required, fallback_plan, question_topics
from .validation import PRIMARY_TOPICS, PlanError, relevant_statement

MAX_FACTS = 4
MAX_FACT_CHARS = 100
MAX_QUESTION_CHARS = 300


def _choices(request, base=None):
    is_question = request.mode == help_pb2.HELP_MODE_QUESTION
    quality_subject = is_question and source_review_question(request.question)
    primary = PRIMARY_TOPICS.get(request.mode)
    topics = question_topics(request.question) if is_question else ()
    chosen = set(request.target_ids)
    if base is None:
        base = fallback_plan(request)
    available = {
        selection["statement_id"]
        for block in base["blocks"] for selection in block["selections"]
    }
    candidates = [
        item for item in request.context.statements
        if (is_question or item.id in available)
        and relevant_statement(item, request)
        and (item.topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY or quality_subject)
        and (primary is None or item.topic in primary)
    ]

    def order(item):
        topic = help_pb2.StatementTopic.Name(item.topic).removeprefix("STATEMENT_TOPIC_")
        return (topic not in topics, item.target_id not in chosen, -item.priority, item.id)

    return sorted(candidates, key=order)[:MAX_FACTS]


FINANCIAL = {help_pb2.STATEMENT_TOPIC_AFFORDABILITY, help_pb2.STATEMENT_TOPIC_OPTION}


def structured_task(request):
    if advisor_composition(request):
        return False
    if request.mode in (help_pb2.HELP_MODE_COMPARE_OPTIONS, help_pb2.HELP_MODE_CASE_SUMMARY):
        return True
    if request.mode not in (help_pb2.HELP_MODE_QUESTION, help_pb2.HELP_MODE_ASSESSMENT, help_pb2.HELP_MODE_DECISION):
        return False
    if request.mode == help_pb2.HELP_MODE_QUESTION and (source_review_question(request.question) or
            not request.target_ids and assessment_factor_question(request.question)):
        return True
    material = [s for s in request.context.statements if s.topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY]
    return len(material) >= 2 and any(s.topic in FINANCIAL for s in material)


def structured_plan(request, base, focus):
    # The model chooses emphasis. The server owns the rest of the answer,
    # including all verified financial figures, caveats and local actions.
    if request.mode == help_pb2.HELP_MODE_QUESTION:
        variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
        selections = [{"statement_id": focus.id, "variant_id": variant}]
        for b in base["blocks"]:
            selections.extend(s for s in b["selections"] if s["statement_id"] != focus.id)
        base = {"status": "ANSWERED", "blocks": [{"kind": "DETAILS", "selections": selections}],
                "action_ids": [], "clarify_target_ids": []}
    else:
        statements = {s.id: s for s in request.context.statements}
        for block in base["blocks"]:
            if request.mode == help_pb2.HELP_MODE_CASE_SUMMARY:
                block["selections"] = [s for s in block["selections"] if (
                    s["statement_id"] == focus.id or statements[s["statement_id"]].required
                    or statements[s["statement_id"]].topic != help_pb2.STATEMENT_TOPIC_PROFILE)]
            block["selections"].sort(key=lambda s: s["statement_id"] != focus.id)
        base["blocks"] = [b for b in base["blocks"] if b["selections"]]
    plan = expand_required(base, request)
    selected = {s["statement_id"] for b in plan["blocks"] for s in b["selections"]}
    targets = {s.target_id for s in request.context.statements if s.id in selected}
    plan["action_ids"] = [a.id for a in request.context.actions if a.target_id in targets][:3]
    if request.mode == help_pb2.HELP_MODE_CASE_SUMMARY and len(selected) == len(request.context.statements):
        plan["status"] = "ANSWERED"
    return plan


def has_single_factor(request):
    return (request.mode == help_pb2.HELP_MODE_QUESTION and not request.target_ids and
            assessment_factor_question(request.question) and len(_choices(request)) <= 1)


def can_answer_next_step_directly(request):
    # The sole verified next step cannot be improved by selecting it with a model.
    return (request.context.audience == help_pb2.AUDIENCE_CLIENT
            and request.mode == help_pb2.HELP_MODE_NEXT_STEP
            and len(_choices(request)) == 1)


def build_prompt(request, choices=None):
    request = project_request(request)
    if choices is None:
        choices = _choices(request)
    can_clarify = request.mode == help_pb2.HELP_MODE_QUESTION and fallback_plan(request)["status"] == "CLARIFY"
    prompt = selector_prompt(request, can_clarify)
    question = request.question
    if len(question) > MAX_QUESTION_CHARS:
        question = question[:179] + "…" + question[-120:]
    facts = {
        "q": question or help_pb2.HelpMode.Name(request.mode).removeprefix("HELP_MODE_"),
        "f": [
            [i, next(v.text for v in fact.variants if v.id == "concise")[:MAX_FACT_CHARS]]
            for i, fact in enumerate(choices, 1)
        ],
    }
    return prompt, facts


def plan_answer(request, timeout, generate_json):
    request = project_request(request)
    base = fallback_plan(request)
    choices = _choices(request, base)
    is_question = request.mode == help_pb2.HELP_MODE_QUESTION
    can_clarify = is_question and base["status"] == "CLARIFY"
    allowed = list(range(0 if can_clarify else 1, len(choices) + 1))
    if not allowed:
        raise PlanError("No relevant facts")
    prompt, facts = build_prompt(request, choices)
    schema = {
        "type": "object",
        "properties": {"i": {"type": "integer", "enum": allowed}},
        "required": ["i"],
        "additionalProperties": False,
    }
    result, version = generate_json(prompt, facts, schema, timeout)
    if version != POLICY["model_version"]:
        raise PlanError("Unknown model version")
    if not isinstance(result, dict) or set(result) != {"i"} or type(result["i"]) is not int or result["i"] not in allowed:
        raise PlanError("Invalid fact reference")

    if result["i"] == 0:
        return base, version

    focus = choices[result["i"] - 1]
    if structured_task(request):
        return structured_plan(request, base, focus), version
    if is_question:
        variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
        return {
            "status": "ANSWERED",
            "blocks": [{"kind": "DETAILS", "selections": [{"statement_id": focus.id, "variant_id": variant}]}],
            "action_ids": [a.id for a in request.context.actions if a.target_id == focus.target_id][:3],
            "clarify_target_ids": [],
        }, version

    # Keep the verified comparison, required caveats and permitted actions.
    # Model selection changes the emphasis, never the numbers or allowed actions.
    for block in base["blocks"]:
        block["selections"].sort(key=lambda s: s["statement_id"] != focus.id)
    return base, version
