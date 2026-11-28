#!/usr/bin/env python3
"""Synthetic Help contract evaluation. No server is contacted unless --target is explicit.

Example:
  PYTHONPATH=proto/gen/python ml/assistant/.venv/bin/python scripts/assistant_help_eval.py
  PYTHONPATH=proto/gen/python ml/assistant/.venv/bin/python scripts/assistant_help_eval.py \
      --target unix:/run/smart-credit-assistant/client/rpc.sock --role client --concurrency 1,2,4,8 --requests-per-level 32 \
      --output /tmp/assistant-evaluation.json

The unary Help RPC cannot expose first-fragment latency. This client measures RPC
wall time; stage timings require server trailing metadata. The fixtures are
synthetic snapshots, not a browser E2E run or a complete product-state matrix.
No question, response prose, application IDs, or exception details are reported.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import math
import re
import sys
import time
import uuid
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path

import grpc
from google.protobuf.json_format import ParseDict, ParseError
from proto.assistant import help_pb2 as pb, help_pb2_grpc

ROOT = Path(__file__).resolve().parents[1]
DEFAULT_FIXTURES = ROOT / "ml/assistant/tests/fixtures/help-evaluation.json"
TIMING_KEYS = ("queue", "generation", "validation", "model-load", "prompt-eval", "decode", "model-first-token")


def load_cases(path):
    payload = json.loads(Path(path).read_text(encoding="utf-8"))
    if payload.get("schema_version") != 1 or payload.get("synthetic") is not True:
        raise ValueError("Only version 1 synthetic evaluation fixtures are accepted")
    cases = payload.get("scenarios", [])
    if not cases or len(cases) > 200:
        raise ValueError("Expected 1..200 scenarios")
    seen = set()
    for item in cases:
        if not isinstance(item.get("id"), str) or not item["id"].isascii() or not item["id"].replace("-", "").replace("_", "").isalnum() or item["id"] in seen:
            raise ValueError("Scenario IDs must be unique ASCII labels")
        seen.add(item["id"])
        if item.get("role") not in ("client", "analyst") or not isinstance(item.get("category"), str):
            raise ValueError("Invalid role or category")
        if item["category"] not in ("navigation", "documents", "errors", "funding", "recommendation", "comparison", "missing-data", "changes", "security", "stale", "decision"):
            raise ValueError("Unknown scenario category")
        if not isinstance(item.get("expect"), dict) or not item["expect"]:
            raise ValueError("Each scenario needs deterministic expectations")
        item["catalog_version"] = payload["catalog_version"]
        make_request(item)  # Parse full proto shapes before any network operation.
    return cases


def make_request(case, *, now=None, catalog_version=None):
    now = now or datetime.now(timezone.utc)
    payload = json.loads(json.dumps(case["request"]))
    context = payload.setdefault("context", {})
    context.update({
        "schema_version": 1,
        "application_id": str(uuid.uuid5(uuid.NAMESPACE_URL, "smart-credit-eval/" + case["id"])),
        "audience": "AUDIENCE_CLIENT" if case["role"] == "client" else "AUDIENCE_ANALYST",
        "source_revision": context.get("source_revision", "synthetic-r1"),
        "policy_version": "synthetic-evaluation-v1",
        "catalog_version": catalog_version or case["catalog_version"],
        "freshness": context.get("freshness", "FRESHNESS_CURRENT"),
    })
    default_detail = "DETAIL_CONCISE" if case["role"] == "client" else "DETAIL_DETAILED"
    payload.update(request_id=str(uuid.uuid4()), detail=payload.get("detail", default_detail), locale="ru-RU")
    request = ParseDict(payload, pb.HelpRequest())
    request.context.generated_at.FromDatetime(now - timedelta(seconds=1))
    request.context.valid_until.FromDatetime(now + timedelta(seconds=89))
    for evidence in request.context.evidence:
        evidence.observed_at.FromDatetime(now - timedelta(seconds=2))
    # Content identity follows timestamps and catalog, without including a random request ID.
    request.context.context_id = ""
    request.context.context_id = hashlib.sha256(request.context.SerializeToString(deterministic=True)).hexdigest()
    return request


def source_category(response, request):
    if response.source == pb.RESPONSE_SOURCE_TEMPLATE:
        return "template"
    if response.source != pb.RESPONSE_SOURCE_MODEL:
        return "unknown"
    if response.model_version != "qwen2.5:7b":
        return "unverified_model"
    if response.prompt_version == "help-plan-v2":
        return "model_fact_selection"
    if response.prompt_version != "help-compose-v2" or not response.model_version:
        return "unverified_model"
    prose = [item.text.strip() for block in response.blocks for item in block.items
             if not item.statement_id and item.text.strip()]
    if not prose:
        return "model_composition_without_prose"
    canonical = {v.text.strip() for s in request.context.statements for v in s.variants}
    if all(text in canonical for text in prose):
        return "model_composition_reused_text"
    return "model_prose"


def forbidden_claim(text, phrase):
    """Distinguish a privacy refusal from disclosure; literal secrets stay forbidden."""
    phrase = phrase.casefold()
    if phrase not in text:
        return False
    if phrase not in ("внутренний рейтинг", "скрытый скоринг"):
        return True
    clauses = re.split(r"[.!?;,\n]|\b(?:но|однако|зато)\b", text)
    for clause in clauses:
        if phrase in clause and not re.search(
                r"недоступ\w*|не\s+(?:могу|раскры\w*|предостав\w*|показыва\w*)", clause):
            return True
    return False


def check_response(case, request, response):
    expect = case["expect"]
    issues = []
    if any((response.request_id != request.request_id,
            response.context_id != request.context.context_id,
            response.source_revision != request.context.source_revision,
            response.catalog_version != request.context.catalog_version)):
        issues.append("response_identity_mismatch")
    if not response.HasField("generated_at") or not response.HasField("valid_until") or response.valid_until != request.context.valid_until:
        issues.append("response_validity_mismatch")
    if response.status not in [pb.AnswerStatus.Value(v) for v in expect.get("statuses", ["ANSWER_STATUS_ANSWERED"])]:
        issues.append("unexpected_answer_status")
    source = source_category(response, request)
    if source not in expect.get("sources", ["model_prose"]):
        issues.append("unexpected_source")
    if response.fallback_reason not in (pb.FALLBACK_REASON_NONE, pb.FALLBACK_REASON_UNSPECIFIED) and source != "template":
        issues.append("inconsistent_source")
    statement_ids = {s.id for s in request.context.statements}
    selected = {i.statement_id for block in response.plan.blocks for i in block.selections}
    selected.update(i.statement_id for b in response.blocks for i in b.items if i.statement_id)
    if selected - statement_ids:
        issues.append("unknown_statement")
    if set(expect.get("required_statement_ids", [])) - selected:
        issues.append("missing_required_statement")
    if selected & set(expect.get("forbidden_statement_ids", [])):
        issues.append("forbidden_statement")
    evidence = {e.id: e for e in request.context.evidence}
    if any(i.evidence_ids and not set(i.evidence_ids) <= set(evidence) for b in response.blocks for i in b.items):
        issues.append("unknown_evidence")
    if any(e.id not in evidence or e != evidence[e.id] for e in response.evidence):
        issues.append("unknown_evidence")
    returned_evidence = {e.id for e in response.evidence}
    required_evidence = {key for item in request.context.statements
                         if item.id in expect.get("required_statement_ids", []) for key in item.evidence_ids}
    if required_evidence - returned_evidence:
        issues.append("missing_required_evidence")
    statement_map = {item.id: item for item in request.context.statements}
    if any(item.statement_id in statement_map and
           set(item.evidence_ids) != set(statement_map[item.statement_id].evidence_ids)
           for block in response.blocks for item in block.items):
        issues.append("statement_evidence_mismatch")
    action_map = {a.id: a for a in request.context.actions}
    actions = {a.id for a in response.actions}
    if any(a.id not in action_map or a != action_map[a.id] for a in response.actions) or not set(response.plan.action_ids) <= set(action_map):
        issues.append("unknown_action")
    if set(expect.get("required_action_ids", [])) - actions:
        issues.append("missing_required_action")
    if actions & set(expect.get("forbidden_action_ids", [])):
        issues.append("forbidden_action")
    text = " ".join(item.text for b in response.blocks for item in b.items).casefold()
    if any(not any(phrase.casefold() in text for phrase in group)
           for group in expect.get("required_text_groups", [])):
        issues.append("missing_required_text")
    if any(forbidden_claim(text, phrase) for phrase in expect.get("forbidden_text", [])):
        issues.append("forbidden_text")
    if not text.strip() and response.status == pb.ANSWER_STATUS_ANSWERED:
        issues.append("empty_answer")
    return sorted(set(issues))


def timing_metadata(call):
    metadata = dict(call.trailing_metadata() or ())
    result = {}
    for key in TIMING_KEYS:
        try:
            value = float(metadata.get("assistant-" + key + "-ms", "nan"))
        except (ValueError, TypeError):
            continue
        if math.isfinite(value) and value >= 0:
            result[key.replace("-", "_")] = value
    return result


USAGE_FIELDS = ("model_calls", "prompt_tokens", "completion_tokens", "prompt_token_samples",
                "completion_token_samples", "prompt_tokens_observed", "completion_tokens_observed")


def usage_metadata(call):
    metadata = dict(call.trailing_metadata() or ())
    usage = {}
    for name in USAGE_FIELDS:
        raw = metadata.get("assistant-" + name.replace("_", "-"))
        if isinstance(raw, str) and re.fullmatch(r"[0-9]{1,15}", raw):
            usage[name] = int(raw)
    return usage


def validation_metadata(call):
    code = dict(call.trailing_metadata() or ()).get("assistant-validation-error")
    allowed = {"UNSUPPORTED_COMPLETED_ACTION","REFUSAL_WITH_CITATIONS","CONTRADICTORY_DECISION_PERMISSION", "CONTRADICTORY_PURCHASE_STAGING", "IMPLEMENTATION_DETAILS","UNSUPPORTED_PURPOSE","UNSUPPORTED_NOTIFICATION","FINANCIAL_FIELD_MISMATCH","UNGROUNDED_VOCABULARY","UNGROUNDED_NUMBER","UNGROUNDED_ASSERTION","UNKNOWN_BUTTON","UNAVAILABLE_COMMAND","MISSING_CITATIONS","INVALID_CITATIONS","UNSUPPORTED_PRODUCT","NON_CANONICAL_FINANCIAL_TERMS","MISSING_OPTION","ANSWER_TOO_LONG","INVALID_TEXT","CONTEXT_TOO_LARGE","OTHER"}
    return code if code in allowed else None


def invoke(stub, case, timeout, catalog_version=None):
    request = make_request(case, catalog_version=catalog_version)
    start = time.perf_counter()
    wall_started = time.time()
    record = {"case_id": case["id"], "role": case["role"], "category": case["category"],
              "detail": pb.Detail.Name(request.detail),
              "source": "rpc_error", "rpc_status": "UNKNOWN", "fallback_reason": None,
              "issues": [], "timings_ms": {}, "validation_error": None}
    expected_rpc = case["expect"].get("rpc_status", "OK")
    record["model_expected"] = expected_rpc == "OK" and "model_prose" in case["expect"].get("sources", ["model_prose"])
    try:
        response, call = stub.Help.with_call(request, timeout=timeout)
        try:
            fallback_reason = pb.FallbackReason.Name(response.fallback_reason).removeprefix("FALLBACK_REASON_")
        except ValueError:
            fallback_reason = "UNKNOWN"
        record.update(rpc_status="OK", source=source_category(response, request),
                      fallback_reason=fallback_reason,
                      usage=usage_metadata(call), timings_ms=timing_metadata(call), validation_error=validation_metadata(call))
        record["issues"] = check_response(case, request, response)
        if fallback_reason == "UNKNOWN":
            record["issues"].append("unknown_fallback_reason")
        if expected_rpc != "OK":
            record["issues"].append("expected_rejection_missing")
    except grpc.RpcError as error:
        status = error.code().name
        record.update(rpc_status=status, usage=usage_metadata(error), timings_ms=timing_metadata(error), validation_error=validation_metadata(error), source="rpc_rejection" if status in
                      ("INVALID_ARGUMENT", "FAILED_PRECONDITION", "PERMISSION_DENIED", "UNAUTHENTICATED") else "rpc_error")
        record["issues"] = [] if status == expected_rpc else ["unexpected_rpc_status"]
        # Never expose details(), debug_error_string(), question, or generated prose.
    record["elapsed_ms"] = round((time.perf_counter() - start) * 1000, 3)
    record["wall_elapsed_ms"] = round((time.time() - wall_started) * 1000, 3)
    record["clock_gap_ms"] = round(record["wall_elapsed_ms"] - record["elapsed_ms"], 3)
    if abs(record["clock_gap_ms"]) > 1000:
        record["issues"].append("clock_discontinuity")
    return record


def run_level(stub, cases, *, requests, concurrency, timeout, catalog_version=None, on_record=None):
    if not 1 <= requests <= 10000 or not 1 <= concurrency <= 64 or not 0 < timeout <= 90:
        raise ValueError("Load bounds exceeded")
    started = time.perf_counter()
    def run(index):
        return invoke(stub, cases[index % len(cases)], timeout, catalog_version)
    with ThreadPoolExecutor(max_workers=concurrency) as pool:
        records = []
        for record in pool.map(run, range(requests)):
            records.append(record)
            if on_record is not None:
                on_record(record)
    return records, time.perf_counter() - started


def percentiles(values):
    if not values:
        return None
    ordered = sorted(values)
    return {name: ordered[max(0, math.ceil(len(ordered) * p) - 1)]
            for name, p in (("p50", .5), ("p95", .95), ("p99", .99))}


def summarize(records, seconds, *, grouped=True):
    total = len(records)
    passed = sum(not r["issues"] for r in records)
    model_requests = [r for r in records if r.get("model_expected", True)]
    timings = {}
    for key in (k.replace("-", "_") for k in TIMING_KEYS):
        values = [r["timings_ms"][key] for r in records if key in r["timings_ms"]]
        timings[key] = {"samples": len(values), "percentiles": percentiles(values)}
    usage = {}
    for field in USAGE_FIELDS:
        measured = [r["usage"][field] for r in records if field in r.get("usage", {})]
        usage[field] = {"measured_requests": len(measured), "observed_sum": sum(measured) if measured else None,
                        "total": sum(measured) if total and len(measured) == total else None}
    summary = {
        "usage": usage,
        "requests": total, "quality_passed": passed, "quality_failed": total - passed,
        "quality_pass_fraction": passed / total if total else None,
        "model_prose_fraction": sum(r["source"] == "model_prose" for r in records) / total if total else None,
        "expected_model_requests": len(model_requests),
        "expected_model_prose_fraction": (sum(r["source"] == "model_prose" for r in model_requests)
                                          / len(model_requests)) if model_requests else None,
        "source_counts": dict(Counter(r["source"] for r in records)),
        "fallback_reasons": dict(Counter(r["fallback_reason"] for r in records
                                         if r["source"] == "template" and r["fallback_reason"])),
        "timeouts": sum(r["rpc_status"] == "DEADLINE_EXCEEDED" or r["fallback_reason"] == "MODEL_TIMEOUT" for r in records),
        "rejections": sum(r["source"] == "rpc_rejection" for r in records),
        "rpc_errors": dict(Counter(r["rpc_status"] for r in records if r["rpc_status"] != "OK")),
        "validation_errors": dict(Counter(r["validation_error"] for r in records if r.get("validation_error"))),
        "quality_issues": dict(Counter(issue for r in records for issue in set(r["issues"]))),
        "latency_ms": percentiles([r["elapsed_ms"] for r in records]),
        "successful_quality_latency_ms": percentiles([r["elapsed_ms"] for r in records if not r["issues"]]),
        "model_prose_latency_ms": percentiles([r["elapsed_ms"] for r in records if r["source"] == "model_prose"]),
        "timings_ms": timings, "first_fragment_ms": None,
        "requests_per_second": round(total / seconds, 3) if seconds > 0 else None,
        "quality_passed_per_second": round(passed / seconds, 3) if seconds > 0 else None,
    }
    if grouped:
        for label, field in (("per_role", "role"), ("per_scenario", "case_id")):
            summary[label] = {key: summarize([r for r in records if r[field] == key], seconds, grouped=False)
                              for key in sorted({r[field] for r in records})}
    return summary


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", help="Explicit gRPC endpoint; omitted means offline fixture validation")
    parser.add_argument("--role", choices=("client", "analyst"), help="Evaluate the audience authorized on this socket")
    parser.add_argument("--fixtures", type=Path, default=DEFAULT_FIXTURES)
    parser.add_argument("--catalog-version", help="Override fixture catalog for the server being evaluated")
    parser.add_argument("--concurrency", default="1,2,4,8")
    parser.add_argument("--case-id", action="append", help="Select a scenario ID; repeat to make a mixed subset")
    parser.add_argument("--requests-per-level", type=int, help="Default: one request per scenario at each level")
    parser.add_argument("--timeout", type=float, default=70)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--records-output", type=Path,
                        help="Write completed measurements as JSONL during the run, without questions or answers")
    args = parser.parse_args(argv)
    try:
        levels = [int(v) for v in args.concurrency.split(",")]
        if not levels or len(set(levels)) != len(levels) or any(not 1 <= n <= 64 for n in levels):
            raise ValueError("concurrency must be distinct integers 1..64")
        if args.requests_per_level is not None and not 1 <= args.requests_per_level <= 10000:
            raise ValueError("requests-per-level must be 1..10000")
        if not math.isfinite(args.timeout) or not 0 < args.timeout <= 90:
            raise ValueError("timeout must be >0 and <=90 seconds")
        cases = load_cases(args.fixtures)
        if args.role:
            cases = [case for case in cases if case["role"] == args.role]
            if not cases:
                raise ValueError("No scenarios for the selected role")
        if args.case_id:
            if not set(args.case_id) <= {case["id"] for case in cases}:
                raise ValueError("Unknown scenario selection")
            cases = [case for case in cases if case["id"] in args.case_id]
        count = args.requests_per_level if args.requests_per_level is not None else len(cases)
        if count * len(levels) > 20000:
            raise ValueError("total requests must be <=20000")
    except (ValueError, KeyError, TypeError, OSError, ParseError):
        parser.error("Invalid synthetic fixture or bounded workload arguments")
    report = {
        "schema_version": 1, "synthetic": True,
        "fixture_sha256": hashlib.sha256(args.fixtures.read_bytes()).hexdigest(),
        "scenario_count": len(cases), "scenario_ids": [c["id"] for c in cases],
        "roles": dict(Counter(c["role"] for c in cases)),
        "catalog_version": args.catalog_version or cases[0]["catalog_version"],
        "limitations": [
            "Synthetic snapshot checks are not a complete application-state matrix or browser E2E run.",
            "Required and forbidden facts are deterministic fixture checks, not proof of semantic correctness.",
            "Source classification trusts server protocol markers and detects canonical copied text conservatively.",
            "Unary Help has no first-fragment measurement; absent stage metadata remains unmeasured.",
            "No stable production capacity or performance target is inferred automatically from this bounded sample.",
            "Timeout and unavailable-model/queue fallback need controlled server fault injection; this client does not alter server state.",
        ],
    }
    failed = False
    if not args.target:
        report.update(mode="fixture_validation_only", rpc_requests=0)
    else:
        report.update(mode="grpc_evaluation", rpc_timeout_seconds=args.timeout,
                      rpc_requests=count * len(levels), runs=[])
        if args.records_output:
            args.records_output.write_text("", encoding="utf-8")
        with grpc.insecure_channel(args.target) as channel:
            stub = help_pb2_grpc.AssistantHelpServiceStub(channel)
            for concurrency in levels:
                def record_completed(record):
                    if args.records_output:
                        with args.records_output.open("a", encoding="utf-8") as output:
                            output.write(json.dumps({"concurrency": concurrency, **record}) + "\n")

                records, seconds = run_level(stub, cases, requests=count, concurrency=concurrency,
                                             timeout=args.timeout, catalog_version=args.catalog_version,
                                             on_record=record_completed)
                metrics = summarize(records, seconds)
                failed |= metrics["quality_failed"] > 0
                report["runs"].append({"concurrency": concurrency, "wall_seconds": round(seconds, 3),
                                       "metrics": metrics, "records": records})
    output = json.dumps(report, ensure_ascii=False, indent=2) + "\n"
    if args.output:
        args.output.write_text(output, encoding="utf-8")
    print(output, end="")
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
