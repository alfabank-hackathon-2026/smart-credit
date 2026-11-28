"""Run synthetic RPC journeys on the assistant's two private Unix sockets."""
import json
import math
import os
import re
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from pathlib import Path
from statistics import median
from threading import Lock

import grpc
from google.protobuf.json_format import ParseDict
from proto.assistant import assistant_pb2, assistant_pb2_grpc, help_pb2, help_pb2_grpc


def duration(raw):
    parts = re.findall(r"(\d+(?:\.\d+)?)(ms|s|m|h)", raw)
    if not parts or "".join(n + unit for n, unit in parts) != raw:
        raise ValueError(f"Invalid duration: {raw}")
    return sum(float(n) * {"ms": .001, "s": 1, "m": 60, "h": 3600}[unit] for n, unit in parts)


def stages(profile, users):
    half = math.ceil(users / 2)
    profiles = {
        "smoke": [(0, 2)],
        "normal": [(duration(os.getenv("Q1_LOAD_DURATION") or "5m"), users)],
        "soak": [(1800, users)],
        "step": [(15, half), (45, half), (15, users), (105, users), (15, users*2), (105, users*2), (60, 0)],
        "spike": [(60, half), (5, users*2), (30, users*2), (5, half), (60, 0)],
    }
    return profiles[profile]


def concurrency_at(elapsed, initial, schedule):
    for seconds, target in schedule:
        if elapsed < seconds:
            return math.ceil(initial + (target-initial) * elapsed / seconds)
        elapsed -= seconds
        initial = target
    return 0


def main():
    profile = os.getenv("LOAD_PROFILE") or "smoke"
    users = int(os.getenv("K6_ACTIVE_USERS") or 10)
    pause = float(os.getenv("K6_THINK_TIME") or 1)
    timeout = duration(os.getenv("K6_GRPC_TIMEOUT") or "30s")
    mode = os.getenv("K6_ASSISTANT_MODE") or "any"
    if mode not in {"any", "model", "fallback"} or users < 2 or pause < 0 or timeout <= 0:
        raise ValueError("Invalid assistant load configuration")
    schedule = stages(profile, users)
    peak = max(n for _, n in schedule)
    total_seconds = sum(s for s, _ in schedule)
    fixtures = json.loads(Path("scenarios.json").read_text())
    decision = next(f["explanation"] for f in fixtures if "explanation" in f)
    help_fixture = json.loads(Path(__file__).with_name("help-smoke.json").read_text())
    catalog = json.loads(Path("/app/pkg/assistanthelp/catalog.json").read_text())["version"]
    lock = Lock()
    timings, outcomes = {}, Counter()
    credentials = grpc.local_channel_credentials(grpc.LocalConnectionType.UDS)
    def channel(role):
        path = os.getenv(f"ASSISTANT_{role.upper()}_SOCKET") or f"/run/smart-credit-assistant/{role}/rpc.sock"
        return grpc.secure_channel(f"unix:{path}", credentials)

    with channel("bank") as bank_channel, channel("client") as client_channel:
        bank = assistant_pb2_grpc.AssistantServiceStub(bank_channel)
        client = help_pb2_grpc.AssistantHelpServiceStub(client_channel)
        def call(name, method, request, selection=None):
            start = time.monotonic()
            response = method(request, timeout=timeout)
            if selection:
                source = "fallback" if response.model_version == "template" else "model"
                valid = bool(response.text) if source == "fallback" else (
                    response.model_version == "qwen2.5:7b" and response.WhichOneof("selection") == selection)
            else:
                source = "model" if response.source == help_pb2.RESPONSE_SOURCE_MODEL else "fallback"
                valid = response.catalog_version == catalog and response.blocks and response.source in (
                    help_pb2.RESPONSE_SOURCE_TEMPLATE, help_pb2.RESPONSE_SOURCE_MODEL)
            if not valid or mode != "any" and mode != source:
                raise ValueError(f"{name}: unexpected response or source {source}")
            with lock:
                timings.setdefault(name, []).append((time.monotonic() - start)*1000)
                outcomes[source] += 1

        start = time.monotonic()
        def run(index):
            iteration = index
            while True:
                elapsed = time.monotonic() - start
                if profile != "smoke":
                    if elapsed >= total_seconds:
                        return
                    active = concurrency_at(elapsed, users if profile in ("normal", "soak") else 0, schedule)
                    if index >= active:
                        time.sleep(.1)
                        continue
                fixture = fixtures[iteration % len(fixtures)]
                call("summary", bank.SummarizeCase, assistant_pb2.SummarizeCaseRequest(**fixture["summary"]), "focus_index")
                explanation = fixture.get("explanation") or decision
                call("decision", bank.ExplainDecision, assistant_pb2.ExplainDecisionRequest(**explanation), "style")
                request = ParseDict(help_fixture, help_pb2.HelpRequest())
                now = datetime.now(timezone.utc)
                request.context.generated_at.FromDatetime(now - timedelta(seconds=1))
                request.context.valid_until.FromDatetime(now + timedelta(seconds=59))
                request.context.catalog_version = catalog
                call("help", client.Help, request)
                if profile == "smoke":
                    return
                iteration += peak
                time.sleep(pause)
        with ThreadPoolExecutor(max_workers=peak) as pool:
            list(pool.map(run, range(peak)))
    print(json.dumps({"sources": outcomes, "routes": {name: {"n": len(ms), "p50_ms": round(median(ms), 2),
        "max_ms": round(max(ms), 2)} for name, ms in timings.items()}}))
    if not timings:
        raise RuntimeError("No assistant journeys completed")


if __name__ == "__main__":
    main()
