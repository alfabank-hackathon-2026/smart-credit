import sys
import unittest
from pathlib import Path
from unittest.mock import Mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from help.guidance import guide
from help.service import HelpService
from proto.assistant import help_pb2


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
        examples = [
            ("Станок за 2,8 млн рублей нужен сейчас. Упаковочную линию за 2,2 млн рублей можно купить позже.", (500_000_000, 280_000_000)),
            ("Оборудование стоит 5 млн рублей. Пока не решил, какую часть нужно купить сразу.", (500_000_000, None)),
            ("Вся закупка сразу: 2\u202f800\u202f000 ₽.", (280_000_000, 280_000_000)),
            ("Закупка всего 5 млн рублей, из них сейчас 2,8 млн рублей.", (500_000_000, 280_000_000)),
            ("Банк предложил 3 млн ₽. Всего закупка 5 млн ₽. Сейчас нужно 2,8 млн ₽.", (500_000_000, 280_000_000)),
            ("Закупка стоит 12 345,67 руб.", (1_234_567, None)),
            ("Товары стоят 1,25 миллиона рублей.", (125_000_000, None)),
            ("Купить сейчас станок за 250 тыс. руб., позже — упаковку за 50 тыс. руб.", (30_000_000, 25_000_000)),
            ("Цена закупки 2 млн ₽. Свои средства 500 тыс. ₽.", (200_000_000, None)),
            ("Станок за 5 млн ₽ нужен сейчас. Монтаж 700 тыс. ₽ не сейчас, а после запуска.", (570_000_000, 500_000_000)),
            ("Бюджет закупки 5 млн ₽. Сейчас нужно 2,8 млн ₽.", (500_000_000, 280_000_000)),
            ("Купить оборудование за 100 000 RUB.", (10_000_000, None)),
            ("Станок стоит 2 млн ₽ и оборудование стоит 500 тыс. ₽.", (250_000_000, None)),
            ("Станок стоит 5 млн ₽ и аванс 2 млн ₽.", (500_000_000, None)),
            ("Цена закупки 5 млн ₽ и аванс 2 млн ₽.", (500_000_000, None)),
            ("Купить станок 2 млн ₽. Станок стоит 2 млн ₽.", (None, None)),
            ("Станок 2 млн ₽, второй этап 3 млн ₽. Всего 4 млн ₽.", (None, None)),
            ("1-й этап 1 200 000 ₽. Вся закупка 1 200 000 ₽.", (120_000_000, 120_000_000)),
            ("Вся закупка 5 млн ₽. Не всё сразу.", (500_000_000, None)),
            ("Вся закупка 5 млн ₽. Пока не решили, нужно ли всё сразу.", (500_000_000, None)),
            ("Станок за 2 млн ₽ нужен сейчас. Монтаж за 500 тыс. ₽ не нужен сейчас.", (250_000_000, 200_000_000)),
        ]
        for description, expected in examples:
            with self.subTest(description=description):
                self.assertEqual(amounts(purchase(description, provider)), expected)
        provider.assert_not_called()

    def test_ambiguous_or_invalid_money_has_no_prefilled_amounts(self):
        provider = Mock(side_effect=AssertionError("Model must not run"))
        examples = [
            "",
            "Станок стоит 2–3 млн ₽",
            "Оборудование стоит примерно 5 млн ₽",
            "Станок обойдётся в 2000 долларов.",
            "Станок стоит 2000 $, монтаж стоит 500 тыс. руб.",
            "Оборудование стоит -5 млн ₽",
            "Оборудование стоит 0 ₽",
            "Оборудование стоит 1,234 руб.",
            "Цена закупки 90071992547410 рублей",
            "На заявку банк одобрил кредит 5 млн ₽, своих средств 500 тыс. ₽.",
            "Кредит на закупку 5 млн ₽.",
            "Купить 5 рубашек.",
            "Всего кредит 5 млн ₽; закупка ещё обсуждается.",
            "Стоимость закупки 5 млн ₽ или 6 млн ₽ с доставкой",
            "Закупка стоит 1 20 тыс. ₽",
            "Закупка стоит 1.200.000 ₽",
            "Станок стоит 2 млн ₽, упаковка — 400 000.",
            "Станок стоит 2 млн ₽, монтаж отдельно.",
            "Купить станок за 2 млн ₽. Потом потребуется упаковочная линия, цену ещё уточняем.",
            "Купить сейчас 2 млн ₽. Позже сделаем ещё одну покупку 3 млн ₽. И доставка нужна.",
            "Цена станка 2 млн тенге.",
            "Цена станка 2 млн KZT.",
            "Станок стоит не 2 млн ₽.",
            "Здравствуйте! " * 50 + "Станок стоит 500 тыс. ₽",
        ]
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
