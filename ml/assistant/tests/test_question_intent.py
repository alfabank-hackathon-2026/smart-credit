import unittest
from unittest.mock import Mock

import grpc
from proto.assistant import help_pb2

from help.question_intent import parse_question
from help.service import HelpService
from help.validation import PlanError
from test_help import Context


def model(parts):
    return Mock(return_value=({"parts": parts}, "qwen2.5:7b"))


class QuestionIntentTests(unittest.TestCase):
    def test_reconstructs_full_message_without_receiving_case_values(self):
        question = "Сколько я получу?  А дождь будет?"
        provider = model({"1": ["сумма"], "2": ["другое"]})
        reply = parse_question(question, provider, 3.0)
        self.assertEqual(provider.call_args.args[1], {"question": question,
                         "segments": {"1": "Сколько я получу?  ", "2": "А дождь будет?"}})
        self.assertEqual(reply.model_version, "qwen2.5:7b")
        self.assertEqual("".join(p.span for p in reply.parts), question)
        self.assertEqual([list(p.intents) for p in reply.parts],
                         [[help_pb2.QUESTION_INTENT_AMOUNT], [help_pb2.QUESTION_INTENT_OTHER]])

    def test_rejects_incomplete_plans_unknown_labels_or_mixed_other(self):
        question = "Сколько денег? Когда истекает предложение?"
        for fields in ([], ["APPROVED"], ["ставка", "ставка"], ["ставка", "другое"], ["ставка", "пояснение"]):
            with self.subTest(fields=fields), self.assertRaises(PlanError):
                parse_question(question, model({"1": fields, "2": ["срок_действия_предложения"]}), 3.0)
        for invalid in ([], {"1": ["ставка"]}, {"1": ["ставка"], "2": ["сумма"], "3": ["другое"]}):
            with self.subTest(fields=invalid), self.assertRaises(PlanError):
                parse_question(question, model(invalid), 3.0)

    def test_distinguishes_background_from_requests_that_need_an_answer(self):
        question = "Я уже открыла приложение. Сколько мне одобрено? Что значит статус?"
        result = parse_question(question, model({"1": ["пояснение"], "2": ["сумма"], "3": ["другое"]}), 3)
        self.assertEqual([p.intents[0] for p in result.parts],
                         [help_pb2.QUESTION_INTENT_CONTEXT, help_pb2.QUESTION_INTENT_AMOUNT,
                          help_pb2.QUESTION_INTENT_OTHER])
        self.assertEqual("".join(p.span for p in result.parts), question)

    def test_an_explicit_question_cannot_be_discarded_as_background(self):
        result = parse_question("Договор уже готов?", model({"1": ["пояснение"]}), 3)
        self.assertEqual(result.parts[0].intents[0], help_pb2.QUESTION_INTENT_OTHER)

    def test_conditions_and_prefixes_remain_attached_to_their_source_fragments(self):
        question = "Где вознаграждение агента и возьмут ли сбор, если я верну долг раньше?"
        provider = model({"1": ["другое"], "2": ["комиссия_за_досрочное_погашение"]})
        result = parse_question(question, provider, 3.0)
        self.assertEqual([p.span for p in result.parts],
                         ["Где вознаграждение агента ", "и возьмут ли сбор, если я верну долг раньше?"])
        # The model receives necessary context but has no output field to omit a negation.
        negated = "Не показывай сумму и ставку"
        result = parse_question(negated, model({"1": ["другое"], "2": ["другое"]}), 3.0)
        self.assertEqual("".join(p.span for p in result.parts), negated)

    def test_disabled_model_does_not_attempt_parsing(self):
        provider = model([])
        item = help_pb2.ParseQuestionRequest(audience=help_pb2.AUDIENCE_CLIENT, question="На какой срок?")
        for settings in ({"inference_enabled": False}, {"routes": {"guide"}}, {"ready": lambda: False}):
            with self.subTest(settings=settings), self.assertRaises(RuntimeError) as error:
                HelpService(provider, None, **settings).ParseQuestion(item, Context())
            self.assertEqual(error.exception.args[0], grpc.StatusCode.UNAVAILABLE)
        provider.assert_not_called()

    def test_coordinated_question_retains_its_shared_subject(self):
        question = "Сколько и на какой срок предлагают?"
        provider = model({"1": ["сумма", "длительность_кредита"]})
        result = parse_question(question, provider, 3)
        self.assertEqual(result.parts[0].span, question)
        self.assertEqual(list(result.parts[0].intents),
                         [help_pb2.QUESTION_INTENT_AMOUNT, help_pb2.QUESTION_INTENT_TERM])

    def test_rejects_overlong_input_before_dispatch(self):
        provider = model([])
        item = help_pb2.ParseQuestionRequest(audience=help_pb2.AUDIENCE_CLIENT, question="я" * 1001)
        with self.assertRaises(RuntimeError) as error:
            HelpService(provider, None).ParseQuestion(item, Context())
        self.assertEqual(error.exception.args[0], grpc.StatusCode.INVALID_ARGUMENT)
        provider.assert_not_called()
