"""Verify a synthetic application and its telemetry on the local demo stack."""

import argparse
import base64
import json
import os
import time
import uuid
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

PRODUCT = "10000000-0000-4000-8000-000000000021"
ROOT = Path(__file__).resolve().parents[1]


def request(url, method="GET", body=None, headers=None, expected=(200,)):
    if body is not None:
        body = json.dumps(body).encode()
        headers = {"Content-Type": "application/json", **(headers or {})}
    try:
        result = urlopen(
            Request(url, data=body, headers=headers or {}, method=method), timeout=30
        )
    except HTTPError as error:
        result = error
    with result:
        if result.status not in expected:
            raise RuntimeError(
                f"{method} {url}: HTTP {result.status}, expected {expected}"
            )
        return json.load(result) if result.status != 404 else None


def wait_for(check, label, timeout=75):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            if check():
                return
        except TimeoutError:
            pass
        time.sleep(1)
    raise AssertionError(f"Did not observe {label} within {timeout}s")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--api", default="http://127.0.0.1:8000")
    parser.add_argument("--backoffice-api", default="http://127.0.0.1:8001")
    parser.add_argument("--jaeger", default="http://127.0.0.1:16686")
    parser.add_argument("--prometheus", default="http://127.0.0.1:9090")
    parser.add_argument("--grafana", default="http://127.0.0.1:3001")
    parser.add_argument(
        "--business-only",
        action="store_true",
        help="Only verify application processing",
    )
    args = parser.parse_args()

    def api(path, **kwargs):
        base = args.backoffice_api if path.startswith("/backoffice/") else args.api
        return request(base + "/api" + path, **kwargs)

    def authenticate(role):
        password = os.environ.get(f"AUTH_DEV_{role.upper()}_PASSWORD", f"demo-{role}")
        response = api(
            "/auth/login",
            method="POST",
            body={
                "email": f"{role}@smart-credit.test",
                "password": password,
            },
        )
        return {"Authorization": "Bearer " + response["access_token"]}

    client = authenticate("client")
    analyst = authenticate("analyst")
    profile = json.loads(
        (ROOT / "seed/profile-requirements/company-llc-usn.json").read_text()
    )
    profile["inn"] = "7707083893"
    company = api("/client/company", headers=client, expected=(200, 404))
    profile_headers = (
        {**client, "If-Match": f'"{company["version"]}"'} if company else client
    )
    api("/client/company", method="PUT", body=profile, headers=profile_headers)
    wait_for(
        lambda: any(
            item["id"] == PRODUCT
            for item in api("/client/products", headers=client)["items"]
        ),
        "profile product in the Kafka projection",
    )
    draft = api(
        "/client/applications",
        method="POST",
        body={"product_id": PRODUCT},
        headers={**client, "Idempotency-Key": str(uuid.uuid4())},
        expected=(201,),
    )
    app_id = draft["id"]
    api(
        f"/client/applications/{app_id}",
        method="PATCH",
        body={
            "amount": {"amount_kopecks": 100000000, "currency": "RUB"},
            "term_months": 12,
            "purpose": "WORKING_CAPITAL",
        },
        headers={
            **client,
            "If-Match": f'"{draft["version"]}"',
            "Content-Type": "application/merge-patch+json",
        },
    )
    trace_id = uuid.uuid4().hex
    api(
        f"/client/applications/{app_id}/submit",
        method="POST",
        body={},
        headers={
            **client,
            "Idempotency-Key": str(uuid.uuid4()),
            "traceparent": f"00-{trace_id}-{uuid.uuid4().hex[:16]}-01",
        },
    )
    wait_for(
        lambda: api(
            f"/backoffice/applications/{app_id}", headers=analyst, expected=(200, 404)
        ),
        "bank case",
    )
    if args.business_only:
        print(f"Application {app_id} reached the bank")
        return

    def trace_has_hops():
        result = request(f"{args.jaeger}/api/traces/{trace_id}", expected=(200, 404))
        if not result or not result.get("data"):
            return False
        trace = result["data"][0]
        operations = {span["operationName"] for span in trace["spans"]}
        if any(app_id in name for name in operations):
            raise AssertionError(
                "An HTTP span contains the application identifier in its name"
            )
        return (
            {"client.events publish", "client.events process"} <= operations
            and any(name.startswith("postgresql ") for name in operations)
            and any(
                name.startswith("POST /client/applications/")
                and name.endswith("/submit")
                for name in operations
            )
        )

    wait_for(trace_has_hops, "HTTP → PostgreSQL → outbox/Kafka → bank trace")
    query = urlencode(
        {
            "query": 'http_server_requests_total{service_name="client-service",http_route=~".*/submit"}'
        }
    )
    wait_for(
        lambda: request(f"{args.prometheus}/api/v1/query?{query}")["data"]["result"],
        "submission request metric in Prometheus",
    )

    grafana_user = os.environ.get("OBS_GRAFANA_USER", "admin")
    grafana_password = os.environ.get("OBS_GRAFANA_PASSWORD", "admin")
    credentials = base64.b64encode(
        f"{grafana_user}:{grafana_password}".encode()
    ).decode()
    loki_query = urlencode(
        {
            "query": f'{{service_name="client-service"}} | trace_id = "{trace_id}"',
            "start": str(time.time_ns() - 300_000_000_000),
            "limit": 20,
        }
    )
    logs = "/api/datasources/proxy/uid/smart-credit-loki/loki/api/v1/query_range"
    wait_for(
        lambda: request(
            f"{args.grafana}{logs}?{loki_query}",
            headers={"Authorization": "Basic " + credentials},
        )["data"]["result"],
        "Loki logs matching the trace ID through Grafana",
    )
    print(
        f"Application {app_id}, trace {trace_id}: Jaeger, Prometheus and Grafana/Loki verified"
    )


if __name__ == "__main__":
    main()
