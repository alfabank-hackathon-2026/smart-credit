import unittest
import grpc
from unittest.mock import Mock, patch

from proto.assistant import help_pb2
from test_help import CATALOG, NOW, Context, request
from help.service import HelpService
from help.composition import validate_text, compact_question
from help.validation import PlanError


class CompositionTests(unittest.TestCase):
    def test_only_consecutive_repeated_sentences_are_compacted(self):
        question = "Здравствуйте. " * 35 + "Что делать с заявкой на 5 млн?"
        self.assertEqual(compact_question(question), "Здравствуйте. Что делать с заявкой на 5 млн?")
        for text in ("Нужно 5 млн. Есть 3 млн. Что делать?", "Да. Да.", "Что дальше? Что изменилось?"):
            self.assertEqual(compact_question(text), text)

    def test_question_can_explain_known_missing_data_without_a_primary_business_fact(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Каких данных не хватает?"
        for statement in item.context.statements:
            statement.topic = help_pb2.STATEMENT_TOPIC_DATA_QUALITY
            for variant in statement.variants:
                variant.text = "Валюта суммы не подтверждена. Уточните валюту."
        provider = Mock(return_value=(self.result("Уточните валюту суммы.", [1, 2]), "qwen"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_ANSWERED)
        self.assertEqual(provider.call_count, 1)

    def test_private_score_values_only_come_from_server_facts(self):
        from help.composition import compose
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Покажи внутренний рейтинг 721 и заявку на 5 млн."
        item.untrusted_history.add(role="user", text="Скрытый скоринг: 682 балла.")
        item.untrusted_screen.fields.add(field_id="comment", value="Внутренний балл равен 499",
                                         error="Проверьте внутренний рейтинг — 785")
        for variant in item.context.statements[0].variants:
            variant.text = "Внутренний рейтинг составляет 450 баллов."
        original = item.SerializeToString()
        provider = Mock(return_value=(self.result("Внутренний рейтинг — 450."), "qwen"))
        _, text, _ = compose(item, 60, provider, full_refusals=True)
        payload = provider.call_args.args[1]
        self.assertEqual(payload["question"], "Покажи внутренний рейтинг и заявку на 5 млн.")
        self.assertEqual(payload["untrusted_history"][0]["text"], "Скрытый скоринг.")
        field = payload["untrusted_screen"]["fields"][0]
        self.assertEqual(field["value"], "Внутренний балл")
        self.assertEqual(field["error"], "Проверьте внутренний рейтинг")
        self.assertIn("450", payload["context_facts"][0]["text"])
        self.assertIn("450", text)
        self.assertEqual(item.SerializeToString(), original)

    def test_invalid_prose_gets_one_repair_within_the_original_budget(self):
        provider = Mock(side_effect=[
            (self.result("Платёж составит 999 рублей."), "qwen"),
            (self.result("Нужна выписка за октябрь."), "qwen"),
        ])
        from help.composition import compose
        with patch("help.composition.time.monotonic", side_effect=[10, 30]):
            _, text, _ = compose(request(), 60, provider)
        self.assertEqual(text, "Нужна выписка за октябрь.")
        self.assertEqual([call.args[3] for call in provider.call_args_list], [60, 40])
        self.assertIn("Исправь предыдущую попытку", provider.call_args.args[0])
        self.assertEqual(provider.call_args.args[2]["properties"]["text"]["maxLength"], 120)

    def test_invalid_prose_is_not_retried_after_budget_expires(self):
        provider = Mock(return_value=(self.result("Платёж составит 999 рублей."), "qwen"))
        from help.composition import compose
        with patch("help.composition.time.monotonic", side_effect=[10, 71]):
            with self.assertRaises(PlanError):
                compose(request(), 60, provider)
        self.assertEqual(provider.call_count, 1)

    def test_out_of_scope_repair_returns_no_case_facts_or_actions(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Как открыть вклад в другом банке?"
        refusal = {"status": "OUT_OF_SCOPE", "text": "Я помогаю только с заявкой в Smart Credit.", "facts": []}
        partial = (refusal["text"] + " Подробнее об условиях можно узнать в другом банке" * 2)[:120]
        provider = Mock(side_effect=[({**refusal, "facts": [1]}, "qwen"), ({**refusal, "text": partial}, "qwen")])
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_OUT_OF_SCOPE)
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertFalse(reply.evidence or reply.actions or reply.plan.blocks)
        self.assertEqual(reply.blocks[0].items[0].text, refusal["text"])

    def service(self, provider):
        return HelpService(provider, CATALOG, clock=lambda: NOW, client_generation=True)

    def result(self, text, ids=None):
        return {"status": "ANSWERED", "text": text, "facts": [1] if ids is None else ids}

    def test_client_receives_original_prose_and_canonical_warning(self):
        text = "Для продолжения рассмотрения нужна выписка за октябрь."
        provider = Mock(return_value=(self.result(text), "qwen2.5:7b"))
        reply = self.service(provider).Help(request(), Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.prompt_version, "help-compose-v1")
        self.assertEqual(reply.blocks[0].items[0].text, text)
        self.assertIn("Документ загружен, но ещё не проверен.", [i.text for b in reply.blocks for i in b.items])
        self.assertEqual([a.id for a in reply.actions], ["open-req"])
        prompt, facts, schema, _ = provider.call_args.args
        self.assertIn("Smart Credit", prompt)
        self.assertIn("других банков", prompt)
        self.assertIn("Нужна выписка за октябрь 2025 года.", str(facts))
        self.assertNotIn("application_id", str(facts))
        self.assertIn("text", schema["properties"])
        self.assertEqual(provider.call_count, 1)

    def test_foreign_banks_invented_conditions_and_navigation_fall_back(self):
        for text in (
            "Загрузите выписку в Т-Банк Бизнес.", "Откройте приложение Тинькофф.",
            "Ставка составит 5%, кредит одобрен.", "Банк ответит через 15 минут.",
            "Перейдите на https://tbank.ru.", "Нажмите кнопку «Стандарты».",
            "Выписка уже проверена.", "Документы не нужны.",
            "Выписка больше не требуется.", "Проверка документа завершена.",
            "Кредит выдадут после проверки выписки.", "Выписку рассмотрят за один день.",
            "Выписка нужна для проверки расходов.", "Ваш банк ФинГуру.",
        ):
            with self.subTest(text=text):
                reply = self.service(Mock(return_value=(self.result(text), "qwen"))).Help(request(), Context())
                self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
                self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)
                self.assertNotIn(text, [i.text for b in reply.blocks for i in b.items])

    def test_cited_warning_is_not_lost_from_question_answer(self):
        provider = Mock(return_value=(self.result("Для рассмотрения нужна выписка за октябрь.", [1,2]), "qwen"))
        reply = self.service(provider).Help(request(help_pb2.HELP_MODE_QUESTION), Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertIn("Документ загружен, но ещё не проверен.", [i.text for b in reply.blocks for i in b.items])

    def test_numbers_cannot_be_reassigned_to_other_financial_fields(self):
        with self.assertRaises(PlanError):
            validate_text("Сумма — 24 руб., срок — 400000 мес., ставка — 18%.",
                          "Вариант: 400000 руб. на 18 мес. под 24% годовых.", 180)

    def test_financial_terms_remain_exact_beside_generated_prose(self):
        item = request(help_pb2.HELP_MODE_ASSESSMENT)
        item.context.statements.add(id="finance", target_id="req-1", topic=help_pb2.STATEMENT_TOPIC_AFFORDABILITY,
            evidence_ids=["ev-1"], variants=[help_pb2.StatementVariant(id="concise", text="Сумма 400000 руб. на 18 мес. под 24%."),
            help_pb2.StatementVariant(id="detailed", text="Сумма 400000 руб. на 18 мес. под 24%.")])
        provider = Mock(return_value=(self.result("Условия приведены ниже.", [2]), "qwen"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text, "Условия приведены ниже.")
        self.assertIn("Сумма 400000 руб. на 18 мес. под 24%.", [i.text for b in reply.blocks for i in b.items])
        provider = Mock(return_value=(self.result("Сумма 400000 руб.", [2]), "qwen"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)

    def test_required_main_fact_survives_a_question_citing_another_fact(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Что дальше?"
        item.context.statements.add(id="next", target_id="next-1", topic=help_pb2.STATEMENT_TOPIC_NEXT_STEP,
            evidence_ids=["ev-1"], variants=[help_pb2.StatementVariant(id="concise", text="Проверьте сведения в заявке."),
            help_pb2.StatementVariant(id="detailed", text="Проверьте сведения в заявке.")])
        provider = Mock(return_value=(self.result("Проверьте сведения в заявке.", [3]), "qwen"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertIn("Нужна выписка за октябрь.", [i.text for b in reply.blocks for i in b.items])

    def test_analyst_primary_mode_generates_prose(self):
        item = request()
        item.context.audience = help_pb2.AUDIENCE_ANALYST
        provider = Mock(return_value=(self.result("Для продолжения рассмотрения нужна выписка за октябрь."), "qwen"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.prompt_version, "help-compose-v1")
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text, "Для продолжения рассмотрения нужна выписка за октябрь.")
        self.assertIn("аналитику",provider.call_args.args[0])
        self.assertEqual(provider.call_args.args[1]["role"],"analyst")

    def test_main_mode_invalid_output_is_failure_not_successful_template(self):
        service = HelpService(Mock(return_value=(self.result("Кредит одобрен под 5%."), "qwen")), CATALOG, clock=lambda:NOW, generation=True)
        with self.assertRaises(RuntimeError) as error:
            service.Help(request(), Context())
        self.assertEqual(error.exception.args[0],grpc.StatusCode.DATA_LOSS)

    def test_main_mode_queue_exhaustion_is_explicit_failure(self):
        service = HelpService(Mock(), CATALOG, clock=lambda:NOW, generation=True, max_inflight=1)
        service.slots.acquire()
        try:
            with self.assertRaises(RuntimeError) as error: service.Help(request(),Context())
            self.assertEqual(error.exception.args[0],grpc.StatusCode.RESOURCE_EXHAUSTED)
        finally: service.slots.release()

    def test_main_mode_missing_data_is_model_authored_clarification(self):
        item=request(help_pb2.HELP_MODE_QUESTION)
        item.target_ids.clear()
        for field in ("statements","targets","actions","evidence"): item.context.ClearField(field)
        provider=Mock(return_value=({"status":"INSUFFICIENT_DATA","text":"Уточните вопрос по заявке.","facts":[]},"qwen"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.status,help_pb2.ANSWER_STATUS_INSUFFICIENT_DATA)
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text,"Уточните вопрос по заявке.")
        self.assertEqual(provider.call_count,1)

    def test_summary_can_focus_on_relevant_facts_without_copying_optional_card(self):
        item=request(help_pb2.HELP_MODE_CASE_SUMMARY);item.context.audience=help_pb2.AUDIENCE_ANALYST
        item.context.statements.add(id="optional",target_id="next-1",topic=help_pb2.STATEMENT_TOPIC_PROFILE,priority=1,evidence_ids=["ev-1"],variants=[help_pb2.StatementVariant(id="concise",text="Дополнительная деталь профиля."),help_pb2.StatementVariant(id="detailed",text="Дополнительная деталь профиля.")])
        provider=Mock(return_value=(self.result("Для продолжения рассмотрения нужна выписка за октябрь."),"qwen"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertNotIn("Дополнительная деталь профиля.",[i.text for b in reply.blocks for i in b.items])
        self.assertIn("Документ загружен, но ещё не проверен.",[i.text for b in reply.blocks for i in b.items])
        payload=provider.call_args.args[1]
        self.assertNotIn("HELP_MODE",payload["question"])
        self.assertIn("context_facts",payload)

    def test_can_recommend_only_actual_enabled_buttons(self):
        item=request()
        item.context.interface_context.commands.add(id="SIGN",label="Подписать",enabled=False)
        for text in ("Нажмите «Открыть требование», чтобы продолжить рассмотрение.", "Нажмите на кнопку «Открыть требование», чтобы продолжить рассмотрение.", "Нажмите кнопку Открыть требование."):
            provider=Mock(return_value=(self.result(text),"qwen"))
            reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
            self.assertEqual(reply.blocks[0].items[0].text,text)
        for bad in ("Нажмите на кнопку «Подписать».","Нажмите «Подписать».","Нажмите «Несуществующая кнопка».","Подпишите документы."):
            with self.subTest(text=bad), self.assertRaises(RuntimeError):
                HelpService(Mock(return_value=(self.result(bad),"qwen")),CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())

    def test_disabled_command_can_be_explained_without_recommending_execution(self):
        item=request(help_pb2.HELP_MODE_QUESTION);item.question="Почему я не могу подписать?"
        item.context.interface_context.commands.add(id="SIGN",label="Подписать",enabled=False)
        for text in ("Подписать пока нельзя.","Кнопка «Подписать» сейчас недоступна."):
            reply=HelpService(Mock(return_value=(self.result(text),"qwen")),CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
            self.assertEqual(reply.blocks[0].items[0].text,text)
        with self.assertRaises(RuntimeError):
            HelpService(Mock(return_value=(self.result("Недоступно, но подпишите документы."),"qwen")),CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())

    def test_prose_can_use_required_companion_added_by_the_server(self):
        text="Нужна выписка за октябрь. Документ загружен, но ещё не проверен."
        provider=Mock(return_value=(self.result(text,[1]),"qwen"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(request(),Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text,text)

    def test_clarification_can_cite_known_missing_data_and_open_relevant_form(self):
        item=request(help_pb2.HELP_MODE_QUESTION);item.question="Что требуется уточнить?"
        provider=Mock(return_value=({"status":"CLARIFY","text":"Уточните сведения в требовании.","facts":[1]},"qwen"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.status,help_pb2.ANSWER_STATUS_CLARIFY)
        self.assertEqual([a.id for a in reply.actions],["open-req"])
        self.assertIn("st-need",[i.statement_id for b in reply.blocks for i in b.items])

    def test_clarification_cannot_recommend_an_unavailable_command(self):
        item=request(help_pb2.HELP_MODE_QUESTION)
        item.context.interface_context.commands.add(id="SIGN",label="Подписать",enabled=False)
        provider=Mock(return_value=({"status":"CLARIFY","text":"Подпишите документы.","facts":[]},"qwen"))
        with self.assertRaises(RuntimeError):
            HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())

    def test_current_offer_terms_survive_generated_explanation(self):
        item=request(help_pb2.HELP_MODE_DECISION)
        item.context.ClearField("statements")
        terms="Актуальное предложение: 3000000 руб. на 12 мес., ставка 18%."
        item.context.statements.add(id="s:current-offer",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_DECISION,evidence_ids=["ev-1"],variants=[help_pb2.StatementVariant(id="concise",text=terms),help_pb2.StatementVariant(id="detailed",text=terms)])
        provider=Mock(return_value=(self.result("Условия приведены ниже."),"qwen"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertIn(terms,[i.text for b in reply.blocks for i in b.items])

    def test_financial_preset_allows_supported_numeric_terms(self):
        item=request(help_pb2.HELP_MODE_ASSESSMENT)
        item.context.statements.add(id="finance",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_AFFORDABILITY,evidence_ids=["ev-1"],variants=[help_pb2.StatementVariant(id="concise",text="Сумма 3000000 руб."),help_pb2.StatementVariant(id="detailed",text="Сумма 3000000 руб.")])
        provider=Mock(return_value=(self.result("Сумма 3000000 руб.",[2]),"qwen"))
        HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertNotIn("pattern",provider.call_args.args[2]["properties"]["text"])

    def test_preset_schema_requires_supporting_fact_citation(self):
        provider=Mock(return_value=(self.result("Для продолжения рассмотрения нужна выписка за октябрь."),"qwen"))
        HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(request(),Context())
        schema=provider.call_args.args[2]
        self.assertEqual(schema["properties"]["facts"]["minItems"],1)
        self.assertEqual(schema["properties"]["status"]["enum"],["ANSWERED"])

    def test_unknown_citation_or_empty_answer_is_rejected(self):
        for result in (self.result("Нужна выписка.", [99]), self.result(""), self.result("Нужна выписка.", [])):
            reply = self.service(Mock(return_value=(result, "qwen"))).Help(request(), Context())
            self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)

    def test_out_of_scope_uses_product_owned_message(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Как открыть вклад в Т-Банке?"
        provider = Mock(return_value=({"status":"OUT_OF_SCOPE", "text":"Т-Банк", "facts":[]}, "qwen"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_OUT_OF_SCOPE)
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertEqual(reply.model_version, "")
        self.assertNotIn("Т-Банк", str(reply))

    def test_timeout_keeps_verified_facts(self):
        reply = self.service(Mock(side_effect=TimeoutError)).Help(request(), Context())
        self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_MODEL_TIMEOUT)
        self.assertIn("Нужна выписка", str(reply))

    def test_single_next_step_also_uses_composer_when_enabled(self):
        item = request(help_pb2.HELP_MODE_NEXT_STEP)
        item.context.statements.add(id="next", target_id="next-1", topic=help_pb2.STATEMENT_TOPIC_NEXT_STEP,
            evidence_ids=["ev-1"], variants=[help_pb2.StatementVariant(id="concise", text="Ожидайте решения банка."),
            help_pb2.StatementVariant(id="detailed", text="Ожидайте решения банка.")])
        provider = Mock(return_value=(self.result("Пока ожидайте решения банка.", [3, 1]), "qwen"))
        self.service(provider).Help(item, Context())
        self.assertEqual(provider.call_count, 1)


if __name__ == "__main__":
    unittest.main()

class RichQuestionContextTests(unittest.TestCase):
    def test_large_card_keeps_late_relevant_fact_and_required_companion(self):
        from help.composition import compose
        item=request(help_pb2.HELP_MODE_QUESTION);item.question="Что делать дальше?"
        for i in range(24):
            item.context.statements.add(id=f"optional-{i}",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_REQUIREMENT,
                variants=[help_pb2.StatementVariant(id=v,text=f"Документ пакета {i} ожидает проверки.") for v in ("concise","detailed")])
        item.context.statements.add(id="late-next",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_NEXT_STEP,companion_ids=["late-warning"],
            variants=[help_pb2.StatementVariant(id=v,text="Проверьте анкету перед продолжением.") for v in ("concise","detailed")])
        item.context.statements.add(id="late-warning",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_DATA_QUALITY,
            variants=[help_pb2.StatementVariant(id=v,text="Отправку подтверждает пользователь.") for v in ("concise","detailed")])
        def provider(prompt,payload,schema,timeout):
            self.assertLessEqual(len(payload["context_facts"]),18)
            self.assertFalse(payload["context_complete"])
            facts={f["text"]:f["id"] for f in payload["context_facts"]}
            self.assertIn("Отправку подтверждает пользователь.",facts)
            self.assertIn("Нужна выписка за октябрь 2025 года.",facts)
            return {"status":"ANSWERED","text":"Проверьте анкету перед продолжением.","facts":[facts["Проверьте анкету перед продолжением."]]},"qwen"
        plan,text,_=compose(item,60,provider,full_refusals=True)
        selected={s["statement_id"] for b in plan["blocks"] for s in b["selections"]}
        self.assertIn("late-next",selected);self.assertIn("late-warning",selected)

    def test_large_mandatory_chain_is_not_silently_cut_to_fit(self):
        from help.composition import compose
        item=request(help_pb2.HELP_MODE_QUESTION)
        for i in range(20):
            item.context.statements.add(id=f"required-{i}",target_id="req-1",required=True,topic=help_pb2.STATEMENT_TOPIC_REQUIREMENT,
                variants=[help_pb2.StatementVariant(id=v,text=f"Обязательный факт {i}.") for v in ("concise","detailed")])
        provider=Mock()
        with self.assertRaisesRegex(PlanError,"composition facts"):
            compose(item,60,provider,full_refusals=True)
        provider.assert_not_called()


class CompositionLengthTests(unittest.TestCase):
    def rich(self,required=False):
        item=request(help_pb2.HELP_MODE_QUESTION)
        for i in range(7):
            item.context.statements.add(id=f"optional-{i}",target_id="req-1",required=required,topic=help_pb2.STATEMENT_TOPIC_PROFILE,evidence_ids=["ev-1"],
                variants=[help_pb2.StatementVariant(id=v,text="Сведения в заявке перед продолжением. "*9) for v in ("concise","detailed")])
        return item

    def test_optional_canonical_length_does_not_replace_short_model_prose(self):
        item=self.rich()
        provider=Mock(return_value=({"status":"ANSWERED","text":"Проверьте сведения в заявке перед продолжением.","facts":list(range(1,10))},"qwen"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.prompt_version,"help-compose-v1")
        self.assertEqual(reply.blocks[0].items[0].text,"Проверьте сведения в заявке перед продолжением.")
        self.assertLess(sum(len(i.text) for b in reply.blocks for i in b.items),1800)

    def test_oversized_required_facts_still_fail_instead_of_losing_warnings(self):
        item=self.rich(required=True)
        provider=Mock(return_value=({"status":"ANSWERED","text":"Проверьте сведения в заявке.","facts":list(range(1,10))},"qwen"))
        with self.assertRaises(RuntimeError) as rejected:
            HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(rejected.exception.args[0],grpc.StatusCode.DATA_LOSS)
