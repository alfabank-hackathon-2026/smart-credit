"""Exercise partner intake, private collection and scoped access on a disposable demo stack.

Run python -m scripts.partner_origination_journey with demo credentials in the environment.
PARTNER_{CLIENT,AGENT,BANK,AUTH}_BASE are gateway base URLs including /api.
PARTNER_TRANSFER=1 verifies a handoff between employees on a fresh mixed dossier.
The requests create cases and applications under the bank-seeded documentary authority.
No client confirmation, invitation acceptance or client submission is performed in the agency channel.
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


def fixture_document(item):
    """Use the bank's exact selector and coverage; never infer a monthly period."""
    typ = item["document_type"]
    if typ == "BANK_STATEMENT":
        if not item.get("period"):
            raise AssertionError("The bank statement requirement must specify coverage")
        return statement_pdf(item["period"])
    filename = {"TAX_DECLARATION_USN": "tax_declaration_usn_usn_income"}.get(typ, typ.lower()) + ".pdf"
    path = ROOT / "demo/jury-documents/01_llc_approval" / filename
    if not path.is_file():
        raise AssertionError("No synthetic fixture for requested document type: " + typ)
    return path.read_bytes()


def run(api, users, product_id=PRODUCT_ID, *, transfer=False, mixed_only=False):
    agent, director, analyst = (users[key] for key in ("agent", "director", "analyst"))
    # These are published synthetic preparation facts, never copied from a private
    # client API response. Signed representation is registered by the ordinary
    # bank seed before the journey; this runner does not invent client consent.
    company = company_fixture("company-llc-usn.json", datetime.now(timezone.utc).date())
    company.update(inn="7707083893", name="ООО «Северная пекарня»")
    form = {"company": company, "amount": {"amount_kopecks": 100_000_000, "currency": "RUB"},
            "term_months": 12, "purpose": "WORKING_CAPITAL", "purpose_description": "Пополнение оборотных средств",
            "credit_request": {"financing_mode": "SINGLE", "securities": []}}
    catalog = api("GET", "/agent/partner-products", agent)
    product = next((p for p in catalog["items"] if p["id"] == product_id), None)
    if not product:
        raise AssertionError(f"Published demo product unavailable: {product_id}")
    prospects = api("GET", "/agent/prospects?search=" + quote(company["inn"]), agent)
    prospect = next((p for p in prospects["items"] if p["details"]["inn"] == company["inn"]), None)
    if not prospect:
        prospect = api("POST", "/agent/prospects", agent, {"company_name": company["name"], "inn": company["inn"]},
                       headers(), want=201)

    def open_case(kind):
        current_agent = users["agent"]
        case = api("POST", "/agent/partner-cases", current_agent, {"prospect_id": prospect["id"]}, headers(), want=201)
        a = "/agent/partner-cases/" + case["id"]
        api("POST", a + "/claim", current_agent, extra=headers(case["version"]))
        dossier = api("GET", a + "/dossier", current_agent)
        draft = {"product_id": product["id"], "product_version": product["version"], "fields": form}
        dossier = api("PUT", a + "/dossier", current_agent, draft, headers(dossier["version"]))
        options = {o["item"]["document_type"]: o["item"] for o in dossier["collection_options"]
                   if o["item"]["kind"] == "DOCUMENT"}
        if kind == "mixed":
            draft["request_from_client"] = [options["BANK_STATEMENT"]]
        elif kind == "private":
            draft["request_from_client"] = list(options.values())
        elif kind == "full":
            draft["request_from_client"] = []
        # The omitted case deliberately keeps request_from_client absent.
        dossier = api("PUT", a + "/dossier", current_agent, draft, headers(dossier["version"]))
        if kind != "private":
            body, mime = multipart("business-plan.pdf", fixture_document({"document_type": "BUSINESS_PLAN"}),
                                   {"document_type": "BUSINESS_PLAN"})
            dossier = api("POST", a + "/dossier/documents", current_agent, body,
                          {**headers(dossier["version"]), **mime})
        if transfer and kind == "mixed":
            colleague = api("GET", "/agent/partner", users["colleague"])
            outsider = api("GET", "/agent/partner", users["outsider"])
            assert colleague["partner_id"] == case["partner_id"] != outsider["partner_id"]
            current = api("GET", a, current_agent)
            api("POST", a + "/assign", current_agent, {"agent_id": outsider["membership"]["agent_id"]},
                headers(current["version"]), want=404)
            api("GET", a + "/dossier", users["outsider"], want=404)
            replacement = api("POST", a + "/assign", current_agent,
                              {"agent_id": colleague["membership"]["agent_id"]}, headers(current["version"]))
            assert replacement["originating_agent_id"] == case["originating_agent_id"]
            current_agent = users["colleague"]
            assert api("GET", a + "/dossier", current_agent)["documents"] == dossier["documents"]
        command = headers(dossier["version"])
        submission = api("POST", a + "/submit", current_agent, extra=command, want=202)
        replay = api("POST", a + "/submit", current_agent, extra=command, want=202)
        assert replay == submission, "Agent submission retry changed its durable result"
        assert submission["status"] == "LINKING"
        linked = wait(lambda: api("GET", a, current_agent), lambda row: row.get("link"),
                      "agent-led formal submission and linkage")
        link = linked["link"]
        b = "/backoffice/applications/" + link["application_id"]
        c = "/client/applications/" + link["application_id"]
        bank = wait(lambda: api("GET", b, analyst, want=(200, 404)), bool, "ordinary bank application")
        assert bank["submission_channel"] == "AGENT"
        state = api("GET", a + "/application", current_agent)
        assert state["status"] != "DRAFT", "Linkage must include real formal submission"
        api("GET", a + "/dossier", current_agent, want=404)
        intake = wait(lambda: api("GET", b + "/partner-collection", analyst, want=(200, 404)), bool,
                      "bank intake projection")
        assert intake["request_from_client"] == draft.get("request_from_client", [])
        return a, b, c, link, options, current_agent

    def item_path(base, item):
        return base + "/" + quote(item["requirement_id"], safe="")

    def complete_collection(a, b, c, link, options, current_agent, kind):
        collection, agency = c + "/partner-collection", a + "/collection"
        private_ids, agent_answers, client_answers = [], 0, 0
        expected_documents = {}
        initial_private = {item["requirement_id"] for item in
                           ([options["BANK_STATEMENT"]] if kind == "mixed" else list(options.values()) if kind == "private" else [])}
        for outsider in (users["agent"] if current_agent != users["agent"] else users["colleague"], users["outsider"]):
            api("GET", agency, outsider, want=404)
        # Initial privacy requests and ordinary bank info requirements share the
        # scoped collection API. Re-read after every answer, as the last answer
        # atomically sends InfoProvided and may start the next request revision.
        for _ in range(100):
            app = api("GET", c, director)
            tasks = api("GET", collection, director)["items"]
            pending = [row for row in tasks if row["status"] == "OPEN"]
            if not pending:
                if app["status"] in ("SUBMITTED", "UNDER_REVIEW") or app.get("pending_action"):
                    time.sleep(.3)
                    continue
                if app["status"] == "NEEDS_INFO":
                    # The collection read above reconciles an ordinary bank
                    # request under the application lock; never skip its tasks.
                    time.sleep(.3)
                    continue
                break
            # Leave an agent response last when the request is mixed, proving
            # that private answers require no subsequent client confirmation.
            pending.sort(key=lambda row: row["item"].get("document_type") != "BANK_STATEMENT")
            task = pending[0]
            item = task["item"]
            private = (kind == "private" or item["requirement_id"] in initial_private or
                       kind == "mixed" and item.get("document_type") == "BANK_STATEMENT")
            path = item_path(collection, item)
            if private and task["recipient"] != "BORROWER_DIRECT":
                # Choosing privacy is allowed client participation; it is not
                # approval of any agent action or a submission confirmation.
                task = api("PUT", path + "/access", director, {"recipient": "BORROWER_DIRECT"}, headers(task["version"]))
            if private:
                assert task["recipient"] == "BORROWER_DIRECT"
                visible = api("GET", agency, current_agent)
                assert item["requirement_id"] not in {row["item"]["requirement_id"] for row in visible["tasks"]}
                role, answer_path = director, path + "/answer"
            else:
                assert task["recipient"] == "ASSIGNED_AGENT", "Authorized agent task unexpectedly requires a client delegation click"
                role, answer_path = current_agent, item_path(agency, item) + "/answer"
            if item["kind"] == "DOCUMENT":
                data = fixture_document(item)
                filename = "fixture-" + uuid4().hex + ".pdf"
                body, mime = multipart(filename, data)
            else:
                root, field = item["field_path"].split(".", 1)
                value = (company if root == "company" else form)[field]
                body, mime = {"value": json.dumps(value, ensure_ascii=False)}, {}
            command = {**headers(task["version"]), **mime}
            if private:
                api("POST", item_path(agency, item) + "/answer", current_agent, body, command, want=404)
            answer = api("POST", answer_path, role, body, command)
            assert api("POST", answer_path, role, body, command) == answer, "Answer retry changed its result"
            if item["kind"] == "DOCUMENT":
                matches = [doc for doc in api("GET", c, director)["documents"] if doc["file_name"] == filename]
                assert len(matches) == 1, "Upload retry duplicated a document"
                expected_documents[matches[0]["id"]] = data
                if private:
                    private_ids.append(matches[0]["id"])
            client_answers += int(private)
            agent_answers += int(not private)
        else:
            raise AssertionError("Collection failed to settle after 100 reconciliations")
        settled = wait(lambda: api("GET", c, director),
                       lambda row: row["status"] not in ("DRAFT", "SUBMITTED", "NEEDS_INFO", "UNDER_REVIEW") and not row.get("pending_action"),
                       "ordinary bank processing after the scoped answers")
        bank = wait(lambda: api("GET", b, analyst),
                    lambda row: set(expected_documents) <= {doc["id"] for doc in row["documents"]},
                    "bank receipt of every scoped PDF")
        for document_id, contents in expected_documents.items():
            assert api("GET", b + "/documents/" + document_id + "/content", analyst, binary=True) == contents
        visible = json.dumps(api("GET", agency, current_agent)) + json.dumps(api("GET", a + "/application", current_agent))
        for document_id in private_ids:
            assert document_id not in visible
            api("GET", a + "/dossier/documents/" + document_id, current_agent, want=404)
            api("GET", "/agent/assignments/" + link["assignment_id"] + "/workspace/documents/" + document_id,
                current_agent, want=(403, 404))
        assert not [row for row in api("GET", collection, director)["items"] if row["status"] == "OPEN"]
        assert client_answers > 0 if kind in ("mixed", "private") else agent_answers > 0
        if kind == "mixed":
            assert agent_answers > 0, "Mixed request did not exercise an agent answer"
        print(f"OK: {kind} agent submission {link['application_id']}, client private answers {client_answers}, "
              f"agent answers {agent_answers}, ordinary bank {bank['status']}, client {settled['status']}", flush=True)
        return private_ids

    a, b, c, link, options, current_agent = open_case("mixed")
    private_ids = complete_collection(a, b, c, link, options, current_agent, "mixed")
    result = {"application_id": link["application_id"], "case_id": a.rsplit("/", 1)[1]}
    if mixed_only:
        return result
    if transfer:
        manager = users["agent"]
        original = api("GET", a, manager)
        owner = api("GET", "/agent/partner", manager)
        current = original
        for next_user, next_id, former in [(manager, owner["membership"]["agent_id"], current_agent),
                                          (current_agent, original["assigned_agent_id"], manager)]:
            previous = current["link"]["assignment_id"]
            current = api("POST", a + "/assign", manager, {"agent_id": next_id}, headers(current["version"]))
            assert current["originating_agent_id"] == original["originating_agent_id"]
            assert current["partner_id"] == original["partner_id"]
            assert current["link"]["application_id"] == link["application_id"] and current["link"]["assignment_id"] != previous
            api("GET", a + "/collection", next_user)
            api("GET", a + "/dossier", next_user, want=404)
            for unauthorized in (former, users["outsider"]):
                api("GET", a + "/collection", unauthorized, want=404)
                api("GET", "/agent/assignments/" + previous + "/workspace", unauthorized, want=(403, 404))
            for private_id in private_ids:
                api("GET", a + "/dossier/documents/" + private_id, next_user, want=404)
        result.update(partner_id=original["partner_id"], originating_agent_id=original["originating_agent_id"],
                      assigned_agent_id=current["assigned_agent_id"])
        print("OK: documented agency submission, two assignment rotations and private originals remained inaccessible", flush=True)
        return result
    for kind in ("full", "omitted", "private"):
        case_data = open_case(kind)
        complete_collection(*case_data, kind)
    # The direct channel continues with its own ordinary client preparation,
    # submission and response; no assistance or agent authority is introduced.
    api("PUT", "/client/company", director, company)
    direct = api("POST", "/client/applications", director, {"product_id": product["id"]}, headers(), want=201)
    direct_outcome = direct_bank_request(api, users, direct)
    result.update(direct_application_id=direct["id"], direct_info_response=direct_outcome)
    return result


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
