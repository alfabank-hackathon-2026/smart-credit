import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from help.purchase import parse_purchase


class PurchaseStageConfirmationTest(unittest.TestCase):
    def test_question_about_all_at_once_is_not_a_confirmed_stage(self):
        for question in (
            "Можно ли купить всё сразу?",
            "Нужно ли всё сразу?",
            "Всё сразу?",
        ):
            with self.subTest(question=question):
                facts = parse_purchase("Вся закупка 5 млн ₽. " + question)
                self.assertEqual(facts.budget(), (500_000_000, None))

    def test_confirmed_all_at_once_and_installments_keep_their_scope(self):
        for description, expected in (
            ("Вся закупка 5 млн ₽. Всё сразу.", (500_000_000, 500_000_000)),
            ("Станок стоит 5 млн ₽ и аванс 2 млн ₽. Всё сразу.", (500_000_000, None)),
            ("Станок за 2,8 млн ₽ нужен сейчас. Линию за 2,2 млн ₽ можно купить позже.", (500_000_000, 280_000_000)),
        ):
            with self.subTest(description=description):
                self.assertEqual(parse_purchase(description).budget(), expected)
