"""Real client HTTP -> Kafka -> bank HTTP servicing checks for the disposable smoke stack."""
import json
import time
import uuid
from datetime import datetime, timedelta, timezone
from urllib.request import Request, urlopen


def wait(read, predicate, description, timeout=90):
    deadline = time.monotonic() + timeout
    while True:
        value = read()
        if predicate(value):
            return value
        if time.monotonic() > deadline:
            raise AssertionError(f"timed out: {description}")
        time.sleep(.3)


def headers(version=None, key=None):
    result = {"Idempotency-Key": key or str(uuid.uuid4())}
    if version is not None:
        result["If-Match"] = f'"{version}"'
    return result


def open_loan(api, client, analyst, application_id, mode):
    app_path = f"/api/client/applications/{application_id}"
    case_path = f"/api/backoffice/applications/{application_id}"
    case = wait(lambda: api("GET", case_path, analyst),
                lambda c: c["status"] in ("MANUAL_REVIEW", "OFFER", "COUNTER_OFFER"), "bank assessment")
    if case["status"] == "MANUAL_REVIEW":
        case = api("POST", case_path + "/take", analyst, headers=headers(case["version"]))
        app = api("GET", app_path, client)
        terms = {"financing_mode": mode, "repayment_method": "DIFFERENTIATED",
                 "interest_day_count": "ACT_365_FIXED", "security_requirements": []}
        if mode == "NON_REVOLVING_LINE":
            terms["drawdown_deadline"] = (datetime.now(timezone.utc).date() + timedelta(days=30)).isoformat()
        api("POST", case_path + "/decision", analyst,
            {"outcome": "APPROVE", "comment": "Isolated client servicing smoke",
             "offer": {"product_id": app["product_id"], "amount": app["form"]["amount"],
                       "term_months": app["form"]["term_months"], "rate_bps": 1600, "credit_terms": terms}},
            headers(case["version"]))
    app = wait(lambda: api("GET", app_path, client), lambda a: "ACCEPT_OFFER" in a["allowed_actions"], "client offer")
    offer_id = app["offer"]["id"]
    accept_key = headers()
    api("POST", app_path + "/offer/accept", client, {"offer_id": offer_id}, accept_key, 202)
    api("POST", app_path + "/offer/accept", client, {"offer_id": offer_id}, accept_key, 202)
    wait(lambda: api("GET", app_path, client), lambda a: "SIGN" in a["allowed_actions"], "accepted offer")
    api("POST", app_path + "/sign", client, {"offer_id": offer_id}, headers(), 202)
    def read_loan():
        return next((item for item in api("GET", "/api/client/loans?limit=100", client)["items"]
                     if item["application_id"] == application_id), None)
    loan = wait(read_loan, lambda value: value is not None and (mode != "SINGLE" or value["total_disbursed"]["amount_kopecks"] > 0), "loan projection")
    if loan["terms"]["financing_mode"] != mode:
        raise AssertionError("bank changed the requested servicing mode")
    app = wait(lambda: api("GET", app_path, client), lambda a: a.get("loan_id") == loan["id"], "application-to-loan link")
    return loan


def command(api, client, analyst, loan_id, kind, amount):
    base = f"/api/client/loans/{loan_id}"
    loan = api("GET", base, client)
    resource = "tranche-requests" if kind == "TRANCHE" else "repayments"
    body = {"amount": {"currency": "RUB", "amount_kopecks": amount}}
    if kind != "TRANCHE":
        body["kind"] = kind
    command_headers = headers(loan["version"])
    request = api("POST", base + "/" + resource, client, body, command_headers, 202)
    replay = api("POST", base + "/" + resource, client, body, command_headers, 202)
    if request != replay or request["status"] != "PENDING":
        raise AssertionError("command replay changed the local pending request")
    after = api("GET", base, client)
    if after["principal_outstanding"] != loan["principal_outstanding"]:
        raise AssertionError("202 changed bank principal")
    bank_base = f"/api/backoffice/loans/{loan_id}"
    page = wait(lambda: api("GET", bank_base + "/" + resource, analyst),
                lambda p: any(i["id"] == request["id"] for i in p["items"]), "bank command delivery")
    bank_request = next(i for i in page["items"] if i["id"] == request["id"])
    if bank_request["status"] == "PENDING":
        current = api("GET", bank_base, analyst)
        decision_headers = headers(current["version"])
        api("POST", bank_base + "/" + resource + f'/{request["id"]}/decision', analyst,
            {"outcome": "APPROVE" if kind == "TRANCHE" else "CONFIRM"}, decision_headers)
        api("POST", bank_base + "/" + resource + f'/{request["id"]}/decision', analyst,
            {"outcome": "APPROVE" if kind == "TRANCHE" else "CONFIRM"}, decision_headers)
    def outcome():
        return next((i for i in api("GET", base + "/" + resource, client)["items"] if i["id"] == request["id"]), None)
    result = wait(outcome, lambda value: value is not None and value["status"] != "PENDING", "client command result")
    if kind == "SCHEDULED":
        if result["status"] != "REJECTED" or not result.get("public_reason"):
            raise AssertionError("ordinary payment before first due date must explain rejection")
    elif result["status"] not in ("POSTED", "DISBURSED"):
        raise AssertionError(f"unexpected command result: {result}")
    return api("GET", base, client)


def upload(base, token, application_id, requirement):
    boundary = "servicing" + uuid.uuid4().hex
    fields = {"document_type": requirement["accepted_document_types"][0], "requirement_id": requirement["id"],
              "coverage_from": requirement["period"]["from"], "coverage_to": requirement["period"]["to"]}
    pieces = [f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode()
              for key, value in fields.items()]
    pieces += [f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="statement.txt"\r\nContent-Type: text/plain\r\n\r\nSynthetic document\r\n--{boundary}--\r\n'.encode()]
    request = Request(base + f"/api/client/applications/{application_id}/documents", data=b"".join(pieces), method="POST",
                      headers={"Authorization": "Bearer " + token, "Idempotency-Key": str(uuid.uuid4()),
                               "Content-Type": f"multipart/form-data; boundary={boundary}"})
    with urlopen(request, timeout=20) as response:
        return json.load(response)["id"]


def run_servicing(api, base, client, analyst, application_id):
    loan = open_loan(api, client, analyst, application_id, "SINGLE")
    loan_id = loan["id"]
    loan = command(api, client, analyst, loan_id, "SCHEDULED", 100)
    loan = command(api, client, analyst, loan_id, "EARLY_PARTIAL", 100)
    full = loan["principal_outstanding"]["amount_kopecks"] + loan["accrued_interest"]["amount_kopecks"]
    closed = command(api, client, analyst, loan_id, "EARLY_FULL", full)
    if closed["status"] != "CLOSED" or closed["principal_outstanding"]["amount_kopecks"] != 0:
        raise AssertionError("full single repayment did not close the loan")
    for resource in ("schedule", "repayments", "transactions"):
        api("GET", f"/api/client/loans/{loan_id}/{resource}?limit=100", client)
    original = api("GET", f"/api/client/applications/{application_id}", client)
    draft = api("POST", "/api/client/applications", client, {"product_id": original["product_id"]}, headers(), 201)
    new_id = draft["id"]
    form = dict(original["form"], credit_request={"financing_mode": "NON_REVOLVING_LINE", "securities": []})
    api("PATCH", f"/api/client/applications/{new_id}", client, form, {"If-Match": f'"{draft["version"]}"', "Content-Type": "application/merge-patch+json"})
    api("POST", f"/api/client/applications/{new_id}/submit", client, headers=headers(), want=200)
    current = wait(lambda: api("GET", f"/api/client/applications/{new_id}", client), lambda a: a["status"] == "NEEDS_INFO", "line data request")
    ids = [upload(base, client, new_id, req) for req in current["info_request"]["requirements"] if req["kind"] == "DOCUMENT"]
    api("POST", f"/api/client/applications/{new_id}/info", client,
        {"request_id": current["info_request"]["id"], "document_ids": ids}, headers(), 202)
    line = open_loan(api, client, analyst, new_id, "NON_REVOLVING_LINE")
    line = command(api, client, analyst, line["id"], "TRANCHE", 10000)
    available = line["available_limit"]
    line = command(api, client, analyst, line["id"], "EARLY_PARTIAL", 100)
    if line["available_limit"] != available:
        raise AssertionError("repayment restored the non-revolving line limit")
    print("Real client HTTP/Kafka/bank servicing passed: SINGLE, line, tranche, all repayment kinds and replay", flush=True)
