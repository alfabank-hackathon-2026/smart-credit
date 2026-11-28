from dataclasses import replace
import re

from proto.assistant import help_pb2

from .prompts import GUIDE_PURCHASE, GUIDE_PURCHASE_ITEMS
from .purchase import MAX_MONEY, parse_purchase

RULES_VERSION = "rules"
MODEL_BUDGET_SECONDS = 60.0
class GuidanceProviderError(Exception):
    def __init__(self, reason):
        self.reason = reason
        super().__init__(reason)


def _purchase_reply(facts, version=RULES_VERSION):
    total, required = facts.budget()
    purchase = help_pb2.PurchaseDraft()
    if total is not None:
        purchase.total_kopecks = total
    if required is not None:
        purchase.required_now_kopecks = required
    return help_pb2.GuideResponse(model_version=version, purchase=purchase)


# Project ambiguous item fragments to purchase vocabulary. Unrecognized free
# text cannot supply a product label and stays with the manual budget fields.
_PURCHASE_WORDS = frozenset(
    "короб короба коробы коробки ящики тара упаковка упаковку детали комплектующие "
    "сырье сырьё материал материалы доставка доставку монтаж монтажные работы "
    "перечисление при заказе за на по счету счёту оплата к оплате".split()
)


def _label_fragment(ref):
    words = re.findall(r"[а-яё]+", ref.text.lower().replace("[" + ref.id + "]", ""))
    if not words or len(words) > 8 or any(word not in _PURCHASE_WORDS for word in words):
        return None
    return {"id": ref.id, "text": " ".join(words) + " [" + ref.id + "]", "role": ref.role}


def _classify(facts, provider, timeout):
    unknown = [ref for ref in facts.refs if ref.choices]
    if not unknown or len(unknown) > 6:
        return _purchase_reply(facts)
    fragments = [_label_fragment(ref) for ref in unknown]
    if any(fragment is None for fragment in fragments):
        return _purchase_reply(facts)
    schema = {
        "type": "object",
        "properties": {ref.id: {"type": "string", "enum": list(ref.choices)} for ref in unknown},
        "required": [ref.id for ref in unknown],
        "additionalProperties": False,
    }
    try:
        labels, version = provider(
            GUIDE_PURCHASE,
            {"amount_refs": fragments},
            schema,
            min(timeout, MODEL_BUDGET_SECONDS),
        )
    except (TimeoutError, GuidanceProviderError) as exc:
        reason = exc.reason if isinstance(exc, GuidanceProviderError) else "MODEL_TIMEOUT"
        return _purchase_reply(facts, "guidance-fallback:" + reason)
    if (
        not isinstance(labels, dict)
        or set(labels) != {ref.id for ref in unknown}
        or any(labels[ref.id] not in ref.choices for ref in unknown)
    ):
        return _purchase_reply(facts, "guidance-fallback:INVALID_MODEL_OUTPUT")
    classified = replace(
        facts, refs=tuple(replace(ref, role=labels[ref.id]) if ref.choices else ref for ref in facts.refs)
    )
    confirmed = facts.budget()
    inferred = classified.budget()
    if inferred == confirmed or any(
        known is not None and proposed != known for known, proposed in zip(confirmed, inferred)
    ):
        return _purchase_reply(facts)
    return _purchase_reply(classified, version)


# These canonical nouns are matched against the original purchase clause by the
# client service. The provider receives only an item noun and a local reference.
_ITEM_NAMES = frozenset(
    "короб короба коробы коробки ящики тара упаковка упаковку детали комплектующие "
    "сырье сырьё материал материалы доставка доставку монтаж".split()
) | {"монтажные работы"}


def _label_items(items, provider, timeout):
    if not 1 <= len(items) <= 6 or any(item not in _ITEM_NAMES for item in items):
        return help_pb2.GuideResponse(model_version=RULES_VERSION)
    fragments = {f"m{i}": item for i, item in enumerate(items, 1)}
    choices = {"type": "string", "enum": ["ITEM", "UNKNOWN"]}
    schema = {"type": "object", "properties": dict.fromkeys(fragments, choices),
              "required": list(fragments), "additionalProperties": False}
    try:
        labels, version = provider(
            GUIDE_PURCHASE_ITEMS, {"items": [{"id": key, "name": noun} for key, noun in fragments.items()]},
            schema, min(timeout, MODEL_BUDGET_SECONDS))
    except (TimeoutError, GuidanceProviderError) as exc:
        reason = exc.reason if isinstance(exc, GuidanceProviderError) else "MODEL_TIMEOUT"
        return help_pb2.GuideResponse(model_version="guidance-fallback:" + reason)
    if (not isinstance(labels, dict) or labels.keys() != fragments.keys()
            or any(value not in ("ITEM", "UNKNOWN") for value in labels.values())):
        return help_pb2.GuideResponse(model_version="guidance-fallback:INVALID_MODEL_OUTPUT")
    roles = [help_pb2.PURCHASE_ITEM_ROLE_ITEM if labels[key] == "ITEM" else help_pb2.PURCHASE_ITEM_ROLE_UNKNOWN
             for key in fragments]
    return help_pb2.GuideResponse(model_version=version, purchase_labels=help_pb2.PurchaseLabels(roles=roles))


def _rank(options):
    candidates = list(options.candidates)
    if not 1 <= len(candidates) <= 3 or len({c.id for c in candidates}) != len(candidates):
        return help_pb2.GuideResponse(model_version=RULES_VERSION)
    for c in candidates:
        if not (
            0 < len(c.id) <= 128
            and 0 < c.amount_kopecks <= MAX_MONEY
            and 1 <= c.term_months <= 120
            and 0 < c.payment_kopecks <= c.total_payment_kopecks <= MAX_MONEY
            and 0 <= c.uncovered_kopecks <= MAX_MONEY
        ):
            return help_pb2.GuideResponse(model_version=RULES_VERSION)
    def rank(c):
        primary = {
            "LOW_PAYMENT": c.payment_kopecks,
            "LOW_TOTAL_COST": c.total_payment_kopecks,
        }.get(options.priority, c.uncovered_kopecks)
        return primary, c.uncovered_kopecks, c.total_payment_kopecks, c.id

    return help_pb2.GuideResponse(model_version=RULES_VERSION, candidate_id=min(candidates, key=rank).id)


def guide(request, provider, timeout):
    task = request.WhichOneof("task")
    if task == "purchase_description":
        return _classify(parse_purchase(request.purchase_description), provider, timeout)
    if task == "purchase_fragments":
        return _label_items(request.purchase_fragments.items, provider, timeout)
    if task == "options":
        return _rank(request.options)
    return help_pb2.GuideResponse(model_version=RULES_VERSION)
