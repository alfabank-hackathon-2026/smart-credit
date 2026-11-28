"""Submit one fresh SME_CASHFLOW_V2 draft for the jury LLC (INN 7707083893).

Use the 01_llc_approval company, a 2025 USN declaration requirement, empty
financial inputs, no documents, and one available test agent.

Set PUBLIC_URL (HTTPS), AGENT_TEST_DRAFT_ID, CLIENT_TEST_TOKEN, AGENT_TEST_TOKEN
and ANALYST_TEST_TOKEN. This submits the draft. Run against a test environment.
"""
import hashlib
import json
import os
import ssl
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPSHandler, ProxyHandler, Request, build_opener
from uuid import UUID, uuid4

if __package__:
    from .agent_assignment_acceptance import NoRedirect
    from .client_servicing_smoke import headers, wait
else:
    from agent_assignment_acceptance import NoRedirect
    from client_servicing_smoke import headers, wait


def run(api, client, agent, analyst, app_id, pdf):
    app_path = "/client/applications/" + app_id
    bank_path = "/backoffice/applications/" + app_id
    draft = api("GET", app_path, client)
    assert draft["status"] == "DRAFT" and not draft["documents"]
    assert not api("GET", app_path + "/assessment-input", client)["assessment_input"].get("financials")
    requirement = next(r for r in draft["requirements_plan"]["items"] if "TAX_DECLARATION_USN" in r["accepted_document_types"] and r["period"] == {"from": "2025-01-01", "to": "2025-12-31"})
    assert draft["product_id"] == "10000000-0000-4000-8000-000000000022"
    assert draft["company"]["inn"] == "7707083893" and draft["requirements_plan"]["can_submit"]
    assistance = api("POST", "/client/assistance-requests", client, {
        "application_id": app_id, "expected_application_version": draft["version"], "consent_version": 1,
    }, headers(), want=201)
    aid = assistance["assistance_id"]

    def offer():
        path = "/agent/assignments?limit=50&skip_revoked=true"
        while path:
            page = api("GET", path, agent)
            for item in page["items"]:
                if item["assistance_id"] == aid and item["status"] == "OFFERED":
                    return item
            path = "/agent/assignments?" + urlencode({"limit": 50, "skip_revoked": "true", "cursor": page["next_cursor"]}) if page.get("next_cursor") else None
        return None

    selected = wait(offer, bool, "assignment offer")
    agent_path = "/agent/assignments/" + selected["assignment_id"]
    api("POST", agent_path + "/accept", agent, extra=headers(selected["assignment_version"]), want=202)
    wait(lambda: api("GET", agent_path, agent), lambda a: a["status"] == "ACTIVE", "agent access")
    aw = agent_path + "/workspace"
    cw = "/client/assistances/" + aid + "/workspace"
    workspace = api("GET", aw, agent)
    assert workspace["application"]["id"] == app_id
    result = api("POST", aw + "/document-requests", agent, {"items": [{
        "document_type": "TAX_DECLARATION_USN", "description": "Приложите декларацию по УСН за 2025 год",
    }]}, headers(workspace["assistance"]["request_version"]))
    request = result["document_requests"][-1]
    item = request["items"][0]
    client_request = api("GET", cw, client)["document_requests"][-1]
    assert client_request["id"] == request["id"] and not client_request["items"][0]["documents"]
    boundary = uuid4().hex
    form = (f'--{boundary}\r\nContent-Disposition: form-data; name="document_type"\r\n\r\nTAX_DECLARATION_USN\r\n'
            f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="tax_declaration_usn_usn_income.pdf"\r\n'
            'Content-Type: application/pdf\r\n\r\n').encode() + pdf + f'\r\n--{boundary}--\r\n'.encode()
    upload_path = f"{cw}/document-requests/{request['id']}/items/{item['id']}/documents"
    doc = api("POST", upload_path, client, form, {**headers(request["version"]), "Content-Type": "multipart/form-data; boundary=" + boundary})
    did = doc["id"]
    request = api("GET", aw, agent)["document_requests"][-1]
    assert request["items"][0]["status"] == "UPLOADED"
    assert api("GET", aw + "/documents/" + did, agent, binary=True) == pdf
    api("POST", aw + "/document-review", agent, {
        "request_id": request["id"], "item_id": item["id"], "document_id": did, "decision": "ACCEPTED",
    }, headers(request["version"]))
    draft = api("GET", app_path, client)
    package = api("POST", aw + "/packages", agent, {
        "context": "SUBMISSION", "base_application_version": draft["version"], "document_ids": [did],
        "document_bindings": [{"document_id": did, "requirement_id": requirement["id"], "coverage_period": requirement["period"]}],
    }, headers(draft["version"]))
    pending = api("GET", cw, client)
    assert pending["change_set"]["id"] == package["id"] and pending["change_set"]["input"]["document_ids"] == [did]
    assert api("GET", app_path, client)["status"] == "DRAFT"
    content_path = bank_path + "/documents/" + did + "/content"
    api("GET", content_path, analyst, want=404)
    api("POST", cw + "/package-review", client, {
        "action": "SUBMIT", "change_set_id": package["id"], "change_set_version": package["version"],
        "application_version": draft["version"],
    }, headers(package["version"]))
    case = wait(lambda: api("GET", bank_path, analyst, want=(200, 404)),
                lambda c: c and c.get("status") in ("MANUAL_REVIEW", "REJECTED", "NEEDS_INFO"), "bank assessment")
    assert case["submission_channel"] == "AGENT"
    assert api("GET", content_path, analyst, binary=True) == pdf
    result = api("GET", bank_path + "/assessment", analyst)["assessment"]
    financial = result["financial"]
    assert result["status"] == "READY_FOR_CONFIRMATION" and len(financial["history"]) == 12
    assert financial["provenance"]["is_mock"] and financial["provenance"]["source_ref"] == "demo-bank-ledger:" + draft["company"]["inn"]
    assert all(financial["provenance"]["source_ref"] in month["evidence_refs"] for month in financial["history"])
    submitted = api("GET", app_path, client)
    assert [d["id"] for d in submitted["documents"]] == [did]
    assert not api("GET", app_path + "/assessment-input", client)["assessment_input"].get("financials")
    return {"application_id": app_id, "document_id": did, "package_id": package["id"],
            "sha256": hashlib.sha256(pdf).hexdigest(), "source": financial["provenance"]["source_ref"],
            "months": len(financial["history"]), "assessment": result["status"], "bank_status": case["status"]}


def transport(base_for):
    opener = build_opener(NoRedirect(), ProxyHandler({}), HTTPSHandler(
        context=ssl.create_default_context(cafile=os.environ.get("PUBLIC_CA_FILE"))))

    def api(method, path, token, body=None, extra=None, want=200, binary=False):
        h = {"Authorization": "Bearer " + token, **(extra or {})}
        if body is not None and not isinstance(body, bytes):
            h.setdefault("Content-Type", "application/json")
            body = json.dumps(body).encode()
        req = Request(base_for(path) + path, data=body, headers=h, method=method)
        try:
            response = opener.open(req, timeout=15)
        except HTTPError as exc:
            response = exc
        with response:
            raw = response.read()
            if response.status not in (want if isinstance(want, tuple) else (want,)):
                raise AssertionError(f"{method} {path}: HTTP {response.status}, expected {want}")
            if response.status == 404:
                return None
            return raw if binary else json.loads(raw) if raw else None
    return api


if __name__ == "__main__":
    base = os.environ["PUBLIC_URL"].rstrip("/")
    if not base.startswith("https://"):
        raise ValueError("Use an HTTPS test environment")
    pdf = Path(__file__).resolve().parents[1] / "demo/jury-documents/01_llc_approval/tax_declaration_usn_usn_income.pdf"
    print(json.dumps(run(transport(lambda path: base + "/api"), os.environ["CLIENT_TEST_TOKEN"],
                         os.environ["AGENT_TEST_TOKEN"], os.environ["ANALYST_TEST_TOKEN"],
                         str(UUID(os.environ["AGENT_TEST_DRAFT_ID"])), pdf.read_bytes())))
