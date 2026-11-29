import json
import io
import os
import subprocess
import sys
import unittest
from unittest.mock import Mock, patch
from proto.assistant import help_pb2
from test_help import request, Context, CATALOG, NOW
from help.service import HelpService
from help.observability import response_kind, model_timings, stage, measure_request, note_repair


from model_test_support import LocalInferenceTestCase


class MeasurementTests(LocalInferenceTestCase):
    def test_only_a_model_confirmed_by_the_provider_is_attributed(self):
        import server
        from help.observability import _usage_trailers
        for observed, state in [(None, "missing"), ("another", "mismatch"), ("qwen2.5:7b", "confirmed")]:
            with self.subTest(state=state):
                payload = {"message": {"content": "{}"}}
                if observed:
                    payload["model"] = observed
                with (measure_request("client", "QUESTION"), patch.object(server, "LLM_PROVIDER", "ollama"),
                      patch.object(server, "LLM_MODEL", "qwen2.5:7b"), patch.object(server, "LLM_STREAM", False),
                      patch.object(server, "inference_allowed", return_value=True),
                      patch.object(server, "urlopen", return_value=io.BytesIO(json.dumps(payload).encode()))):
                    if state == "confirmed":
                        self.assertEqual(server.generate_json("", {}, {}, 1), ({}, observed))
                    else:
                        with self.assertRaises(server.ModelOutputError):
                            server.generate_json("", {}, {}, 1)
                    metadata = dict(_usage_trailers())
                    self.assertEqual(metadata["assistant-requested-model"], "qwen2.5:7b")
                    self.assertEqual(metadata["assistant-model-identity"], state)

    def test_repair_metrics_keep_only_bounded_outcomes_and_request_labels(self):
        with patch("help.observability._REPAIRS") as counter:
            with measure_request("client", "QUESTION"):
                note_repair("attempted")
                note_repair("succeeded")
                note_repair("private-response-text")
        self.assertEqual(counter.add.call_count, 2)
        self.assertEqual(counter.add.call_args.args,
                         (1, {"role": "client", "mode": "QUESTION", "outcome": "succeeded"}))

    def test_dispatch_and_usage_include_failed_calls_and_report_partial_coverage(self):
        import server
        from help.observability import _usage_trailers
        # Malformed generated JSON is still billable. A transport error has no measured tokens.
        first = {"message": {"content": "invalid"}, "prompt_eval_count": 10, "eval_count": 0}
        with measure_request("client", "QUESTION"), patch.object(server, "LLM_MODEL", "qwen2.5:7b"), patch.object(server, "LLM_PROVIDER", "ollama"), patch.object(server, "LLM_STREAM", False):
            with patch.object(server, "urlopen", side_effect=[io.BytesIO(json.dumps(first).encode()), OSError("unavailable")]):
                with self.assertRaises(server.ModelOutputError):
                    server.generate_json("", {}, {}, 1)
                with self.assertRaises(server.ModelUnavailable):
                    server.generate_json("", {}, {}, 1)
            metadata = dict(_usage_trailers())
        self.assertEqual(metadata["assistant-model-calls"], "2")
        self.assertEqual(metadata["assistant-prompt-token-samples"], "1")
        self.assertEqual(metadata["assistant-prompt-tokens-observed"], "10")
        self.assertEqual(metadata["assistant-completion-tokens-observed"], "0")
        self.assertNotIn("assistant-completion-tokens", metadata)

    def test_repair_accumulates_both_provider_usages_in_help_metadata(self):
        from help.observability import note_model_dispatch, note_model_usage
        provider = Mock()
        def generate(*args):
            note_model_dispatch()
            note_model_usage({"usage": {"prompt_tokens": 7, "completion_tokens": 3}})
            return {"status": "ANSWERED", "text": "", "facts": [1]}, "qwen2.5:7b"
        provider.side_effect = generate
        context = Context()
        with self.assertRaises(RuntimeError):
            HelpService(provider, CATALOG, clock=lambda:NOW, generation=True, retry_authorized=lambda req: True).Help(request(),context)
        self.assertEqual(provider.call_count, 2)
        metadata = dict(context.metadata)
        self.assertEqual(metadata["assistant-model-calls"], "2")
        self.assertEqual(metadata["assistant-prompt-tokens"], "14")
        self.assertEqual(metadata["assistant-completion-tokens"], "6")

    def test_fact_selection_and_rules_are_not_generated_prose(self):
        cases = [(help_pb2.RESPONSE_SOURCE_MODEL,"help-plan-v2","model_selection"),
                 (help_pb2.RESPONSE_SOURCE_MODEL,"help-compose-v3","model_composition_without_prose"),
                 (help_pb2.RESPONSE_SOURCE_TEMPLATE,"help-plan-v2","rules")]
        for source,version,expected in cases:
            response = help_pb2.HelpResponse(source=source,prompt_version=version,model_version="qwen2.5:7b",fallback_reason=help_pb2.FALLBACK_REASON_NONE)
            self.assertEqual(response_kind(response, request()),expected)
        response.fallback_reason=help_pb2.FALLBACK_REASON_MODEL_TIMEOUT
        self.assertEqual(response_kind(response, request()),"fallback")

    def test_timings_are_numeric_bounded_and_do_not_include_payload(self):
        with measure_request("client","QUESTION") as measured:
            model_timings({"load_duration":1_000_000_000,"eval_duration":2_000_000_000,"prompt_eval_duration":-1,"prompt":"secret"})
            self.assertEqual(measured["model_load"],1.0)
            self.assertEqual(measured["decode"],2.0)
            self.assertNotIn("prompt_eval",measured)
            self.assertNotIn("prompt",measured)
        with measure_request("client","QUESTION") as measured:
            model_timings({"eval_duration":float("nan"),"load_duration":True})
            self.assertEqual(measured,{})

    def test_real_help_has_queue_model_and_validation_trailers(self):
        context=Context()
        result=HelpService(Mock(return_value=({"i":1},"qwen2.5:7b")),CATALOG,clock=lambda:NOW).Help(request(),context)
        timings=dict(context.metadata)
        for name in ("queue","generation","validation"):
            self.assertGreaterEqual(float(timings[f"assistant-{name}-ms"]),0)
        self.assertNotIn("assistant-first-fragment-ms",timings)
        self.assertEqual(result.source,help_pb2.RESPONSE_SOURCE_MODEL)

    def test_error_keeps_incompatibility_trailer(self):
        item=request();item.context.catalog_version="wrong"
        context=Context()
        with self.assertRaises(RuntimeError):
            HelpService(Mock(),CATALOG,clock=lambda:NOW).Help(item,context)
        self.assertEqual(dict(context.metadata)["assistant-error"], "UNSUPPORTED_CATALOG_VERSION")
        self.assertEqual(dict(context.metadata)["assistant-model-calls"], "0")

    def test_rejected_prose_has_bounded_reason_without_generated_payload(self):
        provider=Mock(return_value=({"status":"ANSWERED","text":"synthetic-secret-unrelated-word","facts":[1]},"qwen2.5:7b"))
        context=Context()
        with self.assertRaises(RuntimeError):
            HelpService(provider,CATALOG,clock=lambda:NOW,generation=True).Help(request(),context)
        metadata=dict(context.metadata)
        self.assertEqual(metadata["assistant-validation-error"],"UNGROUNDED_VOCABULARY")
        self.assertNotIn("synthetic-secret",str(metadata))


class ExportedMeasurementTests(unittest.TestCase):
    def test_sdk_exports_bounded_response_labels_and_seconds_buckets(self):
        script = """
import json
from unittest.mock import Mock
from opentelemetry import metrics
from opentelemetry.sdk.metrics import MeterProvider
from opentelemetry.sdk.metrics.export import InMemoryMetricReader
reader=InMemoryMetricReader()
provider=MeterProvider(metric_readers=[reader]);metrics.set_meter_provider(provider)
from help.service import HelpService
from test_help import request,Context,CATALOG,NOW
service=HelpService(Mock(return_value=({"i":1},"qwen2.5:7b")),CATALOG,clock=lambda:NOW)
service.Help(request(),Context())
print(reader.get_metrics_data().to_json())
provider.shutdown()
"""
        result=subprocess.run([sys.executable,"-c",script],capture_output=True,text=True,timeout=10,env={**os.environ,"PYTHONPATH":os.pathsep.join(sys.path)})
        self.assertEqual(result.returncode,0,result.stderr)
        payload=json.loads(result.stdout)
        exported={metric["name"]:metric for resource in payload["resource_metrics"]
                  for scope in resource["scope_metrics"] for metric in scope["metrics"]}
        points=exported["smartcredit.assistant.responses"]["data"]["data_points"]
        self.assertEqual(sum(point["value"] for point in points),1)
        self.assertEqual(points[0]["attributes"],{"role":"client","mode":"REQUIREMENT","response.kind":"model_selection","reason":"FALLBACK_REASON_NONE"})
        histogram=exported["smartcredit.assistant.stage.duration"]
        self.assertEqual(histogram["unit"],"s")
        for point in histogram["data"]["data_points"]:
            self.assertIn(.1,point["explicit_bounds"])
            self.assertIn(60,point["explicit_bounds"])
            self.assertLessEqual(max(point["explicit_bounds"]),90)
