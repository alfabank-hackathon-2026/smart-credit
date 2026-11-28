"""Classify visible Help text independently from the RPC's model dispatch."""
import re

from proto.assistant import help_pb2
from .advisor_prose import FACTS_VERSION
from .prompts import POLICY
from .prose_validation import bound_sentences, claim_pairs, navigation_phrases


def source_category(response, request):
    if response.source == help_pb2.RESPONSE_SOURCE_TEMPLATE:
        return "template"
    if response.source != help_pb2.RESPONSE_SOURCE_MODEL:
        return "unknown"
    if response.model_version != POLICY["model_version"]:
        return "unverified_model"
    if response.prompt_version == POLICY["plan_version"]:
        return "model_fact_selection"
    if response.prompt_version not in (POLICY["version"], POLICY["knowledge_version"], FACTS_VERSION):
        return "unverified_model"
    prose = [item.text for block in response.blocks for item in block.items
             if (response.prompt_version == FACTS_VERSION or not item.statement_id) and item.text.strip()]
    if not prose:
        return "model_composition_without_prose"
    supplied = {v.text for s in request.context.statements for v in s.variants}
    supplied.update(phrase for action in response.actions for phrase in navigation_phrases(action))
    supplied.update(POLICY["neutral_sentences"])
    supplied.add("Условия приведены ниже.")

    def literal(value):
        return " ".join(re.findall(r"\w+|[%₽]", value.casefold().replace("ё", "е")))

    known = {" " + literal(value) + " " for value in supplied}

    def copied(value):
        words = literal(value)
        return not words or any(" " + words + " " in source for source in known)

    def reused(sentence):
        return copied(sentence) or any(copied(left) and copied(right) for left, right in claim_pairs(sentence))

    if all(reused(sentence) for value in prose for sentence in bound_sentences(value)):
        return "model_composition_reused_text"
    return "model_prose"
