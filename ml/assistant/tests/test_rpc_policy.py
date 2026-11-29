import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from io import BytesIO
from unittest.mock import Mock, patch

import grpc

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import server
from proto.assistant import assistant_pb2, assistant_pb2_grpc, help_pb2, help_pb2_grpc
from readiness import check_ready
from help.routes import GENERATION_ROUTES, configured_routes
from help.service import HelpService
from test_help import CATALOG, NOW, Context, request


from model_test_support import LocalInferenceTestCase


class ProviderPolicyTests(LocalInferenceTestCase):
    def test_origins_and_model_are_pinned_before_any_dispatch(self):
        with patch.object(server, "ALLOWED_ORIGIN", "http://127.0.0.1:11434"), patch.object(server, "urlopen") as fetch:
            for origin in ("https://example.test", "http://localhost:11434", "http://127.0.0.1:11435"):
                with patch.object(server, "LLM_BASE_URL", origin):
                    self.assertFalse(server.warm_model())
                    self.assertFalse(server.is_model_loaded())
                    with self.assertRaises(server.ModelUnavailable):
                        server.generate_json("Style", {}, server.STYLE_FORMAT, 1)
            fetch.assert_not_called()

    def test_local_response_requires_one_copy_of_each_field_and_approved_model(self):
        for label, content in (("another", '{"style":"neutral"}'), (server.APPROVED_MODEL, '{"style":"neutral","style":"neutral"}')):
            raw = json.dumps({"model": label, "message": {"content": content}}).encode()
            with patch.object(server, "urlopen", return_value=BytesIO(raw)), self.assertRaises(server.ModelOutputError):
                server.generate_json("Style", {}, server.STYLE_FORMAT, 1)

    def test_decision_style_has_exact_schema_and_is_limited_by_outcome(self):
        for outcome, fields in (("APPROVE", {"style":"empathetic"}), ("REJECT", {"style":"empathetic", "extra":True})):
            with patch.object(server, "generate_json", return_value=(fields, server.APPROVED_MODEL)):
                reply = server.AssistantService().ExplainDecision(assistant_pb2.ExplainDecisionRequest(outcome=outcome), Context())
                self.assertIsNone(reply.WhichOneof("selection"))
                self.assertEqual(reply.model_version, "template")

    def test_provider_declines_all_http_redirects(self):
        self.assertIsNone(server.NoRedirect().redirect_request(None, None, 307, "", {}, ""))


class GenerationRoutesTests(unittest.TestCase):
    def test_allowlist_fails_closed_on_unknown_or_empty_names(self):
        self.assertEqual(configured_routes(None), GENERATION_ROUTES)
        self.assertEqual(configured_routes("guide, summary"), {"guide", "summary"})
        for value in ("", " ", "guide,", "unknown", "guide,unknown"):
            self.assertFalse(configured_routes(value))

    def test_help_checks_its_final_route_before_provider_dispatch(self):
        for composing in (True, False):
            for financial in (False, True):
                item = request()
                if financial:
                    item.context.evidence[0].kind = help_pb2.EVIDENCE_KIND_FINANCIAL
                expected = ("finance-" if financial else "") + ("compose" if composing else "selector")
                for allowed in (GENERATION_ROUTES - {expected}, {expected}):
                    with self.subTest(expected=expected, allowed=allowed):
                        provider = Mock(side_effect=TimeoutError)
                        result = HelpService(provider, CATALOG, clock=lambda: NOW, generation=composing,
                                             routes=allowed).Help(item, Context())
                        self.assertEqual(provider.call_count, int(expected in allowed))
                        self.assertEqual(result.fallback_reason, help_pb2.FALLBACK_REASON_MODEL_TIMEOUT
                                         if expected in allowed else help_pb2.FALLBACK_REASON_NONE)

    def test_structured_financial_help_uses_selector_permission(self):
        item = request(help_pb2.HELP_MODE_ASSESSMENT)
        for statement in item.context.statements:
            statement.topic = help_pb2.STATEMENT_TOPIC_AFFORDABILITY
        for allowed, calls in (({"finance-compose"}, 0), ({"finance-selector"}, 1)):
            with self.subTest(allowed=allowed):
                provider = Mock(side_effect=TimeoutError)
                HelpService(provider, CATALOG, clock=lambda: NOW, generation=True, routes=allowed).Help(item, Context())
                self.assertEqual(provider.call_count, calls)
                if calls:
                    self.assertEqual(set(provider.call_args.args[2]["properties"]), {"i"})

    def test_guide_and_legacy_routes_enable_independently(self):
        draft = help_pb2.GuideRequest(purchase_fragments=help_pb2.PurchaseFragments(items=["короба"]))
        for allowed in ("guide", "summary", "style"):
            with self.subTest(allowed=allowed):
                routes = {allowed}
                provider = Mock(return_value=({"m1": "ITEM"}, server.APPROVED_MODEL))
                HelpService(provider, CATALOG, routes=routes).Guide(draft, Context())
                self.assertEqual(provider.call_count, int(allowed == "guide"))
                legacy = server.AssistantService(routes=routes)
                with patch.object(server, "generate_json", return_value=({"i": 1}, server.APPROVED_MODEL)) as select:
                    legacy.SummarizeCase(assistant_pb2.SummarizeCaseRequest(focus_candidates=["Этап"]), Context())
                    self.assertEqual(select.call_count, int(allowed == "summary"))
                with patch.object(server, "generate_json", return_value=({"style": "neutral"}, server.APPROVED_MODEL)) as style:
                    legacy.ExplainDecision(assistant_pb2.ExplainDecisionRequest(outcome="REJECT"), Context())
                    self.assertEqual(style.call_count, int(allowed == "style"))


class DisabledServerTests(unittest.TestCase):
    def test_private_callers_readiness_and_zero_provider_requests(self):
        self.check_disabled_server("false", ",".join(sorted(GENERATION_ROUTES)))

    def test_explicit_empty_or_unknown_routes_skip_model_readiness_and_dispatch(self):
        for value in ("", "guide,unknown"):
            with self.subTest(routes=value):
                self.check_disabled_server("true", value)

    def check_disabled_server(self, master_switch, routes):
        class Counter(BaseHTTPRequestHandler):
            def do_POST(self):
                self.server.calls += 1
                self.send_error(503)

            do_GET = do_POST

            def log_message(self, *_):
                pass

        with tempfile.TemporaryDirectory(prefix="rpc-") as temp, ThreadingHTTPServer(("127.0.0.1", 0),Counter) as inference:
            inference.calls = 0
            worker = threading.Thread(target=inference.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
            worker.start()
            bank = str(Path(temp) / "bank")
            client = str(Path(temp) / "client")
            local = f"http://127.0.0.1:{inference.server_port}"
            env = dict(os.environ, ASSISTANT_GENERATION=master_switch, ASSISTANT_GENERATION_ROUTES=routes,
                       ASSISTANT_CLIENT_GENERATION="true",
                       ASSISTANT_BANK_SOCKET=bank, ASSISTANT_CLIENT_SOCKET=client,
                       LLM_BASE_URL=local, ASSISTANT_INFERENCE_ORIGIN=local,
                       OLLAMA_MODEL=server.APPROVED_MODEL)
            child = subprocess.Popen([sys.executable, server.__file__], env=env)
            try:
                with grpc.insecure_channel("unix:" + bank) as analyst, grpc.insecure_channel("unix:" + client) as customer:
                    for channel in (analyst, customer):
                        grpc.channel_ready_future(channel).result(timeout=5)
                    self.assertTrue(check_ready("unix:" + bank))
                    self.assertTrue(check_ready("unix:" + client))
                    legacy = assistant_pb2_grpc.AssistantServiceStub(analyst)
                    self.assertEqual(legacy.SummarizeCase(assistant_pb2.SummarizeCaseRequest(focus_candidates=["Этап"])).model_version, "template")
                    self.assertEqual(legacy.ExplainDecision(assistant_pb2.ExplainDecisionRequest(outcome="REJECT")).model_version, "template")
                    guide = help_pb2_grpc.AssistantHelpServiceStub(customer)
                    draft = guide.Guide(help_pb2.GuideRequest(purchase_description="Закупка всего 5 млн ₽. Короба 500 тыс. ₽."))
                    self.assertEqual(draft.purchase.total_kopecks, 500000000)
                    example = request()
                    from datetime import datetime, timedelta, timezone
                    now = datetime.now(timezone.utc)
                    example.context.generated_at.FromDatetime(now - timedelta(seconds=1))
                    example.context.valid_until.FromDatetime(now + timedelta(seconds=50))
                    example.context.catalog_version = "smart-credit-help-v1"
                    self.assertEqual(guide.Help(example).source, help_pb2.RESPONSE_SOURCE_TEMPLATE)
                    parse = help_pb2.ParseQuestionRequest(question="Сколько мне предложили?", audience=help_pb2.AUDIENCE_CLIENT)
                    with self.assertRaises(grpc.RpcError) as unavailable:
                        guide.ParseQuestion(parse, timeout=1)
                    self.assertEqual(unavailable.exception.code(), grpc.StatusCode.UNAVAILABLE)
                    for call, message in (
                        (help_pb2_grpc.AssistantHelpServiceStub(analyst).ParseQuestion, parse),
                        (assistant_pb2_grpc.AssistantServiceStub(analyst).ReadDocumentPage, assistant_pb2.DocumentPageRequest(image=b"image")),
                        (assistant_pb2_grpc.AssistantServiceStub(analyst).ParseDocument, assistant_pb2.ParseDocumentRequest(lines=["line"])),
                        (assistant_pb2_grpc.AssistantServiceStub(customer).ExplainDecision, assistant_pb2.ExplainDecisionRequest(outcome="APPROVE")),
                        (help_pb2_grpc.AssistantHelpServiceStub(analyst).Help, example),
                        (guide.Guide, help_pb2.GuideRequest(options=help_pb2.GuideOptions())),
                    ):
                        with self.assertRaises(grpc.RpcError) as denied:
                            call(message, timeout=1)
                        self.assertEqual(denied.exception.code(), grpc.StatusCode.PERMISSION_DENIED)
                self.assertEqual(inference.calls, 0)
            finally:
                child.terminate()
                child.wait(timeout=8)
                inference.shutdown()
                worker.join(timeout=2)
