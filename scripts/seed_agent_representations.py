"""Prepare synthetic signed agency authority using the ordinary bank API.

Run only as part of an explicitly requested local demo seed. No credit statuses,
applications or money movements are written by this preparation.
"""
import base64
import json
import os
from pathlib import Path
from uuid import UUID, uuid5
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parents[1]
PARTNER = "50000000-0000-4000-8000-000000000001"


def authority_pdf(inn):
    text = f"SYNTHETIC SIGNED AUTHORITY / INN {inn} / prepare, submit, reply, accept and decline offers / client signs loan / signature DEMO"
    stream = f"BT /F1 9 Tf 20 550 Td ({text}) Tj ET".encode()
    objects = [b"<< /Type /Catalog /Pages 2 0 R >>", b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
               b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 842 595] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
               b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
               f"<< /Length {len(stream)} >>\nstream\n".encode() + stream + b"\nendstream"]
    out = bytearray(b"%PDF-1.4\n"); offsets = []
    for i, obj in enumerate(objects, 1):
        offsets.append(len(out)); out.extend(f"{i} 0 obj\n".encode() + obj + b"\nendobj\n")
    xref = len(out); out.extend(b"xref\n0 6\n0000000000 65535 f \n")
    for offset in offsets:
        out.extend(f"{offset:010d} 00000 n \n".encode())
    out.extend(f"trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode())
    return bytes(out)


def seed(api, analyst):
    scopes = ["BANK_STATEMENT", "BUSINESS_PLAN", "ACCOUNTING_REPORT", "MANAGEMENT_REPORT", "TAX_DECLARATION_USN", "TAX_DECLARATION_3NDFL", "INCOME_LEDGER", "PATENT", "RECEIVABLES_PAYABLES", "GUARANTEE_AGREEMENT", "COLLATERAL_DOCUMENT",
              "company.legal_form", "company.tax_periods", "company.revenue_12m", "company.profit_12m", "company.obligations", "company.financial_period", "company.financial_basis", "company.obligations_as_of", "form.amount", "form.term_months", "form.purpose", "form.purpose_description", "form.credit_request"]
    for company in json.loads((ROOT / "pkg/demodata/companies.json").read_text()):
        number = company["number"]
        org = f"20000000-0000-4000-8000-{number:012d}"
        user = f"30000000-0000-4000-8000-{number:012d}"
        profile = {key: company[key] for key in ("inn", "name", "okved", "registered_at")}
        profile.update(profile_schema_version=2, legal_form="IP" if len(company["inn"])==12 else "LLC",
                       tax_periods=[{"from": company["registered_at"], "regimes": [company["tax_regime"]], "vat_status": "EXEMPT"}])
        body = {"id": str(uuid5(UUID(PARTNER), org + ":signed-authority-v1")), "org_id": org,
                "representative_user_id": user, "partner_id": PARTNER, "company": profile,
                "evidence_pdf": base64.b64encode(authority_pdf(company["inn"])).decode(),
                "evidence_reference": "Synthetic signed fixture: agency authority v1 / " + company["inn"],
                "allowed_items": scopes, "expires_at": "2030-12-31T00:00:00Z"}
        api("POST", "/backoffice/agent-representations", analyst, body)


def main():
    base = os.environ.get("PARTNER_BANK_BASE", "http://127.0.0.1:" + os.environ.get("BACKOFFICE_GATEWAY_PORT", "8001") + "/api").rstrip("/")
    def api(method, path, token, body):
        request = Request(base + path, data=json.dumps(body).encode(), method=method,
                          headers={"Content-Type": "application/json", **({"Authorization": "Bearer " + token} if token else {})})
        with urlopen(request, timeout=30) as response:
            return json.load(response)
    password = os.environ["AUTH_DEV_ANALYST_PASSWORD"]
    analyst = api("POST", "/auth/login", "", {"email": "analyst@smart-credit.test", "password": password})["access_token"]
    seed(api, analyst)
    print("Synthetic documentary authority registered through the ordinary bank API.")


if __name__ == "__main__":
    main()
