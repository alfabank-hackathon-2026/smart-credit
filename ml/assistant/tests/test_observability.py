import json
import os
import subprocess
import sys
import unittest
from unittest.mock import Mock, patch
from proto.assistant import help_pb2
from test_help import request, Context, CATALOG, NOW
from help.service import HelpService
from help.observability import response_kind, model_timings, stage, measure_request, note_repair


class MeasurementTests(unittest.TestCase):
    def test_repair_metrics_keep_only_bounded_outcomes_and_request_labels(self):
        with patch("help.observability._REPAIRS") as counter:
            with measure_request("client", "QUESTION"):
                note_repair("attempted")
                note_repair("succeeded")
                note_repair("private-response-text")
        self.assertEqual(counter.add.call_count, 2)
        self.assertEqual(counter.add.call_args.args,
                         (1, {"role": "client", "mode": "QUESTION", "outcome": "succeeded"}))

    def test_fact_selection_and_rules_are_not_generated_prose(self):
        cases = [(help_pb2.RESPONSE_SOURCE_MODEL,"help-plan-v1","model_selection"),
                 (help_pb2.RESPONSE_SOURCE_MODEL,"help-compose-v1","model_prose"),
                 (help_pb2.RESPONSE_SOURCE_TEMPLATE,"help-plan-v1","rules")]
        for source,version,expected in cases:
            response = help_pb2.HelpResponse(source=source,prompt_version=version,model_version="qwen",fallback_reason=help_pb2.FALLBACK_REASON_NONE)
            self.assertEqual(response_kind(response),expected)
        response.fallback_reason=help_pb2.FALLBACK_REASON_MODEL_TIMEOUT
        self.assertEqual(response_kind(response),"fallback")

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
        result=HelpService(Mock(return_value=({"i":1},"qwen")),CATALOG,clock=lambda:NOW).Help(request(),context)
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
        self.assertEqual(context.metadata,(("assistant-error","UNSUPPORTED_CATALOG_VERSION"),))

    def test_rejected_prose_has_bounded_reason_without_generated_payload(self):
        provider=Mock(return_value=({"status":"ANSWERED","text":"synthetic-secret-unrelated-word","facts":[1]},"qwen"))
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
service=HelpService(Mock(return_value=({"i":1},"qwen")),CATALOG,clock=lambda:NOW)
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
