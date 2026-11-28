"""Check the prepared synthetic partner loan through normal cabinet APIs.

Requires an attributed, signed, empty NON_REVOLVING_LINE and distinct authenticated
CLIENT, ADMIN and partner MANAGER tokens. The origination fixture belongs to the
parallel customer journey. This check never creates ledger rows or marks a payout
paid directly. Closing the current month requires the agent service's opt-in demo
clock to have reached the next month.

For a fresh SINGLE from the agent's dossier through the first funded posting
and commission, run python -m scripts.partner_commission_journey.
"""

import argparse
import json
import os
from urllib.error import HTTPError
from urllib.request import Request, urlopen
from uuid import UUID

if __package__:
    from .client_servicing_smoke import command, headers, wait
else:
    from client_servicing_smoke import command, headers, wait


def verify(api, client, admin, manager, loan_id, case_id, period):
    case = api("GET", f"/api/agent/wallet/cases/{case_id}", manager)
    if case.get("tariff", {}).get("rate_bps") != 110:
        raise AssertionError("prepared deal must have a frozen 110 bps tariff")
    if case["earned"]["amount_kopecks"] or case["paid"]["amount_kopecks"]:
        raise AssertionError("select an unused synthetic partner deal")
    partner_id = case["attribution"]["partner_id"]
    loan = api("GET", f"/api/client/loans/{loan_id}", client)
    if loan["terms"]["financing_mode"] != "NON_REVOLVING_LINE" or loan["total_disbursed"]["amount_kopecks"]:
        raise AssertionError("select a signed, empty, non-revolving credit line")
    before = api("GET", "/api/agent/wallet", manager)
    case_path = f"/api/agent/wallet/cases/{case_id}"

    def earned(amount):
        return wait(lambda: api("GET", case_path, manager),
                    lambda value: value["earned"]["amount_kopecks"] == amount,
                    f"partner earned {amount} kopecks")

    command(api, client, admin, loan_id, "TRANCHE", 30_000_000)
    earned(530_000)
    command(api, client, admin, loan_id, "TRANCHE", 20_000_000)
    earned(750_000)
    rows = api("GET", f"/api/agent/wallet/entries?case_id={case_id}&limit=100", manager)["items"]
    expected = [("ACCRUAL", 330_000), ("ACCRUAL", 220_000), ("NEW_CUSTOMER_BONUS", 200_000)]
    if sorted((row["kind"], row["amount"]["amount_kopecks"]) for row in rows) != sorted(expected):
        raise AssertionError("expected two percentage entries and exactly one acquisition bonus")
    loan = command(api, client, admin, loan_id, "EARLY_PARTIAL", 10_000_000)
    earned(750_000)
    if loan["principal_outstanding"]["amount_kopecks"] != 40_000_000:
        raise AssertionError("repayment must leave 400,000 RUB principal")
    if loan["available_limit"]["amount_kopecks"] != 50_000_000:
        raise AssertionError("repayment must not replenish a non-revolving limit")

    close_key = headers()
    body = {"partner_id": partner_id, "period": period}
    statement = api("POST", "/api/backoffice/partner-settlements/statements", admin, body, close_key, 201)
    replay = api("POST", "/api/backoffice/partner-settlements/statements", admin, body, close_key, 201)
    if replay != statement or statement["total"]["amount_kopecks"] != 750_000:
        raise AssertionError("close replay or statement total changed")
    statement_path = "/api/agent/wallet/statements/" + statement["id"]
    approve_key = headers(statement["version"])
    approved = api("POST", statement_path + "/approve", manager, headers=approve_key)
    if api("POST", statement_path + "/approve", manager, headers=approve_key) != approved:
        raise AssertionError("approve replay changed the original result")
    payout_key = headers(approved["version"])
    payout_path = "/api/backoffice/partner-settlements/statements/" + statement["id"] + "/payout"
    payout = api("POST", payout_path, admin, headers=payout_key, expected=202)
    if api("POST", payout_path, admin, headers=payout_key, expected=202) != payout:
        raise AssertionError("payout request replay changed identity")
    paid = wait(lambda: api("GET", "/api/agent/wallet/payouts/" + payout["id"], manager),
                lambda value: value["status"] == "PAID", "confirmed bank mock transfer")
    if not paid.get("mock_transfer_id") or not paid.get("confirmed_at"):
        raise AssertionError("paid must include bank transfer evidence")
    after = api("GET", "/api/agent/wallet", manager)
    if after["paid"]["amount_kopecks"] - before["paid"]["amount_kopecks"] != 750_000:
        raise AssertionError("confirmed payment must increase paid by 7,500 RUB")
    if after["payable"]["amount_kopecks"] or after["in_transfer"]["amount_kopecks"]:
        raise AssertionError("prepared partner must have zero payable and in-transfer balance")
    return {"case_id": case_id, "loan_id": loan_id, "statement_id": statement["id"],
            "payout_id": payout["id"], "mock_transfer_id": paid["mock_transfer_id"],
            "paid_kopecks": 750_000, "payable_kopecks": 0,
            "checked": ["two client tranche requests", "bank tranche decisions",
                        "separate bonus", "principal repayment", "close replay",
                        "approve replay", "payout replay", "bank-confirmed payment"]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--loan-id", required=True, type=UUID)
    parser.add_argument("--case-id", required=True, type=UUID)
    parser.add_argument("--period", required=True, help="bank statement month YYYY-MM")
    args = parser.parse_args()
    bases = {"client": os.environ.get("PARTNER_SMOKE_CLIENT_URL", "http://127.0.0.1:8000"),
             "bank": os.environ.get("PARTNER_SMOKE_BANK_URL", "http://127.0.0.1:8001"),
             "agent": os.environ.get("PARTNER_SMOKE_AGENT_URL", "http://127.0.0.1:8002")}

    def api(method, path, token, body=None, headers=None, expected=200):
        actor = "agent" if path.startswith("/api/agent/") else "bank" if path.startswith("/api/backoffice/") else "client"
        request = Request(bases[actor].rstrip("/") + path, method=method,
                          data=json.dumps(body).encode() if body is not None else None,
                          headers={"Authorization": "Bearer " + token, "Content-Type": "application/json", **(headers or {})})
        try:
            response = urlopen(request, timeout=20)
        except HTTPError as error:
            response = error
        with response:
            if response.status != expected:
                # Never print bearer tokens, response credentials or request headers.
                raise AssertionError(f"{method} {path.split('?')[0]} returned {response.status}, expected {expected}")
            return json.load(response)

    report = verify(api, os.environ["PARTNER_SMOKE_CLIENT_TOKEN"], os.environ["PARTNER_SMOKE_ADMIN_TOKEN"],
                    os.environ["PARTNER_SMOKE_MANAGER_TOKEN"], str(args.loan_id), str(args.case_id), args.period)
    print(json.dumps(report, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
