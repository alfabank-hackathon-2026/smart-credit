"""Provision named company profiles and partner drafts through the ordinary cabinet APIs."""

import argparse
import json
import os
import ssl
import subprocess
import time
from datetime import date, datetime, timedelta, timezone
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import parse_qsl, quote, unquote, urlsplit
from urllib.request import HTTPRedirectHandler, HTTPSHandler, ProxyHandler, Request, build_opener
from uuid import NAMESPACE_URL, uuid5

ROOT = Path(__file__).resolve().parents[1]
PROFILES = ROOT / "pkg/demodata/prepared_credit.json"
CASHFLOW_PRODUCT = "10000000-0000-4000-8000-000000000022"


class APIError(RuntimeError):
    def __init__(self, method, path, status, code, retry_after):
        super().__init__(f"{method} {path.split('?')[0]}: HTTP {status} {code}")
        self.status = status
        self.retry_after = retry_after


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class Cabinet:
    def __init__(self, base):
        endpoint = urlsplit(base)
        if (endpoint.username or endpoint.password or endpoint.query or endpoint.fragment or endpoint.path not in ("", "/")
                or not endpoint.hostname or (endpoint.scheme != "https" and
                not (endpoint.scheme == "http" and endpoint.hostname in ("localhost", "127.0.0.1", "::1")))):
            raise ValueError("Use the ordinary HTTPS cabinet origin or a loopback HTTP cabinet")
        self.base = base.rstrip("/") + "/api"
        self.opener = build_opener(NoRedirect(), ProxyHandler({}), HTTPSHandler(
            context=ssl.create_default_context(cafile=os.environ.get("PUBLIC_CA_FILE"))))

    def call(self, method, path, token=None, body=None, *, version=None, operation=None, missing=False):
        headers = {}
        if token:
            headers["Authorization"] = "Bearer " + token
        if version is not None:
            headers["If-Match"] = f'"{version}"'
        if operation:
            headers["Idempotency-Key"] = str(uuid5(NAMESPACE_URL, "smart-credit/prepared-credit/" + operation))
        if body is not None:
            headers["Content-Type"] = "application/json"
        request = Request(self.base + path, method=method, headers=headers,
                          data=json.dumps(body).encode() if body is not None else None)
        try:
            with self.opener.open(request, timeout=25) as response:
                return json.load(response)
        except HTTPError as error:
            with error:
                if missing and error.code == 404:
                    return None
                # Only report the error code. In particular, never log invitation tokens or session bodies.
                try:
                    code = json.load(error).get("code", "")
                except (ValueError, AttributeError):
                    code = ""
                raise APIError(method, path, error.code, code, error.headers.get("Retry-After", "")) from None

    def login(self, email, password):
        body = {"email": email, "password": password}
        try:
            return self.call("POST", "/auth/login", body=body)["access_token"]
        except APIError as error:
            if error.status != 429 or not error.retry_after.isdecimal() or int(error.retry_after) > 60:
                raise
            time.sleep(int(error.retry_after))
            return self.call("POST", "/auth/login", body=body)["access_token"]


def money(kopecks):
    return {"amount_kopecks": kopecks, "currency": "RUB"}


def month_at(day, offset):
    year, month = divmod(day.year * 12 + day.month - 1 + offset, 12)
    return date(year, month + 1, 1)


def company_input(profile, today):
    facts = profile["financials"]
    return {
        "inn": profile["inn"], "name": profile["name"], "okved": profile["okved"],
        "registered_at": profile["registered_at"], "profile_schema_version": 2, "legal_form": "LLC",
        "tax_periods": [{"from": profile["registered_at"], "regimes": ["USN_INCOME"], "vat_status": "UNKNOWN"}],
        "revenue_12m": money(12 * facts["operating_receipts_kopecks"]),
        "profit_12m": money(12 * (facts["operating_receipts_kopecks"] - sum(
            facts[key] for key in ("variable_costs_kopecks", "fixed_costs_kopecks", "taxes_kopecks",
                                   "maintenance_capex_kopecks")))),
        "obligations": money(0), "obligations_as_of": today.isoformat(),
        "financial_period": {"from": month_at(today, -12).isoformat(),
                             "to": (month_at(today, 0) - timedelta(days=1)).isoformat()},
        "financial_basis": "MANAGEMENT",
    }


def assessment_input(profile, now):
    facts = profile["financials"]
    provenance = {"source_ref": "synthetic-company:" + profile["id"], "quality": "DECLARED",
                  "observed_at": now.isoformat()}
    monthly = {key: value for key, value in facts.items() if key not in (
        "initial_cash_kopecks", "largest_customer_share_bps")}
    return {
        "schema_version": 1, "preferences": profile["preferences"],
        "financials": {
            "currency": "RUB", "provenance": provenance,
            "initial_cash_kopecks": facts["initial_cash_kopecks"],
            "largest_customer_share_bps": facts["largest_customer_share_bps"],
            "debt_schedule_known": True, "debt_schedule_through": month_at(now, 60).strftime("%Y-%m"),
            "debt_payments": [],
            "months": [dict(monthly, period=month_at(now, offset).strftime("%Y-%m"), provenance=provenance)
                       for offset in range(-12, 0)],
        },
    }


def prepare_mandate(org, user, inn):
    # The bank's representative registry has no public mutation endpoint.
    # Scope the write to a seeded representative whose company profile already exists.
    sql = """
        INSERT INTO borrower_mandates(org_id, user_id, verified_inn)
        SELECT org_id, :'user_id'::uuid, inn FROM companies
        WHERE org_id = :'org_id'::uuid AND inn = :'inn'
        ON CONFLICT (org_id, user_id) DO NOTHING;
        SELECT EXISTS (
            SELECT FROM borrower_mandates
            WHERE org_id = :'org_id'::uuid AND user_id = :'user_id'::uuid AND verified_inn = :'inn'
              AND revoked_at IS NULL
        );
    """
    dsn = urlsplit(os.environ["CLIENT_DATABASE_URL"])
    if dsn.scheme not in ("postgres", "postgresql") or not dsn.path:
        raise ValueError("CLIENT_DATABASE_URL must be a PostgreSQL connection URI")
    # Pass the connection fields in the child environment to keep the password off the command line.
    connection = {**os.environ, "PGDATABASE": unquote(dsn.path.lstrip("/"))}
    for variable, value in (("PGHOST", dsn.hostname), ("PGPORT", dsn.port),
                            ("PGUSER", dsn.username), ("PGPASSWORD", dsn.password)):
        if value is not None:
            connection[variable] = unquote(str(value))
    for option, value in parse_qsl(dsn.query):
        if option not in ("sslmode", "sslrootcert", "sslcert", "sslkey", "connect_timeout"):
            raise ValueError("Unsupported connection option in CLIENT_DATABASE_URL")
        connection["PG" + option.upper()] = value
    result = subprocess.run(
        ["psql", "-XqAt", "-w", "-v", "ON_ERROR_STOP=1", "-v", f"org_id={org}",
         "-v", f"user_id={user}", "-v", f"inn={inn}"],
        env=connection,
        input=sql, text=True, capture_output=True, check=False,
    )
    if result.returncode or result.stdout.strip() != "t":
        raise RuntimeError(f"Cannot provision the borrower mandate for INN {inn}; check database access and registry")


def wait_for_link(api, path, token):
    deadline = time.monotonic() + 90
    while time.monotonic() < deadline:
        invitation = api.call("GET", path, token)["invitation"]
        if invitation.get("link"):
            return invitation["link"]
        if invitation["status"] != "LINKING":
            raise RuntimeError(f"Borrower invitation stopped in {invitation['status']}")
        time.sleep(0.5)
    raise RuntimeError("Timed out waiting for the ordinary dossier import")


def prepare_profile(api, profile, agent, agent_id, version, now):
    borrower = api.login(profile["email"], os.environ["AUTH_PREPARED_PROFILE_PASSWORD"])
    me = api.call("GET", "/auth/me", borrower)
    org = me.get("organization") or {}
    suffix = f'{profile["number"]:012d}'
    if (me["role"] != "CLIENT" or me["email"] != profile["email"] or me["id"] != f"30000000-0000-4000-8000-{suffix}"
            or org.get("id") != f"20000000-0000-4000-8000-{suffix}" or org.get("inn") != profile["inn"]):
        raise RuntimeError("The cabinet identity does not match the seeded borrower")
    company = api.call("GET", "/client/company", borrower, missing=True)
    if company is None:
        api.call("PUT", "/client/company", borrower, company_input(profile, now.date()))
    elif company["profile"]["inn"] != profile["inn"]:
        raise RuntimeError("The company profile does not match the seeded borrower")
    prepare_mandate(org["id"], me["id"], profile["inn"])

    def command(method, path, actor, name, body=None, expected=None):
        return api.call(method, path, actor, body, version=expected, operation=profile["id"] + "/" + name)

    prospect = command("POST", "/agent/prospects", agent, "prospect",
                       {"company_name": profile["name"], "inn": profile["inn"]})
    case = command("POST", "/agent/partner-cases", agent, "case", {"prospect_id": prospect["id"]})
    case_path = "/agent/partner-cases/" + case["id"]
    case = api.call("GET", case_path, agent)
    if case["status"] == "AVAILABLE":
        case = command("POST", case_path + "/claim", agent, "claim", expected=case["version"])
    if case.get("assigned_agent_id") != agent_id:
        raise RuntimeError("The partner case is assigned to a different agent")

    fields = {
        "amount": money(profile["amount_kopecks"]), "term_months": profile["term_months"],
        "purpose": "WORKING_CAPITAL", "purpose_description": profile["purpose_description"],
        "credit_request": {"financing_mode": "SINGLE", "securities": []},
    }
    invitation_id = case.get("invitation_id")
    link = case.get("link")
    if not link and case["status"] == "LINKING":
        link = wait_for_link(api, "/client/partner-invitations/" + invitation_id, borrower)
    if not link:
        dossier_path = case_path + "/dossier"
        dossier = api.call("GET", dossier_path, agent)
        draft = dossier["draft"]
        if not draft.get("product_id"):
            dossier = command("PUT", dossier_path, agent, f"dossier/{version}",
                              {"product_id": CASHFLOW_PRODUCT, "product_version": version, "fields": fields},
                              dossier["version"])
            case = api.call("GET", case_path, agent)
        elif draft.get("fields") != fields or draft["product_id"] != CASHFLOW_PRODUCT:
            raise RuntimeError("The existing partner dossier has different terms")
        issue_version = case["version"]
        if case["status"] == "AWAITING_CLIENT":
            pending = api.call("GET", case_path + "/invitations/" + invitation_id, agent)
            if pending["status"] == "PENDING":
                issue_version -= 1  # Issuing the pending invitation advanced the case version.
        issued = command("POST", case_path + "/invitations", agent, f"invite/{issue_version}",
                         expected=dossier["version"])
        invitation_path = "/client/partner-invitations/" + issued["invitation"]["id"]
        review = command("POST", "/client/partner-invitations/resolve", borrower,
                         "resolve/" + issued["invitation"]["id"], {"invitation_token": issued["invitation_token"]})
        invitation = review["invitation"]
        if invitation["status"] == "PENDING":
            options = [option["item"]["requirement_id"] for option in review["dossier"]["collection_options"]
                       if option["item"].get("document_type") in ("BANK_STATEMENT", "TAX_DECLARATION_USN")]
            command("POST", invitation_path + "/decision", borrower, "confirm/" + invitation["id"], {
                "action": "CONFIRM", "consent_version": review["consent_version"],
                "dossier_version": invitation["dossier_version"], "agent_allowed_items": options,
            }, invitation["version"])
        link = wait_for_link(api, invitation_path, borrower)

    application_path = "/client/applications/" + link["application_id"]
    application = api.call("GET", application_path, borrower)
    if application["status"] == "DRAFT":
        path = application_path + "/assessment-input"
        current = api.call("GET", path, borrower)
        if not current["assessment_input"].get("financials"):
            api.call("PUT", path, borrower, assessment_input(profile, now), version=current["version"])
    return {"profile": profile["name"], "email": profile["email"], "application_id": application["id"],
            "case_id": case["id"], "assignment_id": link["assignment_id"], "status": application["status"]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base", required=True, help="Origin of the ordinary cabinet")
    parser.add_argument("--agent-email", required=True, help="Existing employee of the agency, assigned to the cases")
    parser.add_argument("--profile", choices=[p["id"] for p in json.loads(PROFILES.read_text())])
    args = parser.parse_args()
    for key in ("AUTH_PREPARED_PROFILE_PASSWORD", "PREPARED_CREDIT_AGENT_PASSWORD", "CLIENT_DATABASE_URL"):
        if not os.environ.get(key):
            parser.error(f"{key} is required")
    api = Cabinet(args.base)
    agent = api.login(args.agent_email, os.environ["PREPARED_CREDIT_AGENT_PASSWORD"])
    me = api.call("GET", "/auth/me", agent)
    if me["role"] != "AGENT":
        raise RuntimeError("An existing agency employee account is required")
    products = api.call("GET", "/agent/partner-products", agent)["items"]
    product = next((p for p in products if p["id"] == CASHFLOW_PRODUCT), None)
    if not product:
        raise RuntimeError("The cash flow product is absent from the ordinary catalog")
    now = datetime.now(timezone.utc)
    for profile in json.loads(PROFILES.read_text()):
        if args.profile is None or args.profile == profile["id"]:
            print(json.dumps(prepare_profile(api, profile, agent, me["id"], product["version"], now),
                             ensure_ascii=False), flush=True)


if __name__ == "__main__":
    main()
