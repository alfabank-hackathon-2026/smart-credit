"""Prepare named, signed loan journeys on the local Smart Credit demo stack."""
import argparse
import fcntl
import json
import os
import re
import subprocess
import sys
import time
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path
from tempfile import NamedTemporaryFile
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from scripts.profile_v2_docker_smoke import ROOT, PRODUCT_ID, company_fixture

LIMIT = 100_000_000
HISTORY = {"scheduled-due", "overdue", "line-expired", "full-changed", "final-scheduled"}
SINGLES = {"single-issue", "secured-issue", "single-closed"}
SECURITY = {
    "secured-issue": ("COLLATERAL", "COLLATERAL_DOCUMENT", "Залог оборудования по описи"),
    "line-guarantee": ("GUARANTEE", "GUARANTEE_AGREEMENT", "Поручительство по обязательствам кредитной линии"),
}
DATA = ROOT / ".data/servicing-demo"
CLIENT = "http://127.0.0.1:" + os.getenv("CLIENT_GATEWAY_PORT", os.getenv("GATEWAY_PORT", "8000"))
BANK = "http://127.0.0.1:" + os.getenv("BACKOFFICE_GATEWAY_PORT", "8001")


class ApiError(RuntimeError):
    def __init__(self, method, path, status, detail):
        super().__init__(f"{method} {path}: HTTP {status} {detail}")
        self.status = status


def today():
    return datetime.now(timezone.utc).date()


def money(kopecks):
    return {"amount_kopecks": kopecks, "currency": "RUB"}


def rubles(kopecks):
    units, fraction = divmod(kopecks, 100)
    number = f"{units:,}".replace(",", " ")
    return (number if fraction == 0 else f"{number},{fraction:02d}") + " ₽"


def request(method, path, token=None, body=None, headers=None, status=200, missing=False):
    url = (BANK if path.startswith("/api/backoffice/") else CLIENT) + path
    fields = dict(headers or {})
    if token:
        fields["Authorization"] = "Bearer " + token
    if body is not None and not isinstance(body, bytes):
        body = json.dumps(body).encode()
        fields.setdefault("Content-Type", "application/json")
    req = Request(url, data=body, headers=fields, method=method)
    for attempt in range(6):
        try:
            with urlopen(req, timeout=25) as response:
                if response.status != status:
                    raise RuntimeError(f"{method} {path}: HTTP {response.status} (expected {status})")
                return json.load(response)
        except HTTPError as error:
            with error:
                if missing and error.code == 404:
                    return None
                if error.code in (429, 502, 503, 504) and attempt < 5:
                    time.sleep(min(int(error.headers.get("Retry-After", "2")), 60))
                    continue
                # Auth route errors must never log credentials, tokens or response bodies.
                detail = "" if "/auth/" in path else error.read(700).decode(errors="replace")
                raise ApiError(method, path, error.code, detail) from None


def login(email, password_env):
    return request("POST", "/api/auth/login", body={"email": email, "password": os.environ[password_env]})["access_token"]


def save(path, data):
    with NamedTemporaryFile("w", dir=path.parent, delete=False) as tmp:
        json.dump(data, tmp, ensure_ascii=False, indent=2)
    os.replace(tmp.name, path)


def wait(read, predicate, label, seconds=180):
    deadline = time.monotonic() + seconds
    while True:
        value = read()
        if value and predicate(value):
            return value
        if time.monotonic() >= deadline:
            state = value.get("status") if isinstance(value, dict) else None
            raise RuntimeError(f"Тайм-аут: {label} (состояние {state})")
        time.sleep(.6)


class Journey:
    def __init__(self, profile, folder, analyst, *, client=None):
        self.profile = profile
        self.name = profile["id"]
        self.mode = "SINGLE" if self.name in SINGLES else "NON_REVOLVING_LINE"
        self.path = folder / (self.name + ".json")
        self.state = json.loads(self.path.read_text()) if self.path.exists() else {}
        self.analyst = analyst
        self.client = client or login(profile["email"], "AUTH_DEV_CLIENT_PASSWORD")
        self.me = request("GET", "/api/auth/me", self.client)
        if self.me["organization"]["inn"] != profile["inn"] or self.me["email"] != profile["email"]:
            raise ValueError("Личность демопрофиля не совпадает с каталогом")

    def record(self, key, value):
        self.state[key] = value
        save(self.path, self.state)
        return value

    def key(self, label):
        return str(uuid.uuid5(uuid.NAMESPACE_URL, f"smart-credit-demo/{self.path.parent.name}/{self.name}/{label}"))

    def post(self, label, path, token, body, status=200, version=None):
        fields = {"Idempotency-Key": self.key(label)}
        if version is not None:
            fields["If-Match"] = f'"{version}"'
        return request("POST", path, token, body, fields, status)

    def upload(self, app, doc_type, requirement=None):
        fields = {"document_type": doc_type}
        if requirement:
            fields.update(requirement_id=requirement["id"], coverage_from=requirement["period"]["from"],
                          coverage_to=requirement["period"]["to"])
        label = "document-" + fields.get("requirement_id", doc_type)
        boundary = "servicing" + self.key(label).replace("-", "")
        pieces = [f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n' for key, value in fields.items()]
        pieces.extend([f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{doc_type.lower()}.txt"\r\n',
                       f'Content-Type: text/plain\r\n\r\nУчебный документ. {self.profile["name"]}, ИНН {self.profile["inn"]}. ',
                       f'{doc_type}. {fields.get("coverage_from", "")} {fields.get("coverage_to", "")}\r\n--{boundary}--\r\n'])
        return request("POST", app + "/documents", self.client, "".join(pieces).encode(),
                       {"Content-Type": "multipart/form-data; boundary=" + boundary, "Idempotency-Key": self.key(label)}, 201)["id"]

    def ensure_company(self):
        path = "/api/client/company"
        profile = company_fixture("company-llc-usn.json", today())
        profile.update(inn=self.profile["inn"], name=self.profile["name"])
        for attempt in range(3):
            current = request("GET", path, self.client, missing=True)
            if current and all(current["profile"].get(k) == v for k, v in profile.items()):
                return
            fields = {"If-Match": f'"{current["version"]}"'} if current else {}
            try:
                request("PUT", path, self.client, profile, fields)
                return
            except ApiError as error:
                if error.status not in (409, 412) or attempt == 2:
                    raise

    def originate(self, *, stop_at_offer=False):
        app_id = self.state.get("application_id")
        if app_id and request("GET", f"/api/client/applications/{app_id}", self.client, missing=True) is None:
            self.state = {}  # The local stack's volumes may have been recreated.
            app_id = None
        if not app_id:
            self.ensure_company()
            draft = self.post("create", "/api/client/applications", self.client, {"product_id": PRODUCT_ID}, 201)
            app_id = self.record("application_id", draft["id"])
        app = "/api/client/applications/" + app_id
        case = "/api/backoffice/applications/" + app_id
        current = request("GET", app, self.client)
        security = None
        if self.name in SECURITY:
            kind, doc_type, description = SECURITY[self.name]
            security = {"kind": kind, "description": description}
        if current["status"] == "DRAFT":
            securities = []
            if security:
                doc_id = self.upload(app, doc_type)
                provider = "ООО «Опора поставок»" if kind == "GUARANTEE" else self.profile["name"]
                securities = [dict(security, provider_name=provider, document_ids=[doc_id])]
                current = request("GET", app, self.client)
            form = {"amount": money(LIMIT), "term_months": 12, "purpose": "WORKING_CAPITAL",
                    "purpose_description": f'{self.profile["number"]}. {self.profile["title"]} ({self.path.parent.name})',
                    "credit_request": {"financing_mode": self.mode, "securities": securities}}
            request("PATCH", app, self.client, form, {"If-Match": f'"{current["version"]}"',
                                                     "Content-Type": "application/merge-patch+json"})
            self.post("submit", app + "/submit", self.client, {})
        deadline = time.monotonic() + 240
        handled = set()
        while time.monotonic() < deadline:
            current = request("GET", app, self.client)
            if current.get("loan_id"):
                if self.state.get("loan_id") != current["loan_id"]:
                    self.record("loan_id", current["loan_id"])
                return current["loan_id"]
            actions = current["allowed_actions"]
            if current["status"] in ("REJECTED", "CLOSED"):
                raise RuntimeError(f"Заявка {app_id}: {current['status']}, {current.get('public_reason')}")
            if stop_at_offer and ("ACCEPT_OFFER" in actions or "SIGN" in actions):
                return current["offer"]["id"]
            if "SIGN" in actions and "sign" not in handled:
                self.post("sign", app + "/sign", self.client, {"offer_id": current["offer"]["id"]}, 202)
                handled.add("sign")
            elif "ACCEPT_OFFER" in actions and "accept" not in handled:
                self.post("accept", app + "/offer/accept", self.client, {"offer_id": current["offer"]["id"]}, 202)
                handled.add("accept")
            elif current["status"] == "NEEDS_INFO" and current.get("info_request"):
                info = current["info_request"]
                if info["id"] not in handled:
                    docs = [self.upload(app, req["accepted_document_types"][0], req)
                            for req in info["requirements"] if req["kind"] == "DOCUMENT"]
                    self.post("info-" + info["id"], app + "/info", self.client,
                              {"request_id": info["id"], "document_ids": docs}, 202)
                    handled.add(info["id"])
            else:
                bank = request("GET", case, self.analyst, missing=True)
                if bank and bank["status"] == "MANUAL_REVIEW":
                    if not bank.get("assignee_id"):
                        bank = self.post("take", case + "/take", self.analyst, {}, version=bank["version"])
                    terms = {"financing_mode": self.mode, "repayment_method": "DIFFERENTIATED",
                             "interest_day_count": "ACT_365_FIXED",
                             "security_requirements": [security] if security else []}
                    if self.mode != "SINGLE":
                        days = {"line-expired": -1, "final-scheduled": -2}.get(self.name, 1 if self.name in HISTORY else 30)
                        terms["drawdown_deadline"] = (today() + timedelta(days=days)).isoformat()
                    assessment = request("GET", case + "/assessment", self.analyst)
                    if assessment["freshness"] == "PENDING":
                        time.sleep(.65)
                        continue
                    if assessment["freshness"] != "CURRENT" or not assessment["assessment"]:
                        reasons = (bank.get("requirements_plan") or {}).get("reason_codes") or bank.get("triggered_rules") or []
                        reason = ", ".join(reasons) or assessment["freshness"]
                        raise RuntimeError(f"Заявка {app_id}: нет актуальной оценки ({reason}). "
                                           "Откройте дело аналитика и уточните данные перед подготовкой оферты.")
                    schedule = next((c["schedule"] for c in assessment["assessment"]["candidates"]
                                     if c["product_id"] == PRODUCT_ID and c["schedule"]["amount_kopecks"] == LIMIT
                                     and c["schedule"]["term_months"] == 12), None)
                    if not schedule:
                        raise RuntimeError("У банка нет действующего расчётного варианта на 1 000 000 ₽ и 12 месяцев")
                    self.record("rate_bps", schedule["rate_bps"])
                    self.post("decision", case + "/decision", self.analyst, {"outcome": "APPROVE",
                              "comment": self.profile["title"], "offer": {"product_id": PRODUCT_ID, "amount": money(LIMIT),
                              "term_months": 12, "rate_bps": schedule["rate_bps"], "credit_terms": terms}}, version=bank["version"])
            time.sleep(.65)
        raise RuntimeError(f"Заявка {app_id}: ожидание подписания, последний статус {current['status']}")

    def operation(self, label, resource, body, outcome):
        client = f'/api/client/loans/{self.state["loan_id"]}'
        bank = client.replace("/client/", "/backoffice/")
        memo = self.state.get(label, {})
        if not memo:
            memo = self.record(label, {"version": request("GET", client, self.client)["version"], "body": body})
        if "id" not in memo:
            cmd = self.post(label, client + "/" + resource, self.client, memo["body"], 202, memo["version"])
            memo["id"] = cmd["id"]
            self.record(label, memo)
        def find(base, token):
            return next((i for i in request("GET", base + "/" + resource + "?limit=100", token)["items"]
                         if i["id"] == memo["id"]), None)
        pending = wait(lambda: find(bank, self.analyst), lambda _: True, label)
        if pending["status"] == "PENDING":
            version = request("GET", bank, self.analyst)["version"]
            self.post(label + "-decision", f'{bank}/{resource}/{memo["id"]}/decision', self.analyst,
                      {"outcome": outcome}, version=version)
        result = wait(lambda: find(client, self.client), lambda i: i["status"] != "PENDING", label)
        if result["status"] not in ("DISBURSED", "POSTED"):
            raise RuntimeError(f'{label}: {result["status"]} {result.get("public_reason")}')

    def prepare(self):
        loan_id = self.originate()
        if self.state.get("ready"):
            if "initial_version" not in self.state:
                loan, _ = self.verify()
                if self.matches_start(loan):
                    self.check_initial_history(loan)
                    self.record("initial_version", loan["version"])
            return
        client = f"/api/client/loans/{loan_id}"
        read = lambda: request("GET", client, self.client, missing=True)
        wait(read, lambda loan: self.name not in ("single-issue", "single-closed")
             or loan["total_disbursed"]["amount_kopecks"] == LIMIT, "выдача после подписи")
        if self.name in HISTORY:
            subprocess.run([str(DATA / "fixture"), "-scenario", self.name, "-application", self.state["application_id"]], check=True)
        if self.name in ("line-funded", "line-repaid"):
            self.operation("draw-1", "tranche-requests", {"amount": money(30_000_000)}, "APPROVE")
        if self.name == "line-funded":
            self.operation("draw-2", "tranche-requests", {"amount": money(20_000_000)}, "APPROVE")
        if self.name in ("single-closed", "line-repaid"):
            loan = read()
            total = loan["principal_outstanding"]["amount_kopecks"] + loan["accrued_interest"]["amount_kopecks"]
            self.operation("repay", "repayments", {"kind": "EARLY_FULL", "amount": money(total)}, "CONFIRM")
        loan = wait(read, self.matches_start, self.name + " — исходное состояние")
        self.check_initial_history(loan)
        self.record("initial_version", loan["version"])
        self.record("ready", True)

    def matches_start(self, loan):
        drawn, principal = (loan[k]["amount_kopecks"] for k in ("total_disbursed", "principal_outstanding"))
        expected = {"single-issue": (LIMIT, LIMIT), "secured-issue": (0, 0), "line-open": (0, 0), "line-guarantee": (0, 0),
                    "line-funded": (50_000_000, 50_000_000), "single-closed": (LIMIT, 0), "line-repaid": (30_000_000, 0)}
        if (drawn, principal) != expected.get(self.name, (30_000_000, 30_000_000)):
            return False
        if self.name in SECURITY:
            return any(s["status"] == "PENDING" and s["kind"] == SECURITY[self.name][0] and s.get("document_ids")
                       for s in loan["securities"])
        if self.name == "scheduled-due":
            return (loan.get("next_payment") or {}).get("due_date") == today().isoformat()
        if self.name == "line-expired":
            return loan["terms"]["drawdown_deadline"] < today().isoformat()
        if self.name == "final-scheduled":
            return loan["maturity_date"] <= today().isoformat() and loan["available_limit"] == money(0)
        status = {"overdue": "OVERDUE", "single-closed": "CLOSED", "line-repaid": "REPAID"}.get(self.name)
        return not status or loan["status"] == status

    def check_initial_history(self, loan):
        base = f'/api/client/loans/{loan["id"]}'
        def rows(resource):
            return request("GET", f"{base}/{resource}?limit=100", self.client)["items"]
        tranches = rows("tranche-requests")
        payments = rows("repayments")
        ledger = rows("transactions")
        def entries(items, key, value):
            return sorted(i["amount"]["amount_kopecks"] for i in items if i[key] == value)
        drawn = {
            "single-issue": [LIMIT], "secured-issue": [], "line-open": [], "line-guarantee": [],
            "line-funded": [20_000_000, 30_000_000], "single-closed": [LIMIT],
        }.get(self.name, [30_000_000])
        pending = [LIMIT] if self.name == "secured-issue" else []
        rejected = [5_000_000] if self.name == "line-expired" else []
        repaid = {"single-closed": [LIMIT], "line-repaid": [30_000_000]}.get(self.name, [])
        payoff = [30_000_000] if self.name == "full-changed" else []
        if (entries(tranches, "status", "DISBURSED") != drawn or entries(ledger, "kind", "DISBURSEMENT") != drawn
                or entries(tranches, "status", "PENDING") != pending or entries(tranches, "status", "REJECTED") != rejected
                or entries(payments, "status", "POSTED") != repaid or entries(ledger, "kind", "REPAYMENT") != repaid
                or entries(payments, "status", "PENDING") != payoff):
            raise RuntimeError("Стартовые запросы и проводки расходятся с описанием профиля")
        if self.name == "full-changed" and not (payments[0]["kind"] == "EARLY_FULL" and loan["accrued_interest"]["amount_kopecks"] > 0):
            raise RuntimeError("Для проверки изменения долга нужен вчерашний запрос и начисленные проценты")
        if self.name == "final-scheduled":
            schedule = rows("schedule")
            final = max(schedule, key=lambda item: item["due_date"])
            if (len(schedule) != 12 or final["due_date"] != loan["maturity_date"]
                    or final["principal_due"] != loan["principal_outstanding"]
                    or final["interest_due"] != loan["accrued_interest"]):
                raise RuntimeError("Последняя строка не покрывает оставшийся долг и проценты")
        available = 0 if self.mode == "SINGLE" or self.name in ("line-expired", "final-scheduled") else LIMIT - sum(drawn)
        if loan["available_limit"] != money(available):
            raise RuntimeError("Свободный лимит расходится с описанием профиля")

    def verify(self):
        app = self.state["application_id"]
        lid = self.state["loan_id"]
        audit = request("GET", f"/api/backoffice/applications/{app}/audit?limit=100", self.analyst)["items"]
        confirmations = [a for a in audit if a["action"] in ("OfferAccepted", "CONTRACT_SIGNED")
                         and a.get("actor_id") == self.me["id"] and a["actor_type"] == "CLIENT"]
        if [a["action"] for a in confirmations] != ["OfferAccepted", "CONTRACT_SIGNED"]:
            raise RuntimeError("В журнале клиента не найдены принятие оферты и последующая подпись")
        if request("GET", "/api/client/applications/" + app, self.client).get("loan_id") != lid:
            raise RuntimeError("Заявка клиента не ссылается на ожидаемый договор")
        client = f"/api/client/loans/{lid}"
        fields = ("org_id", "application_id", "version", "status", "principal_outstanding", "total_disbursed",
                  "available_limit", "accrued_interest", "overdue_principal", "overdue_interest")
        def read_pair():
            loan = request("GET", client, self.client)
            bank = request("GET", client.replace("/client/", "/backoffice/"), self.analyst)
            return loan, bank
        loan, _ = wait(read_pair, lambda pair: all(pair[0][k] == pair[1][k] for k in fields),
                       "синхронизация кредитов клиента и банка", seconds=45)
        if (loan["org_id"] != self.me["organization"]["id"] or loan["application_id"] != app or
                loan["terms"]["financing_mode"] != self.mode or loan["rate_bps"] != self.state.get("rate_bps", loan["rate_bps"])
                or loan["limit_amount"] != money(LIMIT)):
            raise RuntimeError("Стороны или условия подписанного договора расходятся с каталогом")
        return loan, confirmations[-1]["occurred_at"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--verify", action="store_true", help="read current contracts without changing portfolios")
    args = parser.parse_args()
    run = os.environ.get("DEMO_RUN") or today().isoformat()
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_-]{0,62}", run):
        parser.error("DEMO_RUN: 1–63 ASCII letters, digits, hyphens or underscores")
    folder = DATA / run
    if args.verify and not folder.exists():
        parser.error(f"Нет подготовленного набора {run}")
    folder.mkdir(parents=True, exist_ok=True)
    profiles = json.loads((ROOT / "pkg/demodata/servicing.json").read_text())
    web = "http://localhost:" + os.environ.get("WEB_PORT", "3000")
    lines = [f"# Договоры для показа · {run}", "", f"Войдите как клиент и аналитик в разных окнах. [Вход]({web}/login).",
             "", f"Остатки на {today().isoformat()} по UTC. Перед операцией сверьте сумму в карточке кредита. "
             "[Сценарии и контрольные суммы](../../../docs/SERVICING_DEMO.md).",
             "", "| Профиль | Компания и вход | Подпись клиента (UTC) | Долг с процентами | Доступный лимит | Заявка | Кредит | У аналитика |",
             "|---|---|---|---:|---:|---|---|---|"]
    with (folder / ".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        analyst = login("analyst@smart-credit.test", "AUTH_DEV_ANALYST_PASSWORD")
        for profile in profiles:
            label = f'{profile["number"]} · {profile["title"]}'
            print(label, flush=True)
            journey = Journey(profile, folder, analyst)
            if not args.verify:
                journey.prepare()
            if not journey.state.get("ready"):
                raise RuntimeError("Профиль ещё не подготовлен")
            loan, signed = journey.verify()
            at_start = (journey.state.get("initial_version") == loan["version"] and journey.matches_start(loan))
            if at_start:
                journey.check_initial_history(loan)
            print("  Подпись подтверждена · " + ("исходное состояние" if at_start else "договор изменился после подготовки"), flush=True)
            app, lid = loan["application_id"], loan["id"]
            debt = loan["principal_outstanding"]["amount_kopecks"] + loan["accrued_interest"]["amount_kopecks"]
            lines.append(f'| {label} | {profile["name"]} · {profile["email"]} | {signed} | {rubles(debt)} | '
                         f'{rubles(loan["available_limit"]["amount_kopecks"])} | '
                         f'[Заявка]({web}/cabinet/applications/{app}) | [Кредит]({web}/cabinet/loans/{lid}) | '
                         f'[Дело]({web}/bank/cases/{app}) · [Кредит]({web}/bank/loans/{lid}) |')
        with NamedTemporaryFile("w", dir=folder, delete=False) as tmp:
            tmp.write("\n".join(lines) + "\n")
        os.replace(tmp.name, folder / "README.md")
    print(f"Проверены договоры и подписи: {len(profiles)}. Карта для показа: {folder / 'README.md'}")


if __name__ == "__main__":
    try:
        main()
    except (RuntimeError, ValueError, OSError, subprocess.CalledProcessError) as err:
        sys.exit(str(err))
