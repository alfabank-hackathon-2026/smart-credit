"""Exercise partner intake, private collection and scoped access on a disposable demo stack.

Run python -m scripts.partner_origination_journey with demo credentials in the environment.
PARTNER_{CLIENT,AGENT,BANK,AUTH}_BASE are gateway base URLs including /api.
PARTNER_TRANSFER=1 verifies a handoff between employees on a fresh mixed dossier.
The requests create cases, signed consents and applications for the selected demo company.
"""
import json
import os
import ssl
import time
from http.client import HTTPConnection, HTTPSConnection
from datetime import datetime, timezone
from urllib.parse import quote, urlsplit
from uuid import uuid4

from scripts.agent_document_journey import transport
from scripts.client_servicing_smoke import headers, wait
from scripts.profile_v2_docker_smoke import PRODUCT_ID, ROOT, company_fixture


def multipart(filename, data, fields=None):
    boundary = "partner" + uuid4().hex
    parts = [f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode()
             for k, v in (fields or {}).items()]
    parts += [f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\n'
              'Content-Type: application/pdf\r\n\r\n'.encode(), data, f'\r\n--{boundary}--\r\n'.encode()]
    return b"".join(parts), {"Content-Type": f"multipart/form-data; boundary={boundary}"}


def statement_pdf(period):
    # Produce an actual one-page synthetic statement; no external PDF dependency.
    lines = ["SYNTHETIC BANK STATEMENT", f"Statement period: {period['from']} to {period['to']}",
             "Opening balance RUB 200000", "Credit RUB 75000", "Debit RUB 25000", "Closing balance RUB 250000"]
    stream = ("BT /F1 14 Tf 50 740 Td 24 TL " + " T* ".join(f"({line}) Tj" for line in lines) + " ET").encode()
    objects = [b"<< /Type /Catalog /Pages 2 0 R >>", b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
               b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
               b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
               f"<< /Length {len(stream)} >>\nstream\n".encode() + stream + b"\nendstream"]
    pdf = bytearray(b"%PDF-1.4\n")
    offsets = []
    for idx, obj in enumerate(objects, 1):
        offsets.append(len(pdf))
        pdf.extend(f"{idx} 0 obj\n".encode() + obj + b"\nendobj\n")
    xref = len(pdf)
    pdf.extend(f"xref\n0 {len(objects)+1}\n0000000000 65535 f \n".encode())
    for offset in offsets:
        pdf.extend(f"{offset:010d} 00000 n \n".encode())
    pdf.extend(f"trailer\n<< /Size {len(objects)+1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode())
    return bytes(pdf)


def revoke_during_upload(url, token, body, fields, revoke):
    """Send one incomplete multipart request, revoke consent, then release the tail."""
    endpoint = urlsplit(url)
    if endpoint.scheme == "https":
        connection = HTTPSConnection(endpoint.hostname, endpoint.port, timeout=20,
                                     context=ssl.create_default_context(cafile=os.environ.get("PUBLIC_CA_FILE")))
    else:
        connection = HTTPConnection(endpoint.hostname, endpoint.port, timeout=20)
    try:
        connection.putrequest("POST", endpoint.path)
        for name, value in {"Authorization": "Bearer " + token, "Content-Length": str(len(body)), **fields}.items():
            connection.putheader(name, value)
        connection.endheaders(body[:-1])
        revoke()
        connection.send(body[-1:])
        response = connection.getresponse()
        assert response.status == 404, f"Upload after revocation returned HTTP {response.status}"
        response.read()
    finally:
        connection.close()


def ensure_profile(api, client, *, secondary=False):
    company = api("GET", "/client/company", client, want=(200, 404))
    if not company:
        profile = company_fixture("company-llc-usn.json", datetime.now(timezone.utc).date())
        if secondary:
            profile.update(inn="7810755500", name="ООО «Балтийский склад»")
        else:
            profile.update(inn="7707083893", name="ООО «Северная пекарня»")
        company = api("PUT", "/client/company", client, profile)
    return company["profile"]


def direct_bank_request(api, users, draft):
    director, analyst = users["director"], users["analyst"]
    app = "/client/applications/" + draft["id"]
    case = "/backoffice/applications/" + draft["id"]
    assistances = "/client/assistances?application_id=" + draft["id"]
    assert api("GET", assistances, director)["items"] == []
    form = {"amount": {"amount_kopecks": 100_000_000, "currency": "RUB"}, "term_months": 12,
            "purpose": "WORKING_CAPITAL", "purpose_description": "Закупка сырья для пекарни",
            "credit_request": {"financing_mode": "SINGLE", "securities": []}}
    api("PATCH", app, director, form, {**headers(draft["version"]), "Content-Type": "application/merge-patch+json"})
    api("POST", app + "/submit", director, {}, headers())
    current = wait(lambda: api("GET", app, director),
                   lambda row: row["status"] == "NEEDS_INFO" and row.get("info_request"), "regular bank request")
    info = current["info_request"]
    assert api("GET", case, analyst)["status"] == "NEEDS_INFO"
    assert info["requirements"], "Expected a concrete bank requirement"
    ids = {}
    fixtures = ROOT / "demo/jury-documents/01_llc_approval"
    for req in info["requirements"]:
        assert req["kind"] == "DOCUMENT", "The bakery demo profile should be complete"
        typ = req["accepted_document_types"][0]
        period = req["period"]
        if typ == "BANK_STATEMENT":
            pdf = statement_pdf(period)
        else:
            filename = {"TAX_DECLARATION_USN": "tax_declaration_usn_usn_income"}.get(typ, typ.lower()) + ".pdf"
            pdf = (fixtures / filename).read_bytes()
        fields = {"document_type": typ, "requirement_id": req["id"],
                  "coverage_from": period["from"], "coverage_to": period["to"]}
        body, mime = multipart(typ.lower() + ".pdf", pdf, fields)
        uploaded = api("POST", app + "/documents", director, body, {**headers(), **mime}, want=201)
        ids[uploaded["id"]] = pdf
    result = api("POST", app + "/info", director, {"request_id": info["id"], "document_ids": list(ids)}, headers(), want=202)
    assert result["pending_action"] == "INFO_SENT"
    bank = wait(lambda: api("GET", case, analyst),
                lambda row: row["status"] in ("OFFER", "COUNTER_OFFER", "MANUAL_REVIEW", "REJECTED") and
                set(ids) <= {doc["id"] for doc in row["documents"]}, "bank receipt of the direct response")
    for document_id, data in ids.items():
        assert api("GET", case + "/documents/" + document_id + "/content", analyst, binary=True) == data
    outcome = wait(lambda: api("GET", app, director),
                   lambda row: row["status"] not in ("DRAFT", "SUBMITTED", "NEEDS_INFO") and not row.get("pending_action"),
                   "direct borrower status after info response")
    assert not api("GET", assistances, director)["items"]
    api("GET", app + "/partner-collection", director, want=404)
    api("GET", case + "/partner-collection", analyst, want=404)
    print(f"OK: direct application {draft['id']}, NEEDS_INFO, {len(ids)} uploaded PDFs, "
          f"borrower {outcome['status']}, bank {bank['status']}, no assistance", flush=True)
    return {"client_status": outcome["status"], "bank_status": bank["status"], "documents_received": len(ids)}


def run(api, users, product_id=PRODUCT_ID, *, transfer=False, mixed_only=False):
    agent, director, analyst = (users[key] for key in ("agent", "director", "analyst"))
    company = ensure_profile(api, director)
    ensure_profile(api, users["other_client"], secondary=True)
    catalog = api("GET", "/agent/partner-products", agent)
    product = next((p for p in catalog["items"] if p["id"] == product_id), None)
    if not product:
        raise AssertionError(f"Published demo product unavailable: {product_id}")
    prospects = api("GET", "/agent/prospects?search=" + quote(company["inn"]), agent)
    prospect = next((p for p in prospects["items"] if p["details"]["inn"] == company["inn"]), None)
    if not prospect:
        prospect = api("POST", "/agent/prospects", agent, {"company_name": company["name"], "inn": company["inn"]},
                       headers(), want=201)
    docs = ROOT / "demo/jury-documents/01_llc_approval"
    plan = (docs / "business_plan.pdf").read_bytes()
    report = (docs / "management_report.pdf").read_bytes()

    def open_case(kind):
        agent = users["agent"]
        case = api("POST", "/agent/partner-cases", agent, {"prospect_id": prospect["id"]}, headers(), want=201)
        a = "/agent/partner-cases/" + case["id"]
        api("POST", a + "/claim", agent, extra=headers(case["version"]))
        dossier = api("GET", a + "/dossier", agent)
        draft = {"product_id": product["id"], "product_version": product["version"]}
        if kind != "private":
            draft["fields"] = {"amount": {"amount_kopecks": 100_000_000, "currency": "RUB"}, "term_months": 12,
                               "purpose": "WORKING_CAPITAL", "purpose_description": "Пополнение оборотных средств",
                               "credit_request": {"financing_mode": "SINGLE", "securities": []}}
        dossier = api("PUT", a + "/dossier", agent, draft, headers(dossier["version"]))
        options = {o["item"]["document_type"]: o["item"] for o in dossier["collection_options"]
                   if o["item"]["kind"] == "DOCUMENT"}
        statement = options["BANK_STATEMENT"]
        pdf = statement_pdf(statement["period"])
        if kind in ("mixed", "private"):
            draft["request_from_client"] = [statement] if kind == "mixed" else list(options.values())
        elif kind == "full":
            draft["request_from_client"] = []
        dossier = api("PUT", a + "/dossier", agent, draft, headers(dossier["version"]))
        uploads = [] if kind == "private" else [("BUSINESS_PLAN", "business-plan.pdf", plan, {})]
        if kind in ("full", "omitted"):
            uploads.append(("BANK_STATEMENT", "shared-statement.pdf", pdf,
                            {"coverage_from": statement["period"]["from"], "coverage_to": statement["period"]["to"]}))
        for typ, filename, contents, coverage in uploads:
            body, mime = multipart(filename, contents, {"document_type": typ, **coverage})
            dossier = api("POST", a + "/dossier/documents", agent, body, {**headers(dossier["version"]), **mime})
        if transfer and kind == "mixed":
            colleague = api("GET", "/agent/partner", users["colleague"])
            outsider = api("GET", "/agent/partner", users["outsider"])
            assert colleague["partner_id"] == case["partner_id"] != outsider["partner_id"]
            assert colleague["membership"]["agent_id"] != case["originating_agent_id"]
            current = api("GET", a, agent)
            api("POST", a + "/assign", agent, {"agent_id": outsider["membership"]["agent_id"]},
                headers(current["version"]), want=404)
            api("GET", a + "/dossier", users["outsider"], want=404)
            replacement = api("POST", a + "/assign", agent, {"agent_id": colleague["membership"]["agent_id"]},
                              headers(current["version"]))
            assert replacement["originating_agent_id"] == case["originating_agent_id"]
            assert replacement["assigned_agent_id"] == colleague["membership"]["agent_id"]
            agent = users["colleague"]
            assert api("GET", a + "/dossier", agent)["documents"] == dossier["documents"]
        command = headers(dossier["version"])
        invitation = api("POST", a + "/invitations", agent, extra=command, want=201)
        replay = api("POST", a + "/invitations", agent, extra=command, want=201)
        assert replay == invitation, "Invitation retry changed the sealed version"
        token = {"invitation_token": invitation["invitation_token"]}
        api("POST", "/client/partner-invitations/resolve", users["other_client"], token, headers(), want=404)
        review = api("POST", "/client/partner-invitations/resolve", director, token, headers())
        invitation_path = "/client/partner-invitations/" + review["invitation"]["id"]
        decision = {"action": "CONFIRM", "consent_version": review["consent_version"],
                    "dossier_version": review["dossier"]["version"]}
        command = headers(review["invitation"]["version"])
        api("POST", invitation_path + "/decision", director, decision, command, want=202)
        api("POST", invitation_path + "/decision", director, decision, command, want=202)

        def linked(value):
            if value["invitation"]["status"] == "LINK_FAILED":
                raise AssertionError("Sealed dossier import failed")
            return value["invitation"].get("link")

        link = wait(lambda: api("GET", invitation_path, director), linked, "dossier import")["invitation"]["link"]
        app = link["application_id"]
        b = "/backoffice/applications/" + app
        c = "/client/applications/" + app
        bank = wait(lambda: api("GET", b + "/partner-collection", analyst, want=(200, 404)), bool, "early bank intake")
        assert api("GET", c, director)["status"] == "DRAFT"
        assert bank["request_from_client"] == draft.get("request_from_client", [])
        assert len(bank["supplied_documents"]) == len(uploads)
        for typ, _, contents, _ in uploads:
            row = next(doc for doc in bank["supplied_documents"] if doc["document_type"] == typ)
            assert api("GET", b + "/documents/" + row["id"] + "/content", analyst, binary=True) == contents
        return a, b, c, link, options, pdf

    a, b, c, link, options, private_pdf = open_case("mixed")
    if transfer:
        agent = users["colleague"]
    sealed = options["BANK_STATEMENT"]
    collection = c + "/partner-collection"
    bank_path = b + "/partner-collection"
    agency = a + "/collection"

    def task(item, source, path, role, status="OPEN"):
        def read():
            rows = api("GET", path, role)[source]
            return next((row for row in rows if row["item"] == item and row["status"] == status), None)
        return wait(read, bool, f"{status} task {item['document_type']}")

    def item_path(base, item):
        return base + "/" + quote(item["requirement_id"], safe="")

    def open_request(item):
        return api("POST", bank_path + "/requests", analyst, item, headers())

    current_request = task(sealed, "tasks", bank_path, analyst)
    assert open_request(sealed)["request_revision"] == current_request["request_revision"]
    direct = task(sealed, "items", collection, director)
    assert direct["recipient"] == "BORROWER_DIRECT" and not direct["can_delegate"]
    scoped = item_path(collection, sealed)
    denied = item_path(agency, sealed) + "/answer"
    assert api("GET", agency, agent) == {"bank_status": "WAITING", "tasks": []}
    for outsider in (users["agent"] if transfer else users["colleague"], users["outsider"]):
        api("GET", agency, outsider, want=404)
    api("PUT", scoped + "/access", director, {"recipient": "ASSIGNED_AGENT"}, headers(direct["version"]),
        want=(403, 409, 422))
    body, mime = multipart("private-statement.pdf", private_pdf)
    api("POST", denied, agent, body, {**headers(direct["version"]), **mime}, want=404)
    command = {**headers(direct["version"]), **mime}
    answered = api("POST", scoped + "/answer", director, body, command)
    assert api("POST", scoped + "/answer", director, body, command) == answered
    received = task(sealed, "tasks", bank_path, analyst, "ANSWERED")
    private_id = received["document"]["id"]
    assert api("GET", b + "/documents/" + private_id + "/content", analyst, binary=True) == private_pdf
    assert api("GET", agency, agent) == {"bank_status": "COMPLETE", "tasks": []}
    api("GET", a + "/dossier/documents/" + private_id, agent, want=404)
    api("GET", "/agent/assignments/" + link["assignment_id"] + "/workspace/documents/" + private_id,
        agent, want=(403, 404))
    assert private_id not in json.dumps(api("GET", a + "/dossier", agent))
    print("Mixed application " + link["application_id"], flush=True)
    print("OK: mixed dossier, pre-submission bank PDF reads, actor-scoped denial and HTTP retries", flush=True)
    if mixed_only:
        return {"application_id": link["application_id"], "case_id": a.rsplit("/", 1)[1]}

    if transfer:
        manager = users["agent"]
        initial = api("GET", a, manager)
        owner = api("GET", "/agent/partner", manager)
        assert initial["originating_agent_id"] == owner["membership"]["agent_id"]
        assert initial["partner_id"] == owner["partner_id"] and initial["link"] == link
        changes = [(manager, owner["membership"]["agent_id"], agent), (agent, initial["assigned_agent_id"], manager)]
        current = initial
        for next_user, next_id, former in changes:
            previous = current["link"]["assignment_id"]
            current = api("POST", a + "/assign", manager, {"agent_id": next_id}, headers(current["version"]))
            assert current["assigned_agent_id"] == next_id and current["link"]["assignment_id"] != previous
            assert current["originating_agent_id"] == initial["originating_agent_id"]
            assert current["partner_id"] == initial["partner_id"] and current["link"]["application_id"] == link["application_id"]
            assert api("GET", agency, next_user) == {"bank_status": "COMPLETE", "tasks": []}
            for unauthorized in (former, users["outsider"]):
                api("GET", agency, unauthorized, want=404)
                api("GET", "/agent/assignments/" + previous + "/workspace", unauthorized, want=(403, 404))
            api("GET", a + "/dossier/documents/" + private_id, next_user, want=404)
        print("OK: manager prepared the dossier, colleague obtained consent, linked assignments rotated twice; "
              "private documents, foreign company and former assignments remained scoped", flush=True)
        return {"application_id": link["application_id"], "case_id": initial["id"],
                "partner_id": initial["partner_id"], "originating_agent_id": initial["originating_agent_id"],
                "assigned_agent_id": current["assigned_agent_id"]}

    extra = options["MANAGEMENT_REPORT"]
    open_request(extra)
    extra_path = item_path(collection, extra)
    direct = task(extra, "items", collection, director)
    assert direct["can_delegate"] and direct["recipient"] == "BORROWER_DIRECT"
    granted = api("PUT", extra_path + "/access", director, {"recipient": "ASSIGNED_AGENT"}, headers(direct["version"]))
    assert task(extra, "tasks", agency, agent)["version"] == granted["version"]
    upload, mime = multipart("management-report.pdf", report)
    command = {**headers(granted["version"]), **mime}
    agent_answer = item_path(agency, extra) + "/answer"
    revoke_during_upload(api.base_for(agent_answer) + agent_answer, agent, upload, command,
                         lambda: api("PUT", extra_path + "/access", director, {"recipient": "BORROWER_DIRECT"},
                                     headers(granted["version"])))
    reopened = task(extra, "items", collection, director)
    assert reopened["recipient"] == "BORROWER_DIRECT" and not api("GET", agency, agent)["tasks"]
    granted = api("PUT", extra_path + "/access", director, {"recipient": "ASSIGNED_AGENT"}, headers(reopened["version"]))
    command = {**headers(granted["version"]), **mime}
    api("POST", agent_answer, agent, upload, command)
    received = task(extra, "tasks", bank_path, analyst, "ANSWERED")
    assert api("GET", b + "/documents/" + received["document"]["id"] + "/content", analyst, binary=True) == report
    finished = task(extra, "items", collection, director, "ANSWERED")
    api("PUT", extra_path + "/access", director, {"recipient": "BORROWER_DIRECT"}, headers(finished["version"]))
    api("POST", agent_answer, agent, upload, command, want=404)
    assert not api("GET", agency, agent)["tasks"]
    print("OK: separately delegated report, denied in-flight upload, bank PDF read and denied replay after revocation", flush=True)

    for kind in ("full", "omitted", "private"):
        _, bank, borrower, _, opts, _ = open_case(kind)
        tasks = api("GET", bank + "/partner-collection", analyst)["tasks"]
        assert len(tasks) == (len(opts) if kind == "private" else 0)
        if kind == "private":
            wait(lambda: api("GET", borrower + "/partner-collection", director)["items"],
                 lambda rows: len(rows) == len(opts) and all(x["recipient"] == "BORROWER_DIRECT" for x in rows),
                 "private folder routing")
    direct = api("POST", "/client/applications", director, {"product_id": product["id"]}, headers(), want=201)
    api("GET", "/client/applications/" + direct["id"] + "/partner-collection", director, want=404)
    api("POST", "/client/assistance-requests", director, {"application_id": direct["id"],
        "expected_application_version": direct["version"], "consent_version": 1}, headers(), want=404)
    print("OK: explicit empty, omitted and fully private checklists; direct application without agent assistance", flush=True)
    direct_outcome = direct_bank_request(api, users, direct)
    return {"application_id": link["application_id"], "case_id": a.rsplit("/", 1)[1],
            "direct_application_id": direct["id"], "direct_info_response": direct_outcome}


def environment():
    default = os.environ.get("PARTNER_BASE")
    def base(role, port):
        return os.environ.get(f"PARTNER_{role}_BASE", default or f"http://127.0.0.1:{port}/api").rstrip("/")
    client = base("CLIENT", os.environ.get("CLIENT_GATEWAY_PORT", "8000"))
    urls = {"client": client, "agent": base("AGENT", os.environ.get("AGENT_GATEWAY_PORT", "8002")),
            "backoffice": base("BANK", os.environ.get("BACKOFFICE_GATEWAY_PORT", "8001")),
            "auth": os.environ.get("PARTNER_AUTH_BASE", client).rstrip("/")}
    base_for = lambda path: urls[path.split("/")[1]]
    api = transport(base_for)
    api.base_for = base_for
    users = {}
    for role, token_var, account, pwd_role in [
            ("director", "CLIENT", "client", "CLIENT"), ("agent", "AGENT", "agent", "AGENT"),
            ("analyst", "ANALYST", "analyst", "ANALYST"), ("colleague", "COLLEAGUE", "colleague", "AGENT"),
            ("outsider", "OUTSIDER", "other-agency", "AGENT"), ("other_client", "OTHER_CLIENT", "warehouse", "CLIENT")]:
        users[role] = os.environ.get(f"{token_var}_TEST_TOKEN")
        if not users[role]:
            pwd = os.environ.get(f"AUTH_DEV_{pwd_role}_PASSWORD")
            if not pwd:
                raise RuntimeError(f"Set {token_var}_TEST_TOKEN or AUTH_DEV_{pwd_role}_PASSWORD")
            credentials = {"email": account + "@smart-credit.test", "password": pwd}
            session = api("POST", "/auth/login", "", credentials, want=(200, 429))
            if session.get("code") == "RATE_LIMITED":
                time.sleep(60)  # Auth returns Retry-After: 60 for this limit.
                session = api("POST", "/auth/login", "", credentials)
            users[role] = session["access_token"]
    return api, users


if __name__ == "__main__":
    api, users = environment()
    print(json.dumps(run(api, users, os.environ.get("PARTNER_PRODUCT_ID", PRODUCT_ID),
                         transfer=os.environ.get("PARTNER_TRANSFER") == "1")))
