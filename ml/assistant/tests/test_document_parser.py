import sys
import threading
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

import grpc

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import document_parser as parser
import server
from proto.assistant import assistant_pb2


class Context:
    def __init__(self):
        self.active = True

    def time_remaining(self):
        return 45

    def is_active(self):
        return self.active

    def abort(self, code, details):
        raise RuntimeError(code, details)


class DocumentFieldsTests(unittest.TestCase):
    def test_model_spans_keep_units_and_source_positions(self):
        lines = ["Для развития бизнеса просим предоставить 845000 RUB.", "Вернём кредит за 27 месяцев."]
        reply = {"document_fields": [{"key": "amount", "line": 1, "value": "845000 RUB"},
                                     {"key": "term", "line": 2, "value": "27 месяцев"}]}
        with patch.object(server, "inference_allowed", return_value=True), patch.object(
            server, "generate_json", return_value=(reply, server.APPROVED_MODEL)
        ) as model:
            result = server.AssistantService(enabled=lambda: False).ParseDocument(assistant_pb2.ParseDocumentRequest(lines=lines), Context())
        self.assertEqual(result.model_version, server.APPROVED_MODEL)
        self.assertEqual([(f.key, f.value, f.line) for f in result.fields], [("amount", "845000", 1), ("term", "27", 2), ("currency", "RUB", 1)])
        self.assertEqual(model.call_args.args[1]["lines"], [(1, lines[0]), (2, lines[1])])

    def test_parallel_documents_preserve_an_interactive_slot(self):
        shared = threading.BoundedSemaphore(2)
        service = server.AssistantService(slots=shared, document_concurrency=2)
        entered = threading.Barrier(3)
        finish = threading.Event()

        def generate(prompt, data, schema, timeout):
            entered.wait(timeout=3)
            self.assertTrue(finish.wait(3))
            value = data["lines"][0][1].split()[-1]
            field = {"key": "amount", "line": 1, "value": value}
            return {"document_fields": [field]}, server.APPROVED_MODEL

        amounts = ["500000", "840000"]
        requests = [assistant_pb2.ParseDocumentRequest(lines=[f"Сумма кредита: {n}"]) for n in amounts]
        with patch.object(server, "inference_allowed", return_value=True), patch.object(server, "generate_json", generate), ThreadPoolExecutor(2) as workers:
            pending = [workers.submit(service.ParseDocument, request, Context()) for request in requests]
            try:
                entered.wait(timeout=3)
                self.assertTrue(shared.acquire(blocking=False))
                self.assertFalse(shared.acquire(blocking=False))
                with self.assertRaises(RuntimeError) as busy:
                    service.ParseDocument(requests[0], Context())
                self.assertEqual(busy.exception.args[0], grpc.StatusCode.RESOURCE_EXHAUSTED)
                shared.release()
            finally:
                finish.set()
            for worker, amount in zip(pending, amounts, strict=True):
                self.assertEqual([field.value for field in worker.result().fields], [amount])

    def test_document_can_wait_for_chat_and_cancel_without_consuming_a_slot(self):
        waiting = threading.Event()

        class SharedSlot(threading.BoundedSemaphore):
            def acquire(self, *args, **kwargs):
                waiting.set()
                return super().acquire(*args, **kwargs)

        shared = SharedSlot(1)
        service = server.AssistantService(slots=shared, document_concurrency=1)
        request = assistant_pb2.ParseDocumentRequest(lines=["Оригинал"])
        reply = {"document_fields": []}, server.APPROVED_MODEL
        with patch.object(server, "inference_allowed", return_value=True), patch.object(server, "generate_json", return_value=reply) as model, ThreadPoolExecutor(1) as workers:
            shared.acquire()
            waiting.clear()
            context = Context()
            pending = workers.submit(service.ParseDocument, request, context)
            self.assertTrue(waiting.wait(2))
            context.active = False
            with self.assertRaises(RuntimeError) as cancelled:
                pending.result(timeout=2)
            self.assertEqual(cancelled.exception.args[0], grpc.StatusCode.CANCELLED)
            model.assert_not_called()
            waiting.clear()
            pending = workers.submit(service.ParseDocument, request, Context())
            self.assertTrue(waiting.wait(2))
            shared.release()
            self.assertEqual(pending.result(timeout=2).model_version, server.APPROVED_MODEL)
            model.assert_called_once()

    def test_rejects_wrong_subject_units_partial_numbers_and_invented_evidence(self):
        for line, key, value in [
            ("Срок гарантии: 24 месяца.", "term", "24"),
            ("ИНН контрагента: 7707083893", "inn", "7707083893"),
            ("Сумма кредита: 1 200 000 RUB", "amount", "200"),
            ("Сумма кредита: 1,25 млн рублей", "amount", "1,25"),
            ("Чистая прибыль: -200", "profit", "200"),
            ("Цена оборудования: 450000 RUB", "amount", "450000"),
            ("Валюта: EUR", "currency", "RUB"),
            ("Пункт 618. Составлена схема зон временного хранения.", "owner", "Пункт 618"),
            ("Пункт 617. Подготовлен перечень узлов для осмотра.", "purpose", "для осмотра"),
        ]:
            with self.subTest(line=line):
                data = {"document_fields": [{"key": key, "line": 1, "value": value}]}
                self.assertEqual(parser.field_evidence(data, [line])[0], [])
        fields = [{"key": "purpose", "line": 1, "value": "OTHER"}, {"key": "purpose", "line": 2, "value": "EQUIPMENT"}]
        self.assertEqual(parser.field_evidence({"document_fields": fields}, ["Цель: OTHER", "Цель: EQUIPMENT"])[0], [])

    def test_only_accepts_completed_page_from_private_vision_model(self):
        import io
        import json
        good = {"model": server.VISION_MODEL, "done": True, "done_reason": "stop",
                "message": {"content": "Валюта: RUB\nЦель: WORKING_CAPITAL"}}
        for label, result in (("valid", good), ("wrong model", dict(good, model="other")),
                              ("truncated", dict(good, done_reason="length")),
                              ("invalid text", dict(good, message={"content": "abc\0def"}))):
            with self.subTest(label=label), patch.object(server, "urlopen", return_value=io.BytesIO(json.dumps(result).encode())) as http:
                if label == "valid":
                    self.assertEqual(server.transcribe_page(b"test", 10), good["message"]["content"])
                    request = json.loads(http.call_args.args[0].data)
                    self.assertEqual(request["model"], server.VISION_MODEL)
                    self.assertEqual(request["messages"][1]["images"], ["dGVzdA=="])
                    self.assertNotIn("images", request["messages"][0])
                else:
                    with self.assertRaises(server.ModelOutputError):
                        server.transcribe_page(b"test", 10)
