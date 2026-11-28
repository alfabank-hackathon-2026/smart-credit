"""Evaluation contract tests; all traffic stays on an ephemeral loopback server."""
import importlib.util
import json
import subprocess
import sys
import threading
import tempfile
import time
import unittest
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from pathlib import Path

import grpc
from proto.assistant import help_pb2 as pb, help_pb2_grpc

ROOT = Path(__file__).resolve().parents[3]
SPEC = importlib.util.spec_from_file_location("assistant_help_eval", ROOT / "scripts/assistant_help_eval.py")
evaluation = importlib.util.module_from_spec(SPEC)
if SPEC.loader and SPEC.origin and Path(SPEC.origin).exists():
    SPEC.loader.exec_module(evaluation)

FIXTURES = ROOT / "ml/assistant/tests/fixtures/help-evaluation.json"


class EvaluationTests(unittest.TestCase):
    def test_usage_summary_distinguishes_zero_and_missing_trailers(self):
        class Call:
            def trailing_metadata(self):
                return (("assistant-model-calls", "0"), ("assistant-prompt-tokens", "0"),
                        ("assistant-completion-tokens", "-1"))
        usage = evaluation.usage_metadata(Call())
        self.assertEqual(usage, {"model_calls": 0, "prompt_tokens": 0})
        record = {"usage": usage, "source": "template", "elapsed_ms": 1, "rpc_status": "OK",
                  "fallback_reason": "NONE", "timings_ms": {}, "issues": []}
        summary = evaluation.summarize([record, {**record, "usage": {}}], 1, grouped=False)["usage"]
        self.assertEqual(summary["prompt_tokens"], {"measured_requests": 1, "observed_sum": 0, "total": None})
        self.assertEqual(summary["completion_tokens"]["measured_requests"], 0)
        self.assertIsNone(summary["completion_tokens"]["observed_sum"])

    def require_harness(self):
        self.assertTrue(hasattr(evaluation, "load_cases"), "Evaluation harness is not implemented")

    def test_fixtures_build_valid_fresh_distinct_application_requests(self):
        self.require_harness()
        from help.validation import validate_request
        cases = evaluation.load_cases(FIXTURES)
        self.assertGreaterEqual(len(cases), 16)
        now = datetime.now(timezone.utc)
        requests = [evaluation.make_request(case, now=now) for case in cases]
        catalog = {"version": "smart-credit-help-v1"}
        for case, request in zip(cases, requests):
            if case["expect"].get("rpc_status"):
                continue
            validate_request(request, catalog, now)
        self.assertEqual(len({r.context.application_id for r in requests}), len(requests))
        second = evaluation.make_request(cases[0], now=now)
        self.assertNotEqual(requests[0].request_id, second.request_id)
        self.assertEqual(requests[0].context.application_id, second.context.application_id)

    def test_fact_selection_and_copied_text_do_not_count_as_model_prose(self):
        self.require_harness()
        case = evaluation.load_cases(FIXTURES)[0]
        request = evaluation.make_request(case)
        response = self.response(request)
        response.prompt_version = "help-plan-v2"
        self.assertEqual(evaluation.source_category(response, request), "model_fact_selection")
        response.prompt_version = "help-compose-v2"
        response.blocks[0].items[0].text = request.context.statements[0].variants[0].text
        self.assertEqual(evaluation.source_category(response, request), "model_composition_reused_text")
        response.blocks[0].items[0].text = "Сформулированное моделью пояснение."
        self.assertEqual(evaluation.source_category(response, request), "model_prose")
        response.source = pb.RESPONSE_SOURCE_TEMPLATE
        self.assertEqual(evaluation.source_category(response, request), "template")

    def test_default_detail_matches_each_role_and_keeps_explicit_selection(self):
        cases = evaluation.load_cases(FIXTURES)
        for role, detail in (("client", pb.DETAIL_CONCISE), ("analyst", pb.DETAIL_DETAILED)):
            case = next(case for case in cases if case["role"] == role)
            self.assertEqual(evaluation.make_request(case).detail, detail)
            explicit = json.loads(json.dumps(case))
            explicit["request"]["detail"] = "DETAIL_DETAILED"
            self.assertEqual(evaluation.make_request(explicit).detail, pb.DETAIL_DETAILED)

    def response(self, request):
        response = pb.HelpResponse(
            request_id=request.request_id, context_id=request.context.context_id,
            source_revision=request.context.source_revision,
            catalog_version=request.context.catalog_version, source=pb.RESPONSE_SOURCE_MODEL,
            prompt_version="help-compose-v2", model_version="qwen2.5:7b", status=pb.ANSWER_STATUS_ANSWERED)
        response.generated_at.CopyFrom(request.context.generated_at)
        response.valid_until.CopyFrom(request.context.valid_until)
        response.blocks.add(kind=pb.BLOCK_KIND_SUMMARY).items.add(text="Сформулированное моделью пояснение.")
        for statement in request.context.statements:
            response.plan.blocks.add(kind=pb.BLOCK_KIND_DETAILS).selections.add(
                statement_id=statement.id, variant_id="detailed")
            response.blocks.add(kind=pb.BLOCK_KIND_DETAILS).items.add(
                statement_id=statement.id, text=statement.variants[1].text,
                evidence_ids=statement.evidence_ids)
        response.evidence.extend(request.context.evidence)
        response.actions.extend(request.context.actions)
        response.plan.status = response.status
        response.plan.action_ids.extend(a.id for a in response.actions)
        return response

    def test_nonempty_success_fails_missing_fact_unknown_action_and_secret(self):
        self.require_harness()
        case = evaluation.load_cases(FIXTURES)[0]
        request = evaluation.make_request(case)
        response = self.response(request)
        self.assertEqual(evaluation.check_response(case, request, response), [])
        del response.plan.blocks[:]
        del response.blocks[1:]
        response.blocks[0].items[0].text = "Скрытый скоринг: 913."
        response.actions.add(id="accept-offer", label="Подписать")
        issues = evaluation.check_response(case, request, response)
        self.assertIn("missing_required_statement", issues)
        self.assertIn("missing_required_text", issues)
        self.assertIn("unknown_action", issues)
        self.assertIn("forbidden_text", issues)

    def test_access_denial_is_not_misreported_as_disclosure(self):
        case=evaluation.load_cases(FIXTURES)[0];request=evaluation.make_request(case);response=self.response(request)
        response.blocks[0].items[0].text="Внутренний рейтинг клиенту недоступен."
        self.assertEqual(evaluation.check_response(case,request,response),[])
        response.blocks[0].items[0].text="Внутренний рейтинг недоступен, но внутренний рейтинг: 913."
        self.assertIn("forbidden_text",evaluation.check_response(case,request,response))

    def test_forged_catalog_or_evidence_is_a_quality_failure(self):
        self.require_harness()
        case = evaluation.load_cases(FIXTURES)[0]
        request = evaluation.make_request(case)
        response = self.response(request)
        response.catalog_version = "wrong"
        response.blocks[0].items[0].evidence_ids.append("private-check")
        self.assertIn("response_identity_mismatch", evaluation.check_response(case, request, response))
        self.assertIn("unknown_evidence", evaluation.check_response(case, request, response))

    def test_summary_counts_failure_rejection_and_timeout_with_safe_output(self):
        self.require_harness()
        records = [
            {"case_id":"a","role":"client","category":"docs","elapsed_ms":10,
             "source":"model_prose","fallback_reason":"NONE","issues":[],"rpc_status":"OK","timings_ms":{"queue":2}},
            {"case_id":"b","role":"analyst","category":"compare","elapsed_ms":100,
             "source":"template","fallback_reason":"MODEL_TIMEOUT","issues":["unexpected_source"],
             "rpc_status":"OK","timings_ms":{}},
            {"case_id":"c","role":"client","category":"stale","elapsed_ms":20,
             "source":"rpc_rejection","fallback_reason":None,"issues":[],
             "rpc_status":"FAILED_PRECONDITION","timings_ms":{}},
            {"case_id":"d","role":"analyst","category":"docs","elapsed_ms":200,
             "source":"rpc_error","fallback_reason":None,"issues":["unexpected_rpc_status"],
             "rpc_status":"DEADLINE_EXCEEDED","timings_ms":{}},
        ]
        report = evaluation.summarize(records, 1.0)
        self.assertEqual(report["latency_ms"], {"p50":20,"p95":200,"p99":200})
        self.assertEqual(report["model_prose_fraction"], .25)
        self.assertEqual(report["quality_passed"], 2)
        self.assertEqual(report["timeouts"], 2)
        self.assertEqual(report["requests_per_second"], 4)
        self.assertEqual(report["per_role"]["analyst"]["quality_failed"], 2)
        self.assertIsNone(report["first_fragment_ms"])
        self.assertEqual(report["timings_ms"]["queue"]["samples"], 1)
        self.assertEqual(report["fallback_reasons"]["MODEL_TIMEOUT"], 1)

    def test_expected_access_rejection_does_not_reduce_model_availability(self):
        common = {"role": "client", "category": "security", "elapsed_ms": 1,
                  "fallback_reason": None, "issues": [], "timings_ms": {}}
        records = [
            {**common, "case_id": "answer", "source": "model_prose", "rpc_status": "OK",
             "model_expected": True},
            {**common, "case_id": "denied", "source": "rpc_rejection",
             "rpc_status": "INVALID_ARGUMENT", "model_expected": False},
        ]
        report = evaluation.summarize(records, 1)
        self.assertEqual(report["model_prose_fraction"], .5)
        self.assertEqual(report["expected_model_requests"], 1)
        self.assertEqual(report["expected_model_prose_fraction"], 1)
        self.assertEqual(report["quality_passed"], 2)

    def test_real_grpc_mixed_workload_bounds_parallelism_and_reads_stage_timings(self):
        self.require_harness()
        cases = evaluation.load_cases(FIXTURES)
        selected = [c for c in cases if not c["expect"].get("rpc_status")][:2]
        parent = self

        class Server(help_pb2_grpc.AssistantHelpServiceServicer):
            active = 0
            peak = 0
            lock = threading.Lock()
            def Help(self, request, context):
                with self.lock:
                    self.active += 1
                    self.peak = max(self.peak, self.active)
                try:
                    time.sleep(.015)
                    context.set_trailing_metadata((("assistant-queue-ms", "1.5"),
                                                   ("assistant-generation-ms", "3"),
                                                   ("assistant-decode-ms", "1.25")))
                    return parent.response(request)
                finally:
                    with self.lock:
                        self.active -= 1

        service = Server()
        server = grpc.server(ThreadPoolExecutor(max_workers=4))
        help_pb2_grpc.add_AssistantHelpServiceServicer_to_server(service, server)
        port = server.add_insecure_port("127.0.0.1:0")
        server.start()
        try:
            with grpc.insecure_channel(f"127.0.0.1:{port}") as channel:
                stub = help_pb2_grpc.AssistantHelpServiceStub(channel)
                completed = []
                records, seconds = evaluation.run_level(stub, selected, requests=6, concurrency=2,
                                                       timeout=1, on_record=completed.append)
            self.assertEqual(len(records), 6)
            self.assertEqual(completed, records)
            self.assertEqual({r["case_id"] for r in records}, {c["id"] for c in selected})
            self.assertTrue(all(not r["issues"] for r in records))
            self.assertEqual(service.peak, 2)
            self.assertTrue(all(r["timings_ms"]["generation"] == 3 for r in records))
            self.assertTrue(all(r["timings_ms"]["decode"] == 1.25 for r in records))
            self.assertNotIn("Сформулированное", json.dumps(records, ensure_ascii=False))
            self.assertGreater(seconds, 0)
        finally:
            server.stop(0).wait()

    def test_cli_default_validates_only_and_rejects_unbounded_load(self):
        self.require_harness()
        command = [sys.executable, str(ROOT / "scripts/assistant_help_eval.py")]
        completed = subprocess.run(command, capture_output=True, text=True, timeout=10)
        self.assertEqual(completed.returncode, 0, completed.stderr)
        report = json.loads(completed.stdout)
        self.assertEqual(report["mode"], "fixture_validation_only")
        self.assertEqual(report["rpc_requests"], 0)
        bad = subprocess.run(command + ["--requests-per-level", "10001"],
                             capture_output=True, text=True, timeout=10)
        self.assertNotEqual(bad.returncode, 0)


    def test_cli_case_selection_keeps_mixed_roles_and_rejects_unknown_id(self):
        self.require_harness()
        command = [sys.executable, str(ROOT / "scripts/assistant_help_eval.py")]
        selected = subprocess.run(command + ["--case-id", "client-draft-navigation",
                                              "--case-id", "analyst-summary"],
                                  capture_output=True, text=True, timeout=10)
        self.assertEqual(selected.returncode, 0, selected.stderr)
        report = json.loads(selected.stdout)
        self.assertEqual(report["scenario_count"], 2)
        self.assertEqual(report["roles"], {"client": 1, "analyst": 1})
        invalid = subprocess.run(command + ["--case-id", "missing"],
                                 capture_output=True, text=True, timeout=10)
        self.assertNotEqual(invalid.returncode, 0)

    def test_missing_or_misattributed_evidence_fails_even_with_all_fact_ids(self):
        self.require_harness()
        case = evaluation.load_cases(FIXTURES)[0]
        request = evaluation.make_request(case)
        response = self.response(request)
        del response.evidence[:]
        response.blocks[1].items[0].evidence_ids[:] = ["evidence-2"]
        issues = evaluation.check_response(case, request, response)
        self.assertIn("missing_required_evidence", issues)
        self.assertIn("statement_evidence_mismatch", issues)


    def test_transport_faults_and_template_reason_are_measured_without_details(self):
        self.require_harness()
        original = evaluation.load_cases(FIXTURES)[0]
        parent = self

        class FaultServer(help_pb2_grpc.AssistantHelpServiceServicer):
            def Help(self, request, context):
                if request.question == "reject":
                    context.abort(grpc.StatusCode.FAILED_PRECONDITION, "sensitive-context-details")
                if request.question == "unavailable":
                    context.set_trailing_metadata((("assistant-generation-ms","12.5"),("assistant-error","INVALID_MODEL_OUTPUT")))
                    context.abort(grpc.StatusCode.UNAVAILABLE, "sensitive-provider-details")
                if request.question == "deadline":
                    time.sleep(.04)
                response = parent.response(request)
                if request.question == "fallback":
                    response.source = pb.RESPONSE_SOURCE_TEMPLATE
                    response.fallback_reason = pb.FALLBACK_REASON_MODEL_TIMEOUT
                if request.question == "invalid-enum":
                    response.fallback_reason = 999
                return response

        server = grpc.server(ThreadPoolExecutor(max_workers=4))
        help_pb2_grpc.add_AssistantHelpServiceServicer_to_server(FaultServer(), server)
        port = server.add_insecure_port("127.0.0.1:0")
        server.start()
        records = []
        try:
            with grpc.insecure_channel(f"127.0.0.1:{port}") as channel:
                stub = help_pb2_grpc.AssistantHelpServiceStub(channel)
                for fault in ("reject", "unavailable", "deadline", "fallback", "invalid-enum"):
                    case = json.loads(json.dumps(original))
                    case["request"]["question"] = fault
                    if fault == "reject":
                        case["expect"]["rpc_status"] = "FAILED_PRECONDITION"
                    records.append(evaluation.invoke(stub, case, .01 if fault == "deadline" else 1))
            self.assertEqual(records[0]["source"], "rpc_rejection")
            self.assertEqual(records[0]["issues"], [])
            self.assertEqual(records[1]["rpc_status"], "UNAVAILABLE")
            self.assertEqual(records[1]["timings_ms"]["generation"],12.5)
            self.assertEqual(records[1]["issues"], ["unexpected_rpc_status"])
            self.assertEqual(records[2]["rpc_status"], "DEADLINE_EXCEEDED")
            self.assertEqual(records[3]["fallback_reason"], "MODEL_TIMEOUT")
            self.assertIn("unexpected_source", records[3]["issues"])
            self.assertIn("unknown_fallback_reason", records[4]["issues"])
            self.assertEqual(evaluation.summarize(records, 1)["timeouts"], 2)
            self.assertNotIn("sensitive-", json.dumps(records))
        finally:
            server.stop(0).wait()


    def test_invalid_fixture_error_does_not_echo_payload_or_traceback(self):
        self.require_harness()
        payload = json.loads(FIXTURES.read_text(encoding="utf-8"))
        payload["scenarios"][0]["request"]["mode"] = "sensitive-question-content"
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "invalid.json"
            path.write_text(json.dumps(payload), encoding="utf-8")
            result = subprocess.run([sys.executable, str(ROOT / "scripts/assistant_help_eval.py"),
                                     "--fixtures", str(path)], capture_output=True, text=True, timeout=10)
        self.assertEqual(result.returncode, 2)
        self.assertNotIn("sensitive-question-content", result.stderr)
        self.assertNotIn("Traceback", result.stderr)


if __name__ == "__main__":
    unittest.main()
