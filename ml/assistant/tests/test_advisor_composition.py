import unittest
import json
from pathlib import Path
from unittest.mock import Mock

from proto.assistant import help_pb2
from test_help import CATALOG, NOW, Context, request
from help.service import HelpService
from help.advisor_prose import adds_verification_claim, changes_reference_date, loses_article_condition, article_passage, article_outline, describes_statement_gap

MODEL = "qwen2.5:7b"
REF = "rule:REQ.CASH_FLOW.COVERAGE@1"
ARTICLE = "Выписка нужна, чтобы проверить движение денег по счёту за расчётный период."
DRAFT = "По выписке банк смотрит, как двигались деньги на счёте за расчётный период."


def model_reply(*results):
    return Mock(side_effect=[(value, MODEL) for value in results])


def answer(item, provider):
    return HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())


def knowledge_request():
    item = request(help_pb2.HELP_MODE_QUESTION)
    item.question = "Для чего банк запрашивает историю операций по счёту?"
    del item.target_ids[:]
    for name in ("actions", "statements", "evidence"):
        item.context.ClearField(name)
    for key, ref, body in (("cash_flow", REF, ARTICLE),
                           ("patent_right", "rule:REQ.PATENT_RIGHT.DOCUMENT@1", "Банк проверяет срок действия патента.")):
        item.context.evidence.add(id=ref, source_ref=ref, label="Документы", kind=help_pb2.EVIDENCE_KIND_POLICY,
                                  state=help_pb2.EVIDENCE_STATE_VERIFIED).observed_at.FromDatetime(NOW)
        item.context.statements.add(id="s:advice:knowledge-" + key, target_id="req-1", evidence_ids=[ref],
                                    topic=help_pb2.STATEMENT_TOPIC_REQUIREMENT, variants=[
                                        help_pb2.StatementVariant(id=v, text=body) for v in ("concise", "detailed")])
    return item


class AdvisorCompositionTests(unittest.TestCase):
    def test_mixed_case_rewrites_each_fact_and_keeps_its_own_provenance(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Какую сумму предлагает банк и что ещё нужно приложить?"
        del item.target_ids[:]
        del item.context.statements[:]
        amount = "Сумма действующего предложения банка — 3 000 000,00 руб."
        documents = "Нужна банковская выписка."
        for key, topic, source, target in (
                ("offer-amount", help_pb2.STATEMENT_TOPIC_DECISION, amount, "next-1"),
                ("missing-documents", help_pb2.STATEMENT_TOPIC_REQUIREMENT, documents, "req-1")):
            item.context.statements.add(id="s:advice:" + key, topic=topic, target_id=target,
                                        required=True, evidence_ids=["ev-1"], variants=[
                                            help_pb2.StatementVariant(id=v, text=source) for v in ("concise", "detailed")])
        draft = "Для заявки нужна выписка из банка."
        provider = model_reply({"answers": {"2": draft}}, {"verified": {"2": True}})
        reply = answer(item, provider)
        self.assertEqual(provider.call_args_list[0].args[1]["facts"], {"2": documents})
        self.assertEqual(reply.prompt_version, "help-advisor-facts-v1")
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        items = [i for b in reply.blocks for i in b.items]
        self.assertEqual([i.text for i in items], [amount, draft])
        self.assertEqual([i.statement_id for i in items], [s.id for s in item.context.statements])
        self.assertEqual([list(i.evidence_ids) for i in items], [["ev-1"], ["ev-1"]])
        self.assertEqual([a.id for a in reply.actions], ["open-req"])

    def test_rewrites_article_and_checks_the_actual_reply(self):
        for raw in (DRAFT, DRAFT + " Эта фраза оборвана на полусло", "Нет, " + DRAFT[0].lower() + DRAFT[1:]):
            with self.subTest(raw=raw):
                provider = model_reply({"article_id": REF, "answer": raw}, {"supported": True, "relevant": True})
                reply = answer(knowledge_request(), provider)
                self.assertEqual(provider.call_args_list[1].args[1]["proposed_answer"], DRAFT)
                self.assertEqual(reply.prompt_version, "help-knowledge-v1")
                self.assertEqual(reply.blocks[0].items[0].text, DRAFT)
                self.assertEqual([e.id for e in reply.evidence], [REF])

    def test_retries_rejected_article_on_pinned_source(self):
        for raw in (ARTICLE.replace("ё", "е"), "В нашей базе знаний указано, что " + DRAFT.lower(),
                    "Согласно статье, " + DRAFT.lower(), "Да, но только при соблюдении условий.", "Комиссия — 500 рублей."):
            with self.subTest(raw=raw):
                provider = model_reply({"article_id": REF, "answer": raw}, {"article_id": REF, "answer": DRAFT},
                                       {"supported": True, "relevant": True})
                reply = answer(knowledge_request(), provider)
                self.assertEqual(provider.call_args_list[1].args[1]["articles"], {REF: ARTICLE})
                self.assertEqual(reply.blocks[0].items[0].text, DRAFT)
        provider = model_reply({"article_id": REF, "answer": DRAFT}, {"supported": False, "relevant": True},
                               {"article_id": REF, "answer": ARTICLE})
        with self.assertRaisesRegex(RuntimeError, "INVALID_MODEL_OUTPUT"):
            answer(knowledge_request(), provider)

    def test_missing_or_unavailable_article_is_never_rendered_verbatim(self):
        provider = model_reply({"article_id": REF, "answer": DRAFT}, {"supported": True, "relevant": False})
        reply = answer(knowledge_request(), provider)
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_INSUFFICIENT_DATA)
        self.assertFalse(reply.evidence)
        item = knowledge_request()
        item.question = "Есть ли комиссия за досрочное погашение?"
        provider = model_reply({"article_id": REF, "answer": "Комиссия не взимается."})
        reply = answer(item, provider)
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_INSUFFICIENT_DATA)
        provider.assert_called_once()
        item.context.statements[0].required = True
        reply = answer(item, Mock(side_effect=TimeoutError))
        self.assertNotIn(ARTICLE, [i.text for b in reply.blocks for i in b.items])

    def test_gap_question_keeps_the_condition_and_answer_polarity(self):
        question = "Подойдут ли выписки, если неделя пропущена?"
        article = "Выписки должны покрывать весь запрошенный период без пропусков."
        self.assertTrue(loses_article_condition(question, "Банк проверяет движение средств по счёту.", article))
        self.assertTrue(loses_article_condition(question, "Да, выписки должны охватывать весь период.", article))
        self.assertFalse(loses_article_condition(question, "Нет, выписки не покроют весь период.", article))
        self.assertTrue(loses_article_condition(question, "Нельзя подать две выписки с разрывом.", article))
        self.assertTrue(loses_article_condition(question, "Банковские уведомления не покроют весь период.", article))

    def test_split_files_need_both_conditions_without_presuming_a_gap(self):
        rules = json.loads((Path(__file__).resolve().parents[3] / "pkg/assistanthelp/knowledge-rules.json").read_text())
        article = next(a["explanation"] for a in rules["articles"] if a["code"] == "DOC_STATEMENT_PARTS")
        question = "Нужна ли непрерывная выписка, если она разбита на несколько файлов?"
        self.assertFalse(describes_statement_gap(question))
        self.assertTrue(describes_statement_gap("Если между двумя выписками потерялась неделя, их засчитают?"))
        self.assertFalse(describes_statement_gap("Можно ли приложить несколько выписок без пропусков?"))
        self.assertEqual(article_outline(article)["обязательные условия"], [
            "привязаны к одному требованию", "покрывают весь запрошенный период без пропусков"])
        self.assertTrue(loses_article_condition(question, "Для всех файлов нужен непрерывный период.", article))
        self.assertTrue(loses_article_condition(question, "Все файлы должны относиться к одному требованию.", article))
        self.assertFalse(loses_article_condition(question, "Файлы одного требования вместе должны покрыть весь период без пропусков.", article))

    def test_definition_is_separate_from_permission_to_submit(self):
        article = ("Черновик — это сохранённая заявка до отправки в банк. Когда обязательные поля и документы готовы, "
                   "сотрудник с правом подачи может отправить её на рассмотрение.")
        question = "Что такое черновик заявки?"
        self.assertEqual(article_passage(question, article), article.split(". ")[0] + ".")
        self.assertTrue(loses_article_condition(question, "Сотрудник может отправить заявку на рассмотрение.", article))
        self.assertFalse(loses_article_condition(question, "Заявка сохранена, но пока не отправлена банку.", article))
        self.assertTrue(loses_article_condition("Кто может отправить?", "Заявку может отправить сотрудник.", article))
        self.assertFalse(loses_article_condition("Кто может отправить?", "Отправить её может сотрудник с правом подачи.", article))

    def test_line_comparison_and_repayment_use_the_relevant_part(self):
        issue = "Кредитная линия позволяет получать деньги частями — траншами — в пределах установленного лимита."
        repayment = "По невозобновляемой линии погашение долга не восстанавливает доступный лимит."
        article = issue + " " + repayment
        self.assertEqual(article_passage("Чем линия отличается от выдачи всей суммы сразу?", article), issue)
        self.assertEqual(article_passage("У невозобновляемой линии вернутся ли деньги в лимит после погашения?", article), repayment)
        self.assertEqual(article_passage("Как выдают деньги и что происходит после погашения?", article), article)

    def test_nonrevolving_line_definition_retry_preserves_both_terms(self):
        rules = Path(__file__).resolve().parents[3] / "pkg/assistanthelp/knowledge-rules.json"
        article = next(a for a in json.loads(rules.read_text())["articles"] if a["code"] == "OFFER_LINE_LIMIT")
        ref = f"rule:{article['id']}@{article['version']}"
        item = knowledge_request()
        item.question = "Что такое невозобновляемая кредитная линия"
        del item.context.statements[1:]
        del item.context.evidence[1:]
        item.context.evidence[0].id = item.context.evidence[0].source_ref = ref
        statement = item.context.statements[0]
        statement.id = "s:advice:knowledge-offer_line_limit"
        statement.evidence_ids[:] = [ref]
        for variant in statement.variants:
            variant.text = article["explanation"]
        final = ("По невозобновляемой линии заёмщик может получать деньги частями в пределах установленного лимита, "
                 "но при погашении долга доступный лимит не восстанавливается.")
        provider = model_reply({"article_id": ref, "answer": "После погашения долга лимит не увеличивается."},
                               {"supported": False, "relevant": True}, {"article_id": ref, "answer": final},
                               {"supported": True, "relevant": True})
        reply = answer(item, provider)
        outline = provider.call_args_list[2].args[1]["articles"][ref]
        self.assertEqual(outline["вид кредитной линии"], "невозобновляемая")
        self.assertIn("частями", outline["как выдают деньги"])
        self.assertIn("не восстанавливает", outline["что происходит с доступным лимитом при погашении долга"])
        self.assertEqual(reply.blocks[0].items[0].text, final)
        self.assertEqual(reply.evidence[0].id, ref)

    def test_requirement_date_is_not_a_submission_or_issue_date(self):
        source = "Для ИП банк проверяет, что патент действует на дату, указанную в требовании."
        for wording in ("на дату выдачи требования", "на дату подачи заявления", "в день, когда требование было выставлено"):
            with self.subTest(wording=wording):
                self.assertTrue(changes_reference_date("Патент должен действовать " + wording, source))
        self.assertFalse(changes_reference_date("Банк смотрит, действовал ли патент на указанную в требовании дату.", source))

    def test_document_purpose_survives_subordinate_clause_paraphrase(self):
        draft = "Выписка нужна для проверки движения денег по счету за расчетный период."
        provider = model_reply({"article_id": REF, "answer": draft}, {"supported": True, "relevant": True})
        self.assertEqual(answer(knowledge_request(), provider).blocks[0].items[0].text, draft)
        self.assertTrue(adds_verification_claim("По выписке оценивают вашу платёжеспособность.", ARTICLE))

    def test_mixed_reply_preserves_document_status_without_generation(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Выписка дошла? Какую сумму предложили?"
        del item.target_ids[:]
        del item.context.statements[:]
        receipt = "Банковская выписка есть во вложениях заявки."
        amount = "Сумма действующего предложения банка — 3 000 000,00 руб."
        for key, source in (("statement-receipt", receipt), ("offer-amount", amount)):
            item.context.statements.add(id="s:advice:" + key, topic=help_pb2.STATEMENT_TOPIC_DECISION,
                target_id="next-1", required=True, evidence_ids=["ev-1"],
                variants=[help_pb2.StatementVariant(id=v, text=source) for v in ("concise", "detailed")])
        provider = Mock(side_effect=AssertionError("authoritative facts should not call the model"))
        result = answer(item, provider)
        provider.assert_not_called()
        self.assertEqual(result.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertEqual(result.fallback_reason, help_pb2.FALLBACK_REASON_NONE)
        self.assertEqual([i.text for b in result.blocks for i in b.items], [receipt, amount])

    def test_report_does_not_certify_the_reported_results(self):
        source = "Банк сверяет заявленные результаты бизнеса с отчётом."
        self.assertTrue(adds_verification_claim("Банк сравнивает результаты с реальными данными.", source))
        self.assertFalse(adds_verification_claim("Банк сравнивает результаты с данными отчёта.", source))
