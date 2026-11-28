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
        provider = Mock(return_value=(self.result("Уточните валюту.", [1, 2]), "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_ANSWERED)
        self.assertEqual(provider.call_count, 1)

    def test_provider_receives_only_selected_requirement_and_companion(self):
        from help.composition import compose
        item = request()
        item.context.documents.add(id="other-file", source_ref="unused-source")
        item.context.active_request_ids.append("other-request")
        item.context.current_offer.product_name = "unused-offer"
        item.context.interface_context.fields.add(id="comment", value="unused-field")
        item.untrusted_history.add(role="user", text="unused-history")
        item.untrusted_screen.fields.add(field_id="comment", value="unused-screen")
        original = item.SerializeToString()
        provider = Mock(return_value=(self.result("Нужна выписка за октябрь."), "qwen2.5:7b"))
        compose(item, 60, provider, full_refusals=True)
        payload = provider.call_args.args[1]
        self.assertEqual(set(payload), {"question", "context_facts", "actions", "context_complete"})
        self.assertEqual([f["id"] for f in payload["context_facts"]], [1, 2])
        self.assertFalse(any(key in str(payload) for key in ("unused-", "other-", "req-1", "ev-1", "doc-1")))
        self.assertEqual(item.SerializeToString(), original)

    def test_duplicate_local_citation_gets_one_repair_within_the_original_budget(self):
        provider = Mock(side_effect=[
            (self.result("Нужна выписка за октябрь.", [1, 1]), "qwen2.5:7b"),
            (self.result("Нужна выписка за октябрь."), "qwen2.5:7b"),
        ])
        from help.composition import compose
        with patch("help.composition.time.monotonic", side_effect=[10, 30]):
            _, text, _ = compose(request(), 60, provider, can_retry=lambda: True)
        self.assertEqual(text, "Нужна выписка за октябрь.")
        self.assertEqual([call.args[3] for call in provider.call_args_list], [60, 40])
        self.assertEqual(provider.call_args_list[0].args[1], provider.call_args_list[1].args[1])
        self.assertIn("Сформируй один новый ответ", provider.call_args.args[0])
        self.assertEqual(provider.call_args.args[2]["properties"]["text"]["maxLength"], 120)

    def test_duplicate_is_not_retried_after_budget_expires(self):
        provider = Mock(return_value=(self.result("Нужна выписка за октябрь.", [1, 1]), "qwen2.5:7b"))
        from help.composition import compose
        with patch("help.composition.time.monotonic", side_effect=[10, 71]):
            with self.assertRaisesRegex(PlanError, "CITATION_DUPLICATE"):
                compose(request(), 60, provider, can_retry=lambda: True)
        self.assertEqual(provider.call_count, 1)

    def test_model_selected_refusal_has_only_the_catalog_message(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        refusal = {"status": "OUT_OF_SCOPE", "text": "Сгенерированный текст.", "facts": []}
        provider = Mock(return_value=(refusal, "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_OUT_OF_SCOPE)
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertFalse(reply.evidence or reply.actions or reply.plan.blocks or reply.model_version)
        self.assertEqual(reply.blocks[0].items[0].text, CATALOG["phrases"]["OUT_OF_SCOPE"])
        self.assertEqual(provider.call_count, 1)

    def service(self, provider):
        return HelpService(provider, CATALOG, clock=lambda: NOW, client_generation=True)

    def result(self, text, ids=None):
        return {"status": "ANSWERED", "text": text, "facts": [1] if ids is None else ids}

    def test_period_first_and_status_are_grounded_and_displayed_once(self):
        item = request()
        text = "За октябрь нужна выписка. Документ загружен, но пока не проверен."
        provider = Mock(return_value=(self.result(text, [1, 2]), "qwen2.5:7b"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual([i.text for b in reply.blocks for i in b.items], [text])
        self.assertEqual(list(reply.blocks[0].items[0].evidence_ids), ["ev-1"])
        self.assertEqual([a.id for a in reply.actions], ["open-req"])
        for changed in ("За ноябрь нужна выписка.", "За октябрь не нужна выписка.",
                        "За октябрь нужна справка.", "Документ загружен и проверен."):
            with self.subTest(changed=changed):
                reply = self.service(Mock(return_value=(self.result(changed), "qwen2.5:7b"))).Help(item, Context())
                self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)

    def test_uncovered_claims_and_financial_associations_survive_composition(self):
        from help.composition import composed_blocks
        facts = [
            ("draft", "application", "Заявка сохранена как черновик. Для продолжения откройте анкету."),
            ("offer", "one", "Условия первого предложения. Платёж — 500 ₽."),
            ("other", "two", "Условия второго предложения. Платёж — 500 ₽."),
        ]
        statements = {}
        canonical = help_pb2.Block(kind=help_pb2.BLOCK_KIND_DETAILS)
        for key, target, fact in facts:
            statements[key] = help_pb2.Statement(id=key, target_id=target, evidence_ids=[key])
            statements[key].variants.add(id="concise", text=fact)
            canonical.items.add(statement_id=key, text=fact, evidence_ids=[key])
        summary = "Откройте анкету, чтобы продолжить."
        blocks = composed_blocks(summary, [canonical], statements, set(statements))
        self.assertEqual([i.text for b in blocks for i in b.items],
                         [summary, "Заявка сохранена как черновик.", facts[1][2], facts[2][2]])
        self.assertEqual(list(blocks[0].items[0].evidence_ids), ["draft"])

    def test_compound_wording_and_financial_typography_preserve_claims(self):
        from help.prompts import POLICY
        from help.prose_validation import source_bound
        item = request()
        facts = item.context.statements
        joined = "За октябрь требуется выписка, а документ загружен, но ещё не проверен."
        self.assertTrue(source_bound(joined, facts, [], [], POLICY))
        self.assertFalse(source_bound(joined.replace("не проверен", "проверен"), facts, [], [], POLICY))
        for fact, value in zip(facts, ["Сумма предложения — 3 000 000,01 руб. на 2026-11-28.",
                                       "Платёж — 100,00 руб."]):
            for v in fact.variants:
                v.text = value
        proof = lambda text: source_bound(text, facts, [], [], POLICY)
        self.assertTrue(proof("Сумма предложения — 3000000.01 ₽ на 28.11.2026."))
        self.assertTrue(proof("Платёж — 100 рублей."))
        for changed in ["Платёж — 3000000.01 ₽.", "Сумма предложения — 3000000.10 ₽ на 28.11.2026.",
                        "Сумма предложения — 3000000.01 ₽ на 29.11.2026."]:
            self.assertFalse(proof(changed))

    def test_client_receives_original_prose_and_canonical_warning(self):
        text = "Для продолжения рассмотрения нужна выписка за октябрь."
        provider = Mock(return_value=(self.result(text), "qwen2.5:7b"))
        reply = self.service(provider).Help(request(), Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.prompt_version, "help-compose-v3")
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
                reply = self.service(Mock(return_value=(self.result(text), "qwen2.5:7b"))).Help(request(), Context())
                self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
                self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)
                self.assertNotIn(text, [i.text for b in reply.blocks for i in b.items])

    def test_cited_warning_is_not_lost_from_question_answer(self):
        provider = Mock(return_value=(self.result("Для рассмотрения нужна выписка за октябрь.", [1,2]), "qwen2.5:7b"))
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
        provider = Mock(return_value=(self.result("Условия приведены ниже.", [2]), "qwen2.5:7b"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text, "Условия приведены ниже.")
        self.assertIn("Сумма 400000 руб. на 18 мес. под 24%.", [i.text for b in reply.blocks for i in b.items])
        provider = Mock(return_value=(self.result("Сумма 400000 руб. на 18 мес. под 24%.", [2]), "qwen2.5:7b"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)

    def test_next_step_excludes_unrelated_required_document(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Что дальше?"
        item.target_ids.clear()
        item.context.statements.add(id="next", target_id="next-1", topic=help_pb2.STATEMENT_TOPIC_NEXT_STEP,
            evidence_ids=["ev-1"], variants=[help_pb2.StatementVariant(id="concise", text="Проверьте сведения в заявке."),
            help_pb2.StatementVariant(id="detailed", text="Проверьте сведения в заявке.")])
        provider = Mock(return_value=(self.result("Проверьте сведения в заявке.", [2]), "qwen2.5:7b"))
        reply = self.service(provider).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertNotIn("Нужна выписка за октябрь.", [i.text for b in reply.blocks for i in b.items])

    def test_analyst_primary_mode_generates_prose(self):
        item = request()
        item.context.audience = help_pb2.AUDIENCE_ANALYST
        provider = Mock(return_value=(self.result("Для продолжения рассмотрения нужна выписка за октябрь."), "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.prompt_version, "help-compose-v3")
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text, "Для продолжения рассмотрения нужна выписка за октябрь.")
        self.assertIn("аналитику",provider.call_args.args[0])
        self.assertNotIn("role", provider.call_args.args[1])

    def test_unverified_claim_uses_independently_rebuilt_plan(self):
        provider = Mock(return_value=(self.result("Кредит одобрен под 5%."), "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda:NOW, generation=True).Help(request(), Context())
        self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertIn("Нужна выписка", str(reply))
        self.assertNotIn("5%", str(reply))
        self.assertEqual(provider.call_count, 1)

    def test_invalid_composition_contract_is_explicit_failure(self):
        provider = Mock(return_value=(self.result("Нужна выписка.", [99]), "qwen2.5:7b"))
        with self.assertRaises(RuntimeError) as error:
            HelpService(provider, CATALOG, clock=lambda:NOW, generation=True).Help(request(), Context())
        self.assertEqual(error.exception.args[0],grpc.StatusCode.DATA_LOSS)

    def test_main_mode_queue_exhaustion_is_explicit_failure(self):
        service = HelpService(Mock(), CATALOG, clock=lambda:NOW, generation=True, max_inflight=1)
        service.slots.acquire()
        try:
            with self.assertRaises(RuntimeError) as error: service.Help(request(),Context())
            self.assertEqual(error.exception.args[0],grpc.StatusCode.RESOURCE_EXHAUSTED)
        finally: service.slots.release()

    def test_missing_data_is_local(self):
        item=request(help_pb2.HELP_MODE_QUESTION)
        item.target_ids.clear()
        for field in ("statements","targets","actions","evidence"): item.context.ClearField(field)
        provider=Mock(return_value=({"status":"INSUFFICIENT_DATA","text":"Уточните вопрос по заявке.","facts":[]},"qwen2.5:7b"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.status,help_pb2.ANSWER_STATUS_INSUFFICIENT_DATA)
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertEqual(reply.blocks[0].items[0].text, CATALOG["phrases"]["INSUFFICIENT_DATA"])
        provider.assert_not_called()

    def test_summary_can_focus_on_relevant_facts_without_copying_optional_card(self):
        item=request(help_pb2.HELP_MODE_CASE_SUMMARY);item.context.audience=help_pb2.AUDIENCE_ANALYST
        item.context.statements.add(id="optional",target_id="next-1",topic=help_pb2.STATEMENT_TOPIC_PROFILE,priority=1,evidence_ids=["ev-1"],variants=[help_pb2.StatementVariant(id="concise",text="Дополнительная деталь профиля."),help_pb2.StatementVariant(id="detailed",text="Дополнительная деталь профиля.")])
        provider=Mock(return_value=({"i":1},"qwen2.5:7b"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.prompt_version, "help-plan-v2")
        self.assertNotIn("Дополнительная деталь профиля.",[i.text for b in reply.blocks for i in b.items])
        self.assertIn("Документ загружен, но ещё не проверен.",[i.text for b in reply.blocks for i in b.items])
        self.assertEqual(set(provider.call_args.args[1]), {"q","f"})

    def test_selector_emphasis_preserves_related_recommendation_and_canonical_finance(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Какой следующий шаг обоснован расчётом и потребностью клиента?"
        item.target_ids.clear()
        item.context.audience = help_pb2.AUDIENCE_ANALYST
        item.context.ClearField("statements")
        for key, topic, text, priority in (
            ("need", help_pb2.STATEMENT_TOPIC_AFFORDABILITY, "Для закупки требуется 400000 руб.", 90),
            ("budget", help_pb2.STATEMENT_TOPIC_AFFORDABILITY, "Собственные средства составляют 50000 руб.", 80),
            ("step", help_pb2.STATEMENT_TOPIC_DECISION, "Аналитик может подготовить встречное предложение.", 70),
        ):
            item.context.statements.add(id=key, target_id="req-1", required=True, priority=priority,
                topic=topic, evidence_ids=["ev-1"], variants=[
                    help_pb2.StatementVariant(id=v, text=text) for v in ("concise", "detailed")])
        provider = Mock(return_value=({"i": 2}, "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.prompt_version, "help-plan-v2")
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_ANSWERED)
        payload = provider.call_args.args[1]
        self.assertEqual(set(payload), {"q", "f"})
        lines = [line for b in reply.blocks for line in b.items]
        self.assertEqual(lines[0].text, payload["f"][1][1])
        self.assertEqual({line.statement_id for line in lines}, {"need", "budget", "step"})
        self.assertEqual([a.id for a in reply.actions], ["open-req"])
        self.assertEqual(provider.call_count, 1)

    def test_source_review_preserves_confirmed_next_steps_on_the_same_subject(self):
        from help.context_selection import project_request, topic_names
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.context.audience = help_pb2.AUDIENCE_ANALYST
        item.target_ids.clear()
        item.context.ClearField("statements")
        for key, target, topic, text in (
            ("variance", "req-1", help_pb2.STATEMENT_TOPIC_DATA_QUALITY, "Источники указывают разные остатки на конец месяца."),
            ("review", "req-1", help_pb2.STATEMENT_TOPIC_DECISION, "Аналитик вправе запросить уточнение остатка."),
            ("check", "req-1", help_pb2.STATEMENT_TOPIC_NEXT_STEP, "Сопоставьте исходные записи перед подготовкой решения."),
            ("other", "next-1", help_pb2.STATEMENT_TOPIC_NEXT_STEP, "Другой этап по отдельному требованию."),
            ("payment", "next-1", help_pb2.STATEMENT_TOPIC_AFFORDABILITY, "Платёж составляет 5000 рублей."),
        ):
            item.context.statements.add(id=key, target_id=target, required=True, priority=80, topic=topic,
                evidence_ids=["ev-1"], variants=[help_pb2.StatementVariant(id=v, text=text) for v in ("concise", "detailed")])
        for question in ("Сверьте значения в форме и банковской выписке. Какой шаг нужно предпринять дальше?",
                         "Цифры расчёта расходятся с показателями в анкете.",
                         "В форме один итог, а в выписке другой."):
            with self.subTest(question=question):
                item.question = question
                scoped = project_request(item)
                self.assertEqual({s.id for s in scoped.context.statements}, {"variance", "review", "check"})
                provider = Mock(return_value=({"i": 1}, "qwen2.5:7b"))
                reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
                self.assertEqual(reply.prompt_version, "help-plan-v2")
                self.assertEqual({line.statement_id for b in reply.blocks for line in b.items}, {"variance", "review", "check"})
                self.assertEqual([a.id for a in reply.actions], ["open-req"])
        self.assertIn("AFFORDABILITY", topic_names("Сравните значения в форме и выписке. Какова ставка?"))
        self.assertNotIn("DATA_QUALITY", topic_names("Сравните ставки и суммы вариантов расчёта."))

    def test_complete_summary_with_a_document_warning_is_answered(self):
        item = request(help_pb2.HELP_MODE_CASE_SUMMARY)
        item.context.audience = help_pb2.AUDIENCE_ANALYST
        reply = HelpService(Mock(return_value=({"i": 1}, "qwen2.5:7b")), CATALOG,
                            clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.status, help_pb2.ANSWER_STATUS_ANSWERED)
        self.assertEqual({line.statement_id for b in reply.blocks for line in b.items}, {"st-need", "st-not-verified"})

    def test_factor_selection_is_bound_to_evidence_kind_on_the_same_target(self):
        from help.context_selection import project_request
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Какие факторы учитываются при оценке риска?"
        item.target_ids.clear()
        item.context.ClearField("statements")
        item.context.targets[0].kind = help_pb2.TARGET_KIND_FACTOR
        source = item.context.evidence.add()
        source.CopyFrom(item.context.evidence[0])
        source.id, source.kind = "periods", help_pb2.EVIDENCE_KIND_FINANCIAL
        for key, target, evidence in (("flow", "req-1", "periods"), ("profile", "req-1", "ev-1"),
                                      ("option", "next-1", "periods")):
            item.context.statements.add(id=key, target_id=target, topic=help_pb2.STATEMENT_TOPIC_AFFORDABILITY,
                                        evidence_ids=[evidence], variants=[help_pb2.StatementVariant(id=v, text=key)
                                        for v in ("concise", "detailed")])
        scoped = project_request(item)
        self.assertEqual([s.id for s in scoped.context.statements], ["flow"])
        self.assertEqual([s.id for s in scoped.context.evidence], ["periods"])
        self.assertEqual([a.id for a in scoped.context.actions], ["open-req"])

    def test_can_recommend_only_actual_enabled_buttons(self):
        item=request()
        item.context.interface_context.commands.add(id="SIGN",label="Подписать",enabled=False)
        for text in ("Нажмите «Открыть требование», чтобы продолжить рассмотрение.", "Нажмите на кнопку «Открыть требование», чтобы продолжить рассмотрение.", "Нажмите кнопку Открыть требование."):
            provider=Mock(return_value=(self.result(text),"qwen2.5:7b"))
            reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
            self.assertEqual(reply.blocks[0].items[0].text,text)
        for bad in ("Нажмите на кнопку «Подписать».","Нажмите «Подписать».","Подпишите документы."):
            with self.subTest(text=bad), self.assertRaises(RuntimeError):
                HelpService(Mock(return_value=(self.result(bad),"qwen2.5:7b")),CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())

        provider = Mock(return_value=(self.result("Нажмите «Несуществующая кнопка»."), "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)
        self.assertEqual([a.id for a in reply.actions], ["open-req"])
        self.assertNotIn("Несуществующая", str(reply))
        self.assertEqual(provider.call_count, 1)

    def test_disabled_command_can_be_explained_without_recommending_execution(self):
        item=request(help_pb2.HELP_MODE_QUESTION);item.question="Почему я не могу подписать?"
        item.context.interface_context.commands.add(id="SIGN",label="Подписать",enabled=False)
        for text in ("Подписать пока нельзя.","Кнопка «Подписать» сейчас недоступна."):
            reply=HelpService(Mock(return_value=(self.result(text),"qwen2.5:7b")),CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
            self.assertEqual(reply.blocks[0].items[0].text,text)
        with self.assertRaises(RuntimeError):
            HelpService(Mock(return_value=(self.result("Недоступно, но подпишите документы."),"qwen2.5:7b")),CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())

    def test_prose_can_use_required_companion_added_by_the_server(self):
        text="Нужна выписка за октябрь. Документ загружен, но ещё не проверен."
        provider=Mock(return_value=(self.result(text,[1]),"qwen2.5:7b"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(request(),Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.blocks[0].items[0].text,text)

    def test_clarification_can_cite_known_missing_data_and_open_relevant_form(self):
        item=request(help_pb2.HELP_MODE_QUESTION);item.question="Что требуется уточнить?"
        provider=Mock(return_value=({"status":"CLARIFY","text":"Уточните сведения в требовании.","facts":[1]},"qwen2.5:7b"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertEqual(reply.status,help_pb2.ANSWER_STATUS_CLARIFY)
        self.assertEqual([a.id for a in reply.actions], ["open-req"])
        self.assertEqual([e.id for e in reply.evidence], ["ev-1"])
        self.assertEqual(reply.blocks[-1].items[0].text, CATALOG["phrases"]["CLARIFY"])

    def test_clarification_uses_only_the_catalog_even_with_empty_references(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        provider = Mock(return_value=({"status":"CLARIFY","text":"Сгенерированный текст.","facts":[]},"qwen2.5:7b"))
        reply = HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.blocks[0].items[0].text, CATALOG["phrases"]["CLARIFY"])
        self.assertEqual([t.id for t in reply.clarify_targets], ["req-1"])

    def test_current_offer_terms_survive_generated_explanation(self):
        item=request(help_pb2.HELP_MODE_DECISION)
        item.context.ClearField("statements")
        terms="Актуальное предложение: 3000000 руб. на 12 мес., ставка 18%."
        item.context.statements.add(id="s:current-offer",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_DECISION,evidence_ids=["ev-1"],variants=[help_pb2.StatementVariant(id="concise",text=terms),help_pb2.StatementVariant(id="detailed",text=terms)])
        provider=Mock(return_value=(self.result("Условия приведены ниже."),"qwen2.5:7b"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertIn(terms,[i.text for b in reply.blocks for i in b.items])

    def test_financial_preset_allows_supported_numeric_terms(self):
        item=request(help_pb2.HELP_MODE_ASSESSMENT)
        item.context.statements.add(id="finance",target_id="req-1",topic=help_pb2.STATEMENT_TOPIC_AFFORDABILITY,evidence_ids=["ev-1"],variants=[help_pb2.StatementVariant(id="concise",text="Сумма 3000000 руб."),help_pb2.StatementVariant(id="detailed",text="Сумма 3000000 руб.")])
        provider=Mock(return_value=(self.result("Сумма 3000000 руб.",[2]),"qwen2.5:7b"))
        HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertNotIn("pattern",provider.call_args.args[2]["properties"]["text"])

    def test_preset_schema_requires_supporting_fact_citation(self):
        provider=Mock(return_value=(self.result("Для продолжения рассмотрения нужна выписка за октябрь."),"qwen2.5:7b"))
        HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(request(),Context())
        schema=provider.call_args.args[2]
        self.assertEqual(schema["properties"]["facts"]["minItems"],1)
        self.assertEqual(schema["properties"]["status"]["enum"],["ANSWERED"])

    def test_unknown_citation_or_empty_answer_is_rejected(self):
        for result in (self.result("Нужна выписка.", [99]), self.result(""), self.result("Нужна выписка.", [])):
            reply = self.service(Mock(return_value=(result, "qwen2.5:7b"))).Help(request(), Context())
            self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)

    def test_out_of_scope_uses_product_owned_message(self):
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Как открыть вклад в Т-Банке?"
        provider = Mock(return_value=({"status":"OUT_OF_SCOPE", "text":"Т-Банк", "facts":[]}, "qwen2.5:7b"))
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
        provider = Mock(return_value=(self.result("Пока ожидайте решения банка.", [3, 1]), "qwen2.5:7b"))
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
            self.assertNotIn("Нужна выписка за октябрь 2025 года.",facts)
            return {"status":"ANSWERED","text":"Проверьте анкету перед продолжением.","facts":[facts["Проверьте анкету перед продолжением."]]},"qwen2.5:7b"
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
            item.context.statements.add(id=f"optional-{i}",target_id="req-1",required=required,topic=help_pb2.STATEMENT_TOPIC_REQUIREMENT,evidence_ids=["ev-1"],
                variants=[help_pb2.StatementVariant(id=v,text="Сведения в заявке перед продолжением. "*9) for v in ("concise","detailed")])
        return item

    def test_optional_canonical_length_does_not_replace_short_model_prose(self):
        item=self.rich()
        provider=Mock(return_value=({"status":"ANSWERED","text":"Проверьте сведения в заявке перед продолжением.","facts":list(range(1,10))},"qwen2.5:7b"))
        reply=HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(reply.source,help_pb2.RESPONSE_SOURCE_MODEL)
        self.assertEqual(reply.prompt_version,"help-compose-v3")
        self.assertEqual(reply.blocks[0].items[0].text,"Проверьте сведения в заявке перед продолжением.")
        self.assertLess(sum(len(i.text) for b in reply.blocks for i in b.items),1800)

    def test_oversized_required_facts_still_fail_instead_of_losing_warnings(self):
        item=self.rich(required=True)
        provider=Mock(return_value=({"status":"ANSWERED","text":"Проверьте сведения в заявке.","facts":list(range(1,10))},"qwen2.5:7b"))
        with self.assertRaises(RuntimeError) as rejected:
            HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(item,Context())
        self.assertEqual(rejected.exception.args[0],grpc.StatusCode.DATA_LOSS)


class ProjectedContractTests(unittest.TestCase):
    def test_every_role_mode_and_repair_keeps_common_role_and_task(self):
        from help.prompts import COMMON_CORE, POLICY, help_prompt
        for role in ("AUDIENCE_CLIENT", "AUDIENCE_ANALYST"):
            for mode in POLICY["modes"]:
                item = request(help_pb2.HelpMode.Value("HELP_MODE_" + mode))
                item.context.audience = help_pb2.Audience.Value(role)
                for correction in ("", *POLICY["repair_codes"]):
                    with self.subTest(role=role, mode=mode, correction=correction):
                        prompt = help_prompt(item, 120, mode == "QUESTION", correction)
                        self.assertTrue(prompt.startswith(COMMON_CORE))
                        self.assertIn(POLICY["roles"][role], prompt)
                        self.assertIn(POLICY["modes"][mode], prompt)
                        if mode == "QUESTION":
                            self.assertIn(POLICY["finance"], prompt)
                        if correction:
                            self.assertIn(POLICY["repair_codes"][correction], prompt)

    def test_both_subjects_and_only_their_sources_reach_composition(self):
        from help.composition import compose
        item = request(help_pb2.HELP_MODE_QUESTION)
        item.question = "Какой документ нужен и какова ставка?"
        item.target_ids.clear()
        for key, topic, phrase in [
                ("finance", help_pb2.STATEMENT_TOPIC_OPTION, "Ставка по варианту — 12%."),
                ("other", help_pb2.STATEMENT_TOPIC_PROFILE, "Другая страница профиля.")]:
            item.context.statements.add(id=key, topic=topic, target_id="next-1", evidence_ids=["ev-1"],
                variants=[help_pb2.StatementVariant(id=v, text=phrase) for v in ("concise", "detailed")])
        item.context.current_offer.product_name = "Неиспользуемое название"
        original = item.SerializeToString()
        provider = Mock(return_value=({"status":"ANSWERED", "text":"Нужна выписка за октябрь.", "facts":[1]}, "qwen2.5:7b"))
        compose(item, 10, provider)
        facts = provider.call_args.args[1]["context_facts"]
        self.assertEqual([f["topic"] for f in facts], ["REQUIREMENT", "DATA_QUALITY", "OPTION"])
        self.assertNotIn("Неиспользуемое название", str(facts))
        self.assertEqual(item.SerializeToString(), original)

    def test_unverifiable_binding_uses_whole_cited_fact_and_fresh_metadata(self):
        item = request()
        provider = Mock(return_value=({"status":"ANSWERED", "text":"Сегодня приёмная закрыта.", "facts":[1]}, "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(reply.source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
        self.assertEqual(reply.fallback_reason, help_pb2.FALLBACK_REASON_INVALID_MODEL_OUTPUT)
        self.assertNotIn("приёмная", str(reply))
        self.assertIn("Нужна выписка", str(reply))
        self.assertEqual(provider.call_count, 1)

    def test_retry_requires_both_immutable_scope_and_live_grant(self):
        from help.composition import compose
        for mutate, active in ((True, True), (False, False)):
            with self.subTest(mutate=mutate, active=active):
                item = request()
                def generate(*args):
                    if mutate:
                        item.context.source_revision = "next"
                    return {"status":"ANSWERED","text":"Нужна выписка за октябрь.","facts":[1,1]}, "qwen2.5:7b"
                provider = Mock(side_effect=generate)
                if mutate:
                    with self.assertRaisesRegex(PlanError, "CITATION_DUPLICATE"):
                        compose(item, 30, provider, can_retry=lambda: active)
                else:
                    plan, text, _ = compose(item, 30, provider, can_retry=lambda: active)
                    self.assertIsNone(text)
                    self.assertEqual(plan["status"], "ANSWERED")
                self.assertEqual(provider.call_count, 1)

    def test_missing_citation_only_repairs_independently_identified_source(self):
        from help.composition import compose
        for first, expected_calls in (("Нужна выписка за октябрь.", 2), ("Сегодня приёмная закрыта.", 1)):
            with self.subTest(first=first):
                provider = Mock(side_effect=[({"status":"ANSWERED","text":first,"facts":[]}, "qwen2.5:7b"),
                    ({"status":"ANSWERED","text":"Нужна выписка за октябрь.","facts":[1]}, "qwen2.5:7b")])
                if expected_calls == 2:
                    compose(request(), 30, provider, can_retry=lambda: True)
                else:
                    with self.assertRaises(PlanError):
                        compose(request(), 30, provider, can_retry=lambda: True)
                self.assertEqual(provider.call_count, expected_calls)

    def test_companions_expand_after_validating_the_citation_budget(self):
        item = request()
        for i in range(17):
            key = f"related-{i}"
            item.context.statements[0].companion_ids.append(key)
            item.context.statements.add(id=key, topic=help_pb2.STATEMENT_TOPIC_DATA_QUALITY, target_id="req-1",
                evidence_ids=["ev-1"], variants=[help_pb2.StatementVariant(id=v, text="Проверка продолжается.") for v in ("concise", "detailed")])
        provider = Mock(return_value=({"status":"ANSWERED","text":"Нужна выписка за октябрь.","facts":[1]}, "qwen2.5:7b"))
        reply = HelpService(provider, CATALOG, clock=lambda: NOW, generation=True).Help(item, Context())
        self.assertEqual(provider.call_args.args[2]["properties"]["facts"]["maxItems"], 18)
        self.assertEqual(sum(len(b.selections) for b in reply.plan.blocks), 19)
