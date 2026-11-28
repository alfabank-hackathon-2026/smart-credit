"""Bounded client prose generation; deterministic guards are not an entailment proof."""
import json
import re
import time
import unicodedata

from proto.assistant import help_pb2
from .advisor_prose import FACTS_VERSION, compose_facts, compose_knowledge, knowledge_facts
from .composition_actions import command_support
from .context_selection import advisor_composition, project_request, question_candidates
from .prompts import POLICY, help_prompt
from .prose_validation import bound_key, bound_sentences, claim_pairs, navigation_phrases, source_bound, validate_text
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


def compose(request, timeout, provider, full_refusals=False, can_retry=None):
    deadline = time.monotonic() + timeout
    original = request.SerializeToString(deterministic=True)
    scoped = project_request(request)
    controlled = control_plan(scoped)
    if controlled is not None:
        return controlled, "", ""
    base = expand_required(fallback_plan(scoped), scoped)
    articles = knowledge_facts(scoped)
    question = PRIVATE_SCORE.sub(r"\1", compact_question(scoped.question))
    if articles and (len(articles) == 1 or not all(s.required for s in articles)):
        return compose_knowledge(scoped, articles, question, provider, deadline)
    if advisor_composition(scoped):
        return compose_facts(scoped, base, question, provider, deadline)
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


_UPLOAD_PENDING = re.compile(r"(?:Выписка загружена|Справка загружена|Документ загружен); следующий шаг — дождаться проверки документа\.")
_GENERIC_UPLOAD = re.compile(r"Документ загружен[,;] (?:ждите проверки|следующий шаг — дождаться проверки)\.")


def grounded_lead(text, cited, actions):
    # Resolve an abbreviated document reference only against one cited object.
    # Keep the exact document kind and the wait instruction together.
    uploads = {(s.target_id or s.id, v.text) for s in cited for v in s.variants if _UPLOAD_PENDING.fullmatch(v.text)}
    navigation = {phrase for a in actions for phrase in navigation_phrases(a)}
    pieces = bound_sentences(text)
    if len(uploads) == 1:
        specific = next(iter(uploads))[1]
        pieces = [specific if _GENERIC_UPLOAD.fullmatch(piece) else piece for piece in pieces]
    substantive = [piece for piece in pieces if piece not in navigation]
    if substantive:
        # The corresponding actions are already rendered as buttons.
        return " ".join(substantive)
    for action in actions:
        if action.label.startswith("Открыть ") and text in navigation_phrases(action) and text.endswith(", чтобы продолжить."):
            return "Откройте " + action.label.removeprefix("Открыть ") + ", чтобы продолжить."
    return text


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
    selected_statements = [s for s in candidates if s.id in supported]
    commands = request.context.interface_context.commands
    lead = grounded_lead(text.strip(), cited, selected_actions)
    proven = source_bound(lead, selected_statements, selected_actions, commands, POLICY)
    try:
        validate_text(text, source, limit)
    except PlanError as error:
        if str(error) == "TEXT_LENGTH" and text.strip() and not proven:
            raise PlanError("Unsupported case claim") from error
        raise
    if not proven:
        if len(set(refs)) != len(refs):
            raise PlanError("Invalid composition citations")
        note_validation_error(PlanError("Unsupported case claim"))
        # Keep a separately proven claim. A causal explanation requires its
        # own evidence, even when its opening sentence is supported.
        originals = {bound_key(unit) for s in cited for v in s.variants for unit in composition_units(v.text)}
        clauses = [re.split(r", (?:поэтому|потому что) ", sentence)[0] for sentence in bound_sentences(lead)]
        clauses = [part if part.endswith((".", "?", "!")) else part + "." for part in clauses]
        lead = next((part for part in clauses if bound_key(part) in originals
                     and source_bound(part, selected_statements, selected_actions, commands, POLICY)), "")
        if not lead:
            return base, None
    validate_text(lead, source, limit)
    if len(set(refs)) != len(refs):
        raise PlanError("CITATION_DUPLICATE")
    return plan, lead


def protected_statement_ids(request):
    # Warnings and financial terms survive regardless of the block chosen remotely.
    protected_topics = {help_pb2.STATEMENT_TOPIC_DATA_QUALITY, help_pb2.STATEMENT_TOPIC_OPTION, help_pb2.STATEMENT_TOPIC_AFFORDABILITY}
    return {s.id for s in request.context.statements if s.required or s.topic in protected_topics or s.id == "s:current-offer"} | {
        key for s in request.context.statements for key in s.companion_ids}


def composition_units(text):
    # A later amount may refer to the product, period or unit named earlier.
    return [text] if re.search(r"[0-9]", text) else bound_sentences(text)


def composed_blocks(text, canonical, statements, protected):
    summary = help_pb2.BlockItem(text=text)
    blocks = [help_pb2.Block(kind=help_pb2.BLOCK_KIND_SUMMARY)]
    keys = {bound_key(piece) for piece in [text, *bound_sentences(text)]}
    owners = {}
    requirement_units = set()
    subjects = set()
    for block in canonical:
        for item in block.items:
            statement = statements[item.statement_id]
            subject = statement.target_id or statement.id
            subjects.add(subject)
            for variant in statement.variants:
                for unit in composition_units(variant.text):
                    key = bound_key(unit)
                    owners.setdefault(key, set()).add(subject)
                    if statement.topic == help_pb2.STATEMENT_TOPIC_REQUIREMENT:
                        requirement_units.add(key)
    for sentence in bound_sentences(text):
        if len(subjects) == 1:
            for prefix in POLICY["sentence_prefixes"] + POLICY["requirement_prefixes"]:
                if sentence.lower().startswith(prefix.lower()):
                    key = bound_key(sentence[len(prefix):])
                    if prefix in POLICY["sentence_prefixes"] or key in requirement_units:
                        keys.add(key)
        for left, right in claim_pairs(sentence):
            left, right = bound_key(left), bound_key(right)
            if left in owners and owners[left] == owners.get(right) and len(owners[left]) == 1:
                keys.update((left, right))

    def covered(unit):
        key = bound_key(unit)
        return key in keys and len(owners[key]) == 1

    evidence = set()
    for block in canonical:
        kept = help_pb2.Block(kind=block.kind)
        for item in block.items:
            statement = statements[item.statement_id]
            if any(covered(unit) for variant in statement.variants for unit in composition_units(variant.text)):
                evidence.update(item.evidence_ids)
            if item.statement_id in protected:
                remaining = [unit for unit in composition_units(item.text) if not covered(unit)]
                if remaining:
                    kept.items.add(statement_id=item.statement_id, text=" ".join(remaining), evidence_ids=item.evidence_ids)
        if kept.items:
            blocks.append(kept)
    summary.evidence_ids.extend(sorted(evidence))
    blocks[0].items.append(summary)
    return blocks


def render_composition(plan, text, request, catalog, model, now):
    if not text:
        reason = "INVALID_MODEL_OUTPUT" if text is None else "NONE"
        return render_plan(plan, request, catalog, help_pb2.RESPONSE_SOURCE_TEMPLATE, "", reason, now)
    response = render_plan(plan, request, catalog, help_pb2.RESPONSE_SOURCE_MODEL, model, "NONE", now, enforce_length=False)
    if response.source != help_pb2.RESPONSE_SOURCE_MODEL:
        return response
    if isinstance(text, dict):
        for block in response.blocks:
            for item in block.items:
                item.text = text[item.statement_id]
        limit = 5000 if request.context.audience == help_pb2.AUDIENCE_ANALYST else 1800
        if sum(len(i.text) for b in response.blocks for i in b.items) > limit:
            raise PlanError("Composition too long")
        response.prompt_version = FACTS_VERSION
        return response
    if knowledge_facts(request):
        selection = plan["blocks"][0]["selections"][0]["statement_id"]
        article = next(s for s in request.context.statements if s.id == selection)
        del response.blocks[:]
        item = response.blocks.add(kind=help_pb2.BLOCK_KIND_SUMMARY).items.add(text=text)
        item.evidence_ids.extend(article.evidence_ids)
        response.prompt_version = POLICY["knowledge_version"]
        return response
    statements = {s.id: s for s in request.context.statements}
    blocks = composed_blocks(text, response.blocks, statements, protected_statement_ids(request))
    total_limit = 5000 if request.context.audience == help_pb2.AUDIENCE_ANALYST else 1800
    if sum(len(i.text) for b in blocks for i in b.items) > total_limit:
        raise PlanError("Composition too long")
    del response.blocks[:]
    response.blocks.extend(blocks)
    response.prompt_version = VERSION
    return response
