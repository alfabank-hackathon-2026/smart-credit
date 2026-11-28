"""Create a partner dossier, sign a SINGLE loan and reconcile its commission over HTTP.

From the repository root run python -m scripts.partner_commission_journey.
Use the demo company and accounts with AUTH_DEV_{CLIENT,AGENT,ANALYST}_PASSWORD,
or provide the test tokens accepted by partner_origination_journey. Set
PARTNER_{CLIENT,BANK,AGENT,AUTH}_BASE (including /api) for custom gateways.
Each run creates a new case and loan, submits a repayment and reads its wallet.
"""
import json
from tempfile import TemporaryDirectory

from scripts import partner_loan_journey, partner_origination_journey, servicing_demo
from scripts.client_servicing_smoke import wait


def run(api, users, state_dir):
    linked = partner_origination_journey.run(api, users, mixed_only=True)
    case_id, app_id = linked["case_id"], linked["application_id"]
    agent = users["agent"]
    director = users["director"]
    case = api("GET", f"/agent/partner-cases/{case_id}", agent)
    case_path = f"/agent/wallet/cases/{case_id}"
    entries_path = f"/agent/wallet/entries?case_id={case_id}&limit=100"
    frozen = wait(lambda: api("GET", case_path, agent, want=(200, 404)),
                  lambda value: value and value.get("attribution"), "confirmation of the commercial origin")
    origin = frozen["attribution"]
    assert origin["channel"] == "AGENT"
    assert (origin["case_id"], origin["application_id"]) == (case_id, app_id)
    for key in ("partner_id", "originating_agent_id"):
        assert origin[key] == case[key]
    api("GET", case_path, users["outsider"], want=404)
    tariff = frozen["tariff"]
    assert tariff["currency"] == "RUB" and tariff["basis"] == "POSTED_DISBURSEMENT"
    assert frozen["earned"]["amount_kopecks"] == frozen["paid"]["amount_kopecks"] == 0
    assert not api("GET", entries_path, agent)["items"]

    servicing_demo.CLIENT = api.base_for("/client/").removesuffix("/api")
    servicing_demo.BANK = api.base_for("/backoffice/").removesuffix("/api")
    loan = partner_loan_journey.run(app_id, state_dir, "SINGLE", client=director, analyst=users["analyst"])
    loan_id = loan["loan_id"]
    history = api("GET", f"/client/loans/{loan_id}/transactions?limit=100", director)["items"]
    disbursement, = [row for row in history if row["kind"] == "DISBURSEMENT"]
    repayment, = [row for row in history if row["kind"] == "REPAYMENT"]
    assert loan["payment_status"] == "POSTED" and repayment["id"] != disbursement["id"]
    basis = disbursement["amount"]
    rate_bps = tariff["rate_bps"]
    commission = (basis["amount_kopecks"] * rate_bps + 5_000) // 10_000
    closed_statuses = {"EARNED", "BELOW_THRESHOLD", "INELIGIBLE"}
    calculated = wait(lambda: api("GET", case_path, agent),
                      lambda value: value["earned"]["amount_kopecks"] >= commission and
                      (tariff["rule_version"] == 1 or value.get("new_customer_bonus_status") in closed_statuses),
                      "agent commission and bank qualification")
    assert calculated["tariff"] == tariff and calculated["attribution"] == origin
    bonus = tariff["incentive"]["bonus"]["amount_kopecks"] if calculated.get("new_customer_bonus_status") == "EARNED" else 0
    expected = [("ACCRUAL", commission)]
    if bonus:
        expected.append(("NEW_CUSTOMER_BONUS", bonus))
    rows = api("GET", entries_path, agent)["items"]
    assert sorted((row["kind"], row["amount"]["amount_kopecks"]) for row in rows) == sorted(expected)
    for row in rows:
        assert (row["case_id"], row["application_id"], row["loan_id"]) == (case_id, app_id, loan_id)
        assert row["posting_id"] == disbursement["id"] and row["posted_on"] == disbursement["business_date"]
        assert row["tariff"] == tariff and row["amount"]["currency"] == basis["currency"] == "RUB"
        assert row["basis_amount"] == basis
    assert calculated["earned"]["amount_kopecks"] == commission + bonus and calculated["paid"]["amount_kopecks"] == 0
    return {**linked, **loan, "partner_id": origin["partner_id"], "posting_id": disbursement["id"],
            "repayment_id": repayment["id"], "funded_kopecks": basis["amount_kopecks"], "rate_bps": rate_bps,
            "commission_kopecks": commission, "bonus_kopecks": bonus, "earned_kopecks": commission + bonus,
            "entries": [row["id"] for row in rows]}


if __name__ == "__main__":
    with TemporaryDirectory() as directory:
        print(json.dumps(run(*partner_origination_journey.environment(), directory), ensure_ascii=False, indent=2))
