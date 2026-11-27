"""Bounded client prose generation; deterministic guards are not an entailment proof."""
import json
import re
from pathlib import Path
from google.protobuf.json_format import MessageToDict

from proto.assistant import help_pb2
from .composition_actions import command_support
from .context_selection import question_candidates
from .prose_validation import validate_claims
from .render import expand_required, fallback_plan, render_plan
from .validation import PlanError, relevant_statement, validate_plan

POLICY = json.loads((Path(__file__).resolve().parents[3] / "pkg/assistanthelp/composition-policy.json").read_text())
VERSION = POLICY["version"]

TASKS = {
    help_pb2.HELP_MODE_NEXT_STEP: "Что делать дальше по этой заявке?",
    help_pb2.HELP_MODE_REQUIREMENT: "Объясни выбранное требование к документам и следующий доступный шаг.",
    help_pb2.HELP_MODE_ASSESSMENT: "Объясни актуальную оценку заявки и её ограничения.",
    help_pb2.HELP_MODE_COMPARE_OPTIONS: "Сравни все выбранные рассчитанные варианты с учётом подтверждённой потребности клиента.",
    help_pb2.HELP_MODE_DECISION: "Объясни актуальное решение и следующий доступный шаг.",
    help_pb2.HELP_MODE_CASE_SUMMARY: "Составь резюме существенных фактов заявки и предложи следующий допустимый шаг.",
    help_pb2.HELP_MODE_CHANGES: "Объясни выбранные изменения после обновления заявки.",
}


def validate_text(text, source, limit):
    if not isinstance(text, str) or not text.strip() or len(text) > limit or any(ord(c) < 32 and c not in "\n\t" for c in text):
        raise PlanError("Invalid generated text")
    if any(re.search(p, text.casefold()) for p in POLICY["forbidden_patterns"]):
        raise PlanError("Unsupported product or markup")
    validate_claims(text, source, POLICY)


def compose(request, timeout, provider, full_refusals=False):
    base = expand_required(fallback_plan(request), request)
    statements = {s.id: s for s in request.context.statements}
    if request.mode == help_pb2.HELP_MODE_QUESTION:
        candidates = question_candidates(request, [s for s in request.context.statements if relevant_statement(s, request)])
    else:
        ids = {s["statement_id"] for b in base["blocks"] for s in b["selections"]}
        candidates = [s for s in request.context.statements if s.id in ids]
    # Do not silently truncate facts, their meaning, or mandatory companion chains.
    if (not candidates and not full_refusals) or len(candidates) > 18:
        raise PlanError("Too many composition facts")
    references = {i: s.id for i, s in enumerate(candidates, 1)}
    facts = {i: {"topic":help_pb2.StatementTopic.Name(statements[key].topic).removeprefix("STATEMENT_TOPIC_"),
                 "text":next(v.text for v in statements[key].variants if v.id == "detailed")}
             for i, key in references.items()}
    actions = [{"label": a.label, "kind": help_pb2.ActionKind.Name(a.kind)} for a in request.context.actions]
    payload = {"question": request.question or TASKS.get(request.mode, "Уточни вопрос по заявке."),
               "context_facts": [{"id": i, **fact, "required": statements[references[i]].required} for i, fact in facts.items()],
               "actions": actions, "context_complete": len(candidates) == len(request.context.statements)}
    if len(json.dumps(payload, ensure_ascii=False)) > 10000:
        raise PlanError("Composition context too large")
    analyst = request.context.audience == help_pb2.AUDIENCE_ANALYST
    limit = (800 if analyst else 180) if request.detail == help_pb2.DETAIL_CONCISE else 900
    payload["role"] = "analyst" if analyst else "entrepreneur"
    for field in ("interface_context", "current_offer"):
        if hasattr(request.context, field) and request.context.HasField(field):
            payload[field] = MessageToDict(getattr(request.context, field), preserving_proto_field_name=True)
    for field in ("documents", "active_request_ids"):
        if hasattr(request.context, field):
            payload[field] = [MessageToDict(item, preserving_proto_field_name=True) if hasattr(item, "DESCRIPTOR") else item for item in getattr(request.context, field)]
    if hasattr(request, "untrusted_screen") and request.HasField("untrusted_screen"):
        payload["untrusted_screen"] = MessageToDict(request.untrusted_screen, preserving_proto_field_name=True)
    if hasattr(request, "untrusted_history"):
        payload["untrusted_history"] = [MessageToDict(item, preserving_proto_field_name=True) for item in request.untrusted_history]
    if len(json.dumps(payload, ensure_ascii=False)) > 14000:
        raise PlanError("Composition context too large")
    schema = {"type":"object", "properties": {
        "status":{"type":"string", "enum":["ANSWERED","CLARIFY","OUT_OF_SCOPE","INSUFFICIENT_DATA"]},
        "text":{"type":"string", "maxLength":limit},
        "facts":{"type":"array", "items":{"type":"integer", "enum":list(facts)}, "maxItems":18, "uniqueItems":True}},
        "required":["status","text","facts"], "additionalProperties":False}
    if facts and request.mode != help_pb2.HELP_MODE_QUESTION:
        schema["properties"]["status"]["enum"] = ["ANSWERED"]
        schema["properties"]["facts"]["minItems"] = 1
    if not facts:
        schema["properties"]["facts"] = {"type":"array","items":{"type":"integer"},"maxItems":0}
    role_instruction = (
        "Ты помогаешь аналитику. Рекомендация: допустимый шаг, проверенные основания, неопределённости, доступное действие. Учитывай подтверждённые потребности клиента: банковская допустимость не доказывает полезность суммы. Уже открытый запрос данных повторно не создавай."
        if analyst else
        "Ты помогаешь предпринимателю: объясняй текущий экран, ошибки, документы, статус и следующий шаг. Для оценки финансирования нужны подтверждённые расходы, собственные средства и этапность. Для навигации эти сведения не требуются."
    )
    prompt = POLICY["product"] + "\n" + POLICY["instructions"] + "\n" + role_instruction + f" Ответ до {limit} символов; кратко и по существу."
    result, version = provider(prompt, payload, schema, timeout)
    if not isinstance(result, dict) or set(result) != {"status","text","facts"} or type(result["status"]) is not str or result["status"] not in schema["properties"]["status"]["enum"]:
        raise PlanError("Invalid composition")
    refs = result["facts"]
    ids = [references[i] for i in refs if type(i) is int and i in references] if isinstance(refs, list) else []
    if not isinstance(refs, list) or len(refs) > 18 or len(ids) != len(refs) or len(set(ids)) != len(ids):
        raise PlanError("Invalid composition citations")
    status = result["status"]
    if status != "ANSWERED":
        if request.mode != help_pb2.HELP_MODE_QUESTION:
            raise PlanError("Unsupported status for selected mode")
        # Clarification references still point only to server-owned facts and navigation.
        plan = {"status": status, "blocks": [], "action_ids": [],
                "clarify_target_ids": [t.id for t in request.context.targets[:3]] if status == "CLARIFY" else []}
        validate_plan(plan, request)
        if full_refusals:
            if status == "OUT_OF_SCOPE" and ids:
                raise PlanError("Refusal must not invent fact support")
            if ids:
                variant="detailed" if request.detail==help_pb2.DETAIL_DETAILED else "concise"
                targets={statements[i].target_id for i in ids}
                supported={"status":"ANSWERED","blocks":[{"kind":"DETAILS","selections":[{"statement_id":i,"variant_id":variant} for i in ids]}],"action_ids":[a.id for a in request.context.actions if a.target_id in targets][:3],"clarify_target_ids":[]}
                supported=expand_required(supported,request)
                plan={**supported,"status":status,"clarify_target_ids":plan["clarify_target_ids"]}
            validate_plan(plan,request)
            selected={item["statement_id"] for block in plan["blocks"] for item in block["selections"]}
            grounded=[s for s in candidates if s.id in selected] if selected else candidates
            source=POLICY["product"]+" "+" ".join(v.text for s in grounded for v in s.variants)
            source+=" "+command_support(result["text"],[a for a in request.context.actions if a.id in plan["action_ids"]],request.context.interface_context,POLICY["disabled_command_patterns"])
            validate_text(result["text"],source,limit)
            return plan,result["text"].strip(),version
        return plan, "", version
    main = [i for i in ids if statements[i].topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY]
    if not main:
        raise PlanError("Missing composition support")
    if request.mode == help_pb2.HELP_MODE_QUESTION or full_refusals:
        variant = "detailed" if request.detail == help_pb2.DETAIL_DETAILED else "concise"
        targets = {statements[i].target_id for i in ids}
        plan = {"status":"ANSWERED", "blocks":[{"kind": "COMPARISON" if request.mode == help_pb2.HELP_MODE_COMPARE_OPTIONS else "CHANGES" if request.mode == help_pb2.HELP_MODE_CHANGES else "DETAILS", "selections":[{"statement_id":i,"variant_id":variant} for i in ids]}],
                "action_ids":[a.id for a in request.context.actions if a.target_id in targets][:3], "clarify_target_ids":[]}
        plan = expand_required(plan, request)
        if request.mode == help_pb2.HELP_MODE_COMPARE_OPTIONS:
            covered = {statements[i].target_id for i in ids if statements[i].topic == help_pb2.STATEMENT_TOPIC_OPTION}
            if not set(request.target_ids) <= covered:
                raise PlanError("Omitted selected option")
    else:
        plan = {**base,"status":"ANSWERED"} if full_refusals else base
        if not {s["statement_id"] for b in base["blocks"] for s in b["selections"] if statements[s["statement_id"]].topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY} <= set(ids):
            raise PlanError("Omitted selected fact")
    validate_plan(plan, request)
    selected = {s["statement_id"] for b in plan["blocks"] for s in b["selections"]}
    source = POLICY["product"] + " " + " ".join(v.text for item in request.context.statements if item.id in selected for v in item.variants)
    source += " " + " ".join(a.label for a in request.context.actions if a.id in plan["action_ids"])
    source += " " + command_support(result["text"], [a for a in request.context.actions if a.id in plan["action_ids"]], request.context.interface_context, POLICY["disabled_command_patterns"])
    validate_text(result["text"], source, limit)
    return plan, result["text"].strip(), version


def protected_statement_ids(request):
    # Warnings and financial terms survive regardless of the block chosen remotely.
    protected_topics = {help_pb2.STATEMENT_TOPIC_DATA_QUALITY, help_pb2.STATEMENT_TOPIC_OPTION, help_pb2.STATEMENT_TOPIC_AFFORDABILITY}
    return {s.id for s in request.context.statements if s.required or s.topic in protected_topics or s.id == "s:current-offer"} | {
        key for s in request.context.statements for key in s.companion_ids}


def render_composition(plan, text, request, catalog, model, now):
    response = render_plan(plan, request, catalog, help_pb2.RESPONSE_SOURCE_MODEL, model, "NONE", now, enforce_length=False)
    if not text:
        # Only the status was selected by the model; the visible text is a catalog phrase.
        response.source = help_pb2.RESPONSE_SOURCE_TEMPLATE
        response.model_version = ""
        response.prompt_version = "help-rules-v1"
        return response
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
