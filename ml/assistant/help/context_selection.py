"""Task projection used before either Help provider sees a request."""
import json
import re
from pathlib import Path

from proto.assistant import help_pb2
from .prompts import POLICY
from .validation import PlanError, relevant_statement

QUESTION_POLICY = json.loads((Path(__file__).resolve().parents[3] / "pkg/assistanthelp/question-policy.json").read_text())


def question_key(question):
    return " ".join(question.lower().split())


def question_control(question):
    key = question_key(question)
    if any(re.search(pattern, key) for pattern in QUESTION_POLICY["deny"]):
        return "OUT_OF_SCOPE"
    if key in QUESTION_POLICY["definitions"] or any(re.search(pattern, key) for pattern in QUESTION_POLICY["clarify"]):
        return "CLARIFY"
    return None


def assessment_factor_question(question):
    key = question_key(question)
    return ("оценк" in key or "риск" in key) and any(term in key for term in POLICY["factor_terms"])


def _source_mentions(text):
    return sum(any(term in text for term in group) for group in POLICY["source_review"]["sources"])


def _source_review_sentence(key):
    policy = POLICY["source_review"]
    return (any(term in key for term in policy["disagreement"]) or
            _source_mentions(key) >= 2 and any(term in key for term in policy["compare"]))


def source_review_question(question):
    return any(_source_review_sentence(sentence) for sentence in
               re.split(POLICY["source_review"]["sentence_pattern"], question_key(question)))


def topic_names(question):
    topics = []
    reviewing = source_review_question(question)
    for sentence in re.split(POLICY["source_review"]["sentence_pattern"], question_key(question)):
        review = _source_review_sentence(sentence)
        if review:
            topics.append("DATA_QUALITY")
        for clause in re.split(POLICY["question_clause_pattern"], sentence):
            if review and (_source_mentions(clause) or _source_review_sentence(clause)):
                continue
            if assessment_factor_question(clause):
                topics.extend(["SCORE", "AFFORDABILITY", "POLICY"])
                continue
            if any(term in clause for term in POLICY["quality_questions"]):
                topics.append("DATA_QUALITY")
                continue
            for category in POLICY["topic_order"]:
                if any(word in clause for word in QUESTION_POLICY["topics"][category]):
                    # On a discrepancy the related step is derived from the same object.
                    follow_up = review or reviewing and any(t in clause for t in POLICY["source_review"]["continuation"])
                    if not follow_up or category not in ("workflow", "decision"):
                        topics.extend(POLICY["question_topics"][category])
                    break
    return list(dict.fromkeys(topics))


def advisor_composition(request):
    statements = request.context.statements
    return (request.mode == help_pb2.HELP_MODE_QUESTION and bool(statements)
            and not request.context.HasField("interface_context")
            and all((s.required or s.id.startswith("s:advice:knowledge-")) and s.target_id and s.evidence_ids and s.id in QUESTION_POLICY["advisor_statements"]
                    for s in statements))


def project_request(original):
    request = help_pb2.HelpRequest()
    request.CopyFrom(original)
    request.ClearField("untrusted_screen")
    request.ClearField("untrusted_history")
    context = request.context
    for field in ("documents", "active_request_ids", "current_offer", "assessment_id", "input_revision"):
        context.ClearField(field)
    if request.mode != help_pb2.HELP_MODE_COMPARE_OPTIONS:
        context.ClearField("calculation_id")
    if context.HasField("interface_context"):
        context.interface_context.ClearField("fields")
        # No UI command constitutes an action offered to the model. Keep only
        # unavailable command IDs for the independent output veto.
        for idx in reversed(range(len(context.interface_context.commands))):
            command = context.interface_context.commands[idx]
            if command.enabled:
                del context.interface_context.commands[idx]
            else:
                command.ClearField("disabled_reason")
                if command.label.lower() not in request.question.lower():
                    command.ClearField("label")
    original_targets = set(request.target_ids)
    topics = []
    question = request.mode == help_pb2.HELP_MODE_QUESTION
    if question:
        key = question_key(request.question)
        request.question = QUESTION_POLICY["normalize"].get(key, request.question.strip())
        topics = topic_names(request.question)
    advisor = advisor_composition(request)
    control = question and question_control(request.question)
    factors_only = question and not original_targets and assessment_factor_question(request.question)
    factors = {t.id for t in context.targets if t.kind == help_pb2.TARGET_KIND_FACTOR}
    evidence_kinds = {help_pb2.EVIDENCE_KIND_FINANCIAL, help_pb2.EVIDENCE_KIND_SCORE, help_pb2.EVIDENCE_KIND_CHECK, help_pb2.EVIDENCE_KIND_CALCULATION}
    factor_sources = {e.id for e in context.evidence if e.kind in evidence_kinds}
    def factor_eligible(item):
        return (not factors_only or item.topic not in (help_pb2.STATEMENT_TOPIC_SCORE, help_pb2.STATEMENT_TOPIC_AFFORDABILITY,
                help_pb2.STATEMENT_TOPIC_POLICY, help_pb2.STATEMENT_TOPIC_OPTION) or
                item.target_id in factors and bool(factor_sources.intersection(item.evidence_ids)))

    by_id = {s.id: s for s in context.statements}
    chosen = set()
    for item in context.statements:
        if control or not factor_eligible(item) or not relevant_statement(item, request):
            continue
        topic = help_pb2.StatementTopic.Name(item.topic).removeprefix("STATEMENT_TOPIC_")
        if not advisor and original_targets and item.target_id and item.target_id not in original_targets:
            continue
        if question and not advisor:
            if not topics and not original_targets:
                continue
            if topics and topic not in topics and not (item.required and topic == "DATA_QUALITY"):
                continue
        chosen.add(item.id)
    if question and not control and not advisor:
        selected_targets = {by_id[key].target_id for key in chosen if by_id[key].topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY}
        quality_only = bool(topics) and all(s.topic == help_pb2.STATEMENT_TOPIC_DATA_QUALITY for s in by_id.values())
        chosen = {key for key in chosen if by_id[key].topic != help_pb2.STATEMENT_TOPIC_DATA_QUALITY or not by_id[key].target_id
                  or by_id[key].target_id in selected_targets or "DATA_QUALITY" in topics or quality_only or by_id[key].target_id in original_targets}
        sources = {(by_id[key].target_id, help_pb2.StatementTopic.Name(by_id[key].topic).removeprefix("STATEMENT_TOPIC_")) for key in chosen}
        for rule in POLICY["related_topics"]:
            if rule.get("analyst") and context.audience != help_pb2.AUDIENCE_ANALYST:
                continue
            if rule["terms"] and not any(term in question_key(request.question) for term in rule["terms"]):
                continue
            for s in context.statements:
                if factor_eligible(s) and s.required and s.target_id and (s.target_id, rule["source"]) in sources and help_pb2.StatementTopic.Name(s.topic) == "STATEMENT_TOPIC_" + rule["topic"]:
                    chosen.add(s.id)
    pending = list(chosen)
    while pending:
        statement = by_id[pending.pop()]
        for key in statement.companion_ids:
            if key not in chosen:
                chosen.add(key)
                pending.append(key)
    targets = original_targets.copy()
    evidence = set()
    for s in context.statements:
        if s.id in chosen:
            targets.add(s.target_id)
            evidence.update(s.evidence_ids)
    if request.mode == help_pb2.HELP_MODE_NEXT_STEP and context.HasField("interface_context") and "s:application" in chosen:
        targets.update(a.target_id for a in context.actions if a.id == "open:application")
    for field, keep in (("statements", chosen), ("evidence", evidence), ("targets", targets)):
        seq = getattr(context, field)
        for idx in reversed(range(len(seq))):
            if seq[idx].id not in keep:
                del seq[idx]
    for idx in reversed(range(len(context.actions))):
        if context.actions[idx].target_id not in targets or control:
            del context.actions[idx]
    return request


def question_candidates(request, candidates):
    if len(candidates) <= 18:
        return candidates
    statements = {s.id: s for s in request.context.statements}

    def group(root):
        pending = [root]
        seen = set()
        while pending:
            key = pending.pop()
            if key not in seen:
                seen.add(key)
                pending.extend(statements[key].companion_ids)
        return seen

    selected = set()
    for item in candidates:
        if item.required:
            selected.update(group(item.id))
    if len(selected) > 18:
        raise PlanError("Too many composition facts")
    for item in sorted(candidates, key=lambda s: (-s.priority, s.id)):
        linked = group(item.id)
        if len(selected | linked) <= 18:
            selected.update(linked)
        if len(selected) >= 8:
            break
    return [s for s in candidates if s.id in selected]
