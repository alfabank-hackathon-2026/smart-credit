"""End-to-end checks against the disposable assessment Compose project."""

from datetime import date
import hashlib
import json
from pathlib import Path
import statistics
import subprocess
import time
from urllib.request import Request, urlopen
import uuid


def statement(period, inn, amount):
    start, end = (date.fromisoformat(period[k]).strftime("%d.%m.%Y") for k in ("from", "to"))
    return "\n".join([
        "1CClientBankExchange", "ВерсияФормата=1.03", "СекцияРасчСчет",
        f"ДатаНачала={start}", f"ДатаКонца={end}", "РасчСчет=40702810000000000001",
        "НачальныйОстаток=0.00", f"ВсегоПоступило={amount}", "ВсегоСписано=0.00",
        f"КонечныйОстаток={amount}", "КонецРасчСчет", "СекцияДокумент=Платежное поручение",
        "Номер=100", f"Дата={start}", f"ДатаПоступило={start}", f"Сумма={amount}",
        "ПлательщикСчет=40702810000000000002", "ПолучательСчет=40702810000000000001",
        f"ПолучательИНН={inn}", "КонецДокумента", "КонецФайла"
    ]).encode()


def upload(base, path, client, fields, name, data, key):
    boundary = "advisor" + uuid.uuid4().hex
    form = [f'--{boundary}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode()
            for k, v in fields.items()]
    form.extend([f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{name}"\r\nContent-Type: text/plain\r\n\r\n'.encode(),
                 data, f'\r\n--{boundary}--\r\n'.encode()])
    request = Request(base + path, method="POST", data=b"".join(form), headers={
        "Content-Type": f"multipart/form-data; boundary={boundary}", "Idempotency-Key": key,
        "Authorization": "Bearer " + client})
    with urlopen(request, timeout=15) as response:
        assert response.status == 201
        return json.load(response)


def exercise_advisor(api, new_application, wait_case, login, analyst, base, bank_base, output=None):
    root = Path(__file__).resolve().parents[1]
    documents, samples = {}, {}
    company_inn = "7707083893"
    client = login("client@smart-credit.test")
    other = login("warehouse@smart-credit.test")

    def record(name, call):
        start = time.perf_counter()
        result = call()
        samples.setdefault(name, []).append(round((time.perf_counter() - start) * 1000, 3))
        return result

    def attach(application_id, token):
        nonlocal client
        client = token
        path = "/api/client/applications/" + application_id
        app = api("GET", path, client)
        req = next(i for i in app["requirements_plan"]["items"] if i["code"] == "CASH_FLOW")
        period = req["period"]
        descriptor = api("GET", path + "/help", client)
        selection = {key: descriptor[key] for key in ("context_id", "source_revision", "catalog_version")}
        selection.update(mode="QUESTION", detail="CONCISE", question="Зачем нужна выписка?", target_ids=[])
        advice = api("POST", path + "/help", client, selection)
        text = json.dumps(advice, ensure_ascii=False)
        assert advice["source"] == "RESPONSE_SOURCE_TEMPLATE" and "rule:REQ.CASH_FLOW.COVERAGE@1" in text
        assert period["from"] in text and period["to"] in text
        print("Published statement rule and exact dates match the real application plan", flush=True)
        fields = {"document_type": "BANK_STATEMENT", "requirement_id": req["id"],
                  "coverage_from": period["from"], "coverage_to": period["to"]}
        for index, amount in enumerate(("75.00", "75.01")):
            content = statement(period, company_inn, amount)
            key = str(uuid.uuid4())
            name = f"statement-v{index + 1}.txt"
            def send():
                return upload(base, path + "/documents", client, fields, name, content, key)
            doc = record("upload", send)
            assert send()["id"] == doc["id"]
            report_path = path + f'/documents/{doc["id"]}/analysis'
            until = time.monotonic() + 45
            while True:
                report = api("GET", report_path, client)
                if report["state"] not in ("queued", "processing"):
                    break
                if time.monotonic() > until:
                    raise AssertionError("document job did not complete")
                time.sleep(0.25)
            assert report["state"] == "ready", (report["state"], report["checks"])
            assert report["sha256"] == hashlib.sha256(content).hexdigest()
            assert all(c["status"] == "passed" for c in report["checks"])
            assert {f["key"]: f["value"] for f in report["fields"]}["credits"] == amount
            assert all(f.get("source") and f.get("raw") for f in report["fields"])
            api("GET", report_path, other, want=404)
            api("GET", report_path.replace("/client/", "/backoffice/"), analyst, want=404)
            documents[doc["id"]] = report
        print("Two uploads, idempotent replay, stored 1C totals and pre-transfer authorization passed", flush=True)

    app_id = new_application("company-llc-usn.json", company_inn, before_submit=attach)
    case = wait_case(app_id, {"MANUAL_REVIEW"})
    case_path = "/api/backoffice/applications/" + app_id
    api("POST", case_path + "/take", analyst, {}, {"If-Match": f'"{case["version"]}"', "Idempotency-Key": str(uuid.uuid4())})
    for _ in range(8):
        for doc_id, expected in documents.items():
            report = record("analyst_saved_read", lambda: api("GET", f"{case_path}/documents/{doc_id}/analysis", analyst))
            assert report == expected
    path = "/api/client/applications/" + app_id + "/help"
    for _ in range(12):
        for projection in ("full", "status"):
            endpoint = path if projection == "full" else path + "?projection=status"
            descriptor = record(projection + "_context", lambda: api("GET", endpoint, client))
            if projection == "status":
                req = {key: descriptor[key] for key in ("context_id", "source_revision", "catalog_version")}
                req.update(mode="QUESTION", detail="CONCISE", question="Какой статус заявки?", target_ids=[])
                answer = record("status_answer", lambda: api("POST", endpoint, client, req))
                assert answer["blocks"] and answer["source"] == "RESPONSE_SOURCE_TEMPLATE"
    product = api("GET", "/api/client/applications/" + app_id, client)["product_id"]
    draft = api("POST", "/api/client/applications", client, {"product_id": product},
                {"Idempotency-Key": str(uuid.uuid4())}, 201)
    api("PATCH", "/api/client/applications/" + draft["id"], client, {
        "term_months": 7, "purpose": "WORKING_CAPITAL"},
        {"If-Match": f'"{draft["version"]}"', "Content-Type": "application/merge-patch+json"})
    print("Both roles read the same revisions; full and status projections exercised", flush=True)
    browser = subprocess.run(["node", "web/scripts/advisor-dom-smoke.mjs"], check=True, cwd=root, stdout=subprocess.PIPE,
                             input=json.dumps({"applicationId": app_id, "draftId": draft["id"], "clientGateway": base,
                                               "bankGateway": bank_base, "clientToken": client, "analystToken": analyst,
                                               "evidenceDir": str(Path(output).resolve().parent) if output else None}), text=True)
    observations = json.loads(browser.stdout)
    print(json.dumps(observations), flush=True)
    if output:
        metrics = {key: {"count": len(values), "median_ms": round(statistics.median(values), 3),
                         "p95_ms": sorted(values)[(95 * len(values) + 99) // 100 - 1], "samples_ms": values}
                   for key, values in samples.items()}
        metrics["browser"] = observations
        Path(output).write_text(json.dumps(metrics, indent=2) + "\n", encoding="utf-8")
