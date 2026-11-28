import json
import sys
import unittest
from pathlib import Path
from unittest.mock import Mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from help.guidance import guide
from help.prompts import COMMON_CORE, GUIDE_PURCHASE_ITEMS
from help.service import HelpService
from proto.assistant import help_pb2


PURCHASE_EXAMPLES = json.loads((Path(__file__).resolve().parents[3] / "pkg/assistanthelp/testdata/purchase-descriptions.json").read_text())


def purchase(description, provider):
    return guide(help_pb2.GuideRequest(purchase_description=description), provider, 2)


def amounts(response):
    fields = response.purchase
    return tuple(
        getattr(fields, name) if fields.HasField(name) else None
        for name in ("total_kopecks", "required_now_kopecks")
    )


class PurchaseGuidanceTest(unittest.TestCase):
    def test_explicit_cases_use_exact_arithmetic_without_the_model(self):
        provider = Mock(side_effect=AssertionError("Model must not run"))
        examples = [(row["description"], (row["total"], row["now"])) for row in PURCHASE_EXAMPLES if row["group"] == "explicit"]
        for description, expected in examples:
            with self.subTest(description=description):
                self.assertEqual(amounts(purchase(description, provider)), expected)
        provider.assert_not_called()

    def test_ambiguous_or_invalid_money_has_no_prefilled_amounts(self):
        provider = Mock(side_effect=AssertionError("Model must not run"))
        examples = [row["description"] for row in PURCHASE_EXAMPLES if row["group"] == "ambiguous"]
        for description in examples:
            with self.subTest(description=description):
                self.assertEqual(amounts(purchase(description, provider)), (None, None))
        provider.assert_not_called()

    def test_model_only_classifies_source_ids_and_cannot_supply_amounts(self):
        description = "Закупка по смете: станок 2 млн ₽; коробки 500 тыс. ₽."
        provider = Mock(return_value=({"roles": {"m2": "ITEM"}, "total_kopecks": 999}, "qwen"))
        response = purchase(description, provider)
        self.assertEqual(amounts(response), (None, None))
        self.assertNotIn("amount_kopecks", provider.call_args.args[1]["amount_refs"][0])

    def test_model_timeout_preserves_confirmed_total(self):
        description = "Закупка всего стоит 5 млн ₽. Перечисление при заказе 2 млн ₽."
        provider = Mock(side_effect=TimeoutError)
        response = purchase(description, provider)
        self.assertEqual(amounts(response), (500_000_000, None))
        self.assertEqual(response.model_version, "guidance-fallback:MODEL_TIMEOUT")

    def test_grounded_labels_can_complete_a_clear_additive_description(self):
        provider = Mock(return_value=({"m2": "ITEM"}, "qwen"))
        response = purchase("Купить станок за 2 млн ₽ и короба за 500 тыс. ₽.", provider)
        self.assertEqual(amounts(response), (250_000_000, None))
        self.assertEqual(response.model_version, "qwen")
        args = provider.call_args.args
        self.assertLessEqual(args[3], 6)
        self.assertNotIn("2 млн", str(args[1]))
        self.assertNotIn("500 тыс", str(args[1]))

    def test_confirmed_total_survives_inconsistent_model_classification(self):
        provider = Mock(return_value=({"m2": "ITEM"}, "qwen"))
        response = purchase("Закупка всего 5 млн ₽. Перечисление при заказе 6 млн ₽.", provider)
        self.assertEqual(amounts(response), (500_000_000, None))
        self.assertEqual(response.model_version, "rules")


class ProjectedPurchaseLabelsTest(unittest.TestCase):
    def test_projected_names_have_a_separate_two_role_contract(self):
        request = help_pb2.GuideRequest(purchase_fragments=help_pb2.PurchaseFragments(items=["короба", "монтаж"]))
        provider = Mock(return_value=({"m2": "UNKNOWN", "m1": "ITEM"}, "qwen2.5:7b"))
        response = guide(request, provider, 2)
        self.assertEqual(list(response.purchase_labels.roles), [
            help_pb2.PURCHASE_ITEM_ROLE_ITEM, help_pb2.PURCHASE_ITEM_ROLE_UNKNOWN])
        self.assertFalse(response.HasField("purchase"))
        prompt, payload, schema, budget = provider.call_args.args
        self.assertEqual(prompt, GUIDE_PURCHASE_ITEMS)
        self.assertTrue(prompt.startswith(COMMON_CORE))
        self.assertNotIn("OTHER", prompt)
        self.assertEqual(payload, {"items": [{"id": "m1", "name": "короба"}, {"id": "m2", "name": "монтаж"}]})
        role = {"type": "string", "enum": ["ITEM", "UNKNOWN"]}
        self.assertEqual(schema, {"type": "object", "properties": {"m1": role, "m2": role},
                                  "required": ["m1", "m2"], "additionalProperties": False})
        self.assertEqual(budget, 2)

    def test_unknown_fragment_never_dispatches(self):
        request = help_pb2.GuideRequest(purchase_fragments=help_pb2.PurchaseFragments(items=["перечисление при заказе"]))
        provider = Mock()
        self.assertFalse(guide(request, provider, 2).HasField("purchase_labels"))
        provider.assert_not_called()

    def test_roles_must_match_all_and_only_the_projected_items(self):
        request = help_pb2.GuideRequest(purchase_fragments=help_pb2.PurchaseFragments(items=["короба"]))
        for labels in ({"m1":"NOW"}, {"m2":"ITEM"}, {"m1":"ITEM", "extra":"ITEM"}):
            provider = Mock(return_value=(labels, "qwen2.5:7b"))
            self.assertFalse(guide(request, provider, 2).HasField("purchase_labels"))


class GuideServiceTest(unittest.TestCase):
    class Context:
        def time_remaining(self):
            return 5

        def is_active(self):
            return True

    def request(self, description):
        return help_pb2.GuideRequest(purchase_description=description)

    def test_rules_run_while_model_is_busy_and_model_branch_marks_the_fallback(self):
        provider = Mock(side_effect=AssertionError("No model slot is available"))
        service = HelpService(provider, None, max_inflight=1)
        service.slots.acquire()
        try:
            rules = service.Guide(self.request("Цена закупки 5 млн ₽."), self.Context())
            fallback = service.Guide(
                self.request("Закупка всего 5 млн ₽. Короба 500 тыс. ₽."),
                self.Context(),
            )
        finally:
            service.slots.release()
        self.assertEqual(rules.model_version, "rules")
        self.assertEqual(fallback.model_version, "guidance-fallback:QUEUE_FULL")
        self.assertEqual(amounts(fallback), (500_000_000, None))
        provider.assert_not_called()

    def test_provider_unavailable_preserves_rules_and_releases_the_slot(self):
        provider = Mock(side_effect=OSError("offline"))
        service = HelpService(provider, None, max_inflight=1)
        request = self.request("Закупка всего 5 млн ₽. Короба 500 тыс. ₽.")
        for _ in range(2):
            response = service.Guide(request, self.Context())
            self.assertEqual(response.model_version, "guidance-fallback:MODEL_UNAVAILABLE")
            self.assertEqual(amounts(response), (500_000_000, None))
        self.assertEqual(provider.call_count, 2)


class AnalystGuidanceTest(unittest.TestCase):
    def candidate(self, identity, amount, payment, cost, uncovered):
        return help_pb2.GuideOption(
            id=identity,
            amount_kopecks=amount,
            term_months=12,
            payment_kopecks=payment,
            total_payment_kopecks=cost,
            uncovered_kopecks=uncovered,
        )

    def test_priority_and_tiebreaks_are_deterministic(self):
        a = self.candidate("a", 300, 20, 350, 200)
        b = self.candidate("b", 325, 20, 380, 175)
        c = self.candidate("c", 330, 30, 370, 170)
        provider = Mock(side_effect=AssertionError("Model must not rank offers"))
        for priority, expected in [("LOW_PAYMENT", "b"), ("LOW_TOTAL_COST", "a"), ("KEEP_AMOUNT", "c"), ("", "c")]:
            with self.subTest(priority=priority):
                request = help_pb2.GuideRequest(options=help_pb2.GuideOptions(priority=priority, candidates=[a, b, c]))
                self.assertEqual(guide(request, provider, 2).candidate_id, expected)
        provider.assert_not_called()

    def test_rejects_malformed_and_duplicate_options(self):
        a = self.candidate("a", 300, 20, 350, 200)
        invalid = self.candidate("b", 325, 400, 380, 175)
        for options in ([a, a], [a, invalid], []):
            request = help_pb2.GuideRequest(options=help_pb2.GuideOptions(candidates=options))
            self.assertFalse(guide(request, Mock(), 2).HasField("candidate_id"))
