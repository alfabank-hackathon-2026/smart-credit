"""Continue a confirmed local partner application through a real offer, signature and servicing."""
import argparse
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory
from uuid import UUID

from scripts import servicing_demo as servicing


def run(application_id, state_dir, financing_mode, *, prepare_offer=False, client=None, analyst=None):
    application_id = str(UUID(application_id))
    companies = json.loads((servicing.ROOT / "pkg/demodata/companies.json").read_text())
    borrower = next(c for c in companies if c["number"] == 1)
    profile = dict(borrower, id="partner-" + financing_mode.lower(), title="Партнёрская заявка на пополнение оборотных средств")
    analyst = analyst or servicing.login("analyst@smart-credit.test", "AUTH_DEV_ANALYST_PASSWORD")
    folder = Path(state_dir) / application_id
    folder.mkdir(parents=True, exist_ok=True, mode=0o700)
    journey = servicing.Journey(profile, folder, analyst, client=client)
    journey.mode = financing_mode
    app = "/api/client/applications/" + application_id
    draft = servicing.request("GET", app, journey.client)
    assert draft["product_id"] == servicing.PRODUCT_ID, "Use the servicing demo product for the signed journey"
    intake = servicing.request("GET", app + "/partner-collection", journey.client)
    assert any(t["status"] == "ANSWERED" and t["recipient"] == "BORROWER_DIRECT" for t in intake["items"])
    journey.record("application_id", application_id)
    result_id = journey.originate(stop_at_offer=prepare_offer)
    if prepare_offer:
        current = servicing.request("GET", app, journey.client)
        return {"application_id": application_id, "status": current["status"],
                "offer_id": (current.get("offer") or {}).get("id"), "loan_id": current.get("loan_id")}
    loan_id = result_id
    loan = "/api/client/loans/" + loan_id
    assert journey.state["application_id"] == application_id
    servicing.wait(lambda: servicing.request("GET", loan, journey.client, missing=True),
                   lambda x: x["application_id"] == application_id, "projection of the signed partner application")
    is_line = financing_mode == "NON_REVOLVING_LINE"
    if is_line:
        for label, amount in [("first-draw", 30_000_000), ("second-draw", 20_000_000)]:
            journey.operation(label, "tranche-requests", {"amount": servicing.money(amount)}, "APPROVE")
    expected_disbursed = 50_000_000 if is_line else servicing.LIMIT
    servicing.wait(lambda: servicing.request("GET", loan, journey.client),
                   lambda current: current["total_disbursed"]["amount_kopecks"] == expected_disbursed,
                   "проведённая выдача")
    journey.operation("first-payment", "repayments", {"kind": "EARLY_PARTIAL", "amount": servicing.money(10_000_000)}, "CONFIRM")
    current = servicing.request("GET", loan, journey.client)
    schedule = servicing.request("GET", loan + "/schedule?limit=100", journey.client)
    payments = servicing.request("GET", loan + "/repayments?limit=100", journey.client)["items"]
    payment = next(p for p in payments if p["id"] == journey.state["first-payment"]["id"])
    assert payment["status"] == "POSTED" and payment["principal_applied"]["amount_kopecks"] == 10_000_000
    principal = current["principal_outstanding"]["amount_kopecks"]
    available = current["available_limit"]["amount_kopecks"]
    assert principal == expected_disbursed - 10_000_000
    assert available == (50_000_000 if is_line else 0)
    assert current["next_payment"] and schedule["items"]
    return {"application_id": application_id, "loan_id": loan_id, "payment_status": payment["status"],
            "schedule_rows": len(schedule["items"]), "principal_kopecks": principal, "available_kopecks": available, "financing_mode": financing_mode}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("application_id")
    parser.add_argument("--state-dir", help="Keep idempotency state for a later retry")
    parser.add_argument("--financing-mode", choices=("SINGLE", "NON_REVOLVING_LINE"), default="SINGLE")
    parser.add_argument("--prepare-offer", action="store_true", help="Leave the offer for the director to sign in the browser")
    args = parser.parse_args()
    for env_key, attr in [("CLIENT_GATEWAY_URL", "CLIENT"), ("BANK_GATEWAY_URL", "BANK")]:
        if value := os.environ.get(env_key):
            setattr(servicing, attr, value.rstrip("/").removesuffix("/api"))
    with TemporaryDirectory() as directory:
        print(json.dumps(run(args.application_id, args.state_dir or directory, args.financing_mode, prepare_offer=args.prepare_offer)))
