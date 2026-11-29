import { askAssistant } from "./support";
import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { agreeingPaymentDocument, paymentDocuments, servePayments } from "./fixtures/payment-review";
import type { BankCase, DocumentMetadata, ScoreResult } from "../src/api/types";

const id = "00000000-0000-4000-8000-000000000001";
const product = "00000000-0000-4000-8000-000000000002";
const document = "00000000-0000-4000-8000-000000000003";
const employee = "00000000-0000-4000-8000-000000000004";
const rub = (amount_kopecks: number) => ({ currency: "RUB", amount_kopecks });
const date = new Date().toISOString();
const validUntil = new Date(Date.now() + 86_400_000).toISOString();

test("a slow case opens its assistant only when the case context is available", async ({ page }) => {
  await dossier(page);
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route(url => url.pathname === `/api/backoffice/applications/${id}`, async route => {
    await gate;
    await route.fallback();
  });
  await page.reload();
  const trigger = page.getByRole("button", { name: "Помощник", exact: true });
  const chat = page.getByRole("dialog", { name: "Помощник" });
  try {
    await expect(trigger).toBeDisabled();
    await expect(trigger).toHaveAttribute("aria-busy", "true");
    await expect(page.getByPlaceholder("Вопрос о кабинете")).toHaveCount(0);
  } finally {
    release();
  }
  await trigger.click();
  await expect(chat.getByPlaceholder("Вопрос по делу")).toBeVisible();
  await expect(chat.getByRole("button", { name: "Что делать дальше?" })).toBeEnabled();
});

test("analyst carries document review and an independent product answer from the cabinet into the case", async ({ page }) => {
  const state = await dossier(page, { documents: paymentDocuments });
  const reads = await servePayments(page, `/api/backoffice/applications/${id}/documents`, "385000000001", "employee-session");
  const general = "По выписке банк смотрит обороты за нужный период.";
  const prompt = "Проверь документы и объясни, зачем банку выписка.";
  await page.route(url => url.pathname === "/api/backoffice/applications", route => route.fulfill({ json: {
    items: [{ id, product_id: product, company_name: "Тест", created_at: date, requested_amount: rub(10000000), status: "MANUAL_REVIEW", version: 3 }],
  } }));
  await page.route(url => url.pathname === "/api/backoffice/help", route => {
    expect(route.request().postDataJSON()).toEqual({ question: prompt });
    return route.fulfill({ json: { parts: [
      { kind: "application", question: "Проверь документы", text: "" },
      { kind: "answer", question: "Зачем банку выписка?", text: general },
    ] } });
  });
  await page.goto("/bank");
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const chat = page.getByRole("dialog", { name: "Помощник" });
  await askAssistant(chat, prompt);
  await expect(page).toHaveURL("/bank/cases/" + id);
  await expect(chat.getByText(general)).toBeVisible();
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toBeVisible();
  expect(reads).toEqual([]);
  expect(state.help).toEqual([]);
  expect(state.commands).toEqual([]);
});

test("an unavailable attachment keeps the analyst chat open and can be checked again", async ({ page }) => {
  const state = await dossier(page, { documents: paymentDocuments });
  const base = `/api/backoffice/applications/${id}/documents`;
  const reads = await servePayments(page, base, "385000000001", "employee-session");
  const unavailable = paymentDocuments[1];
  let denied = false;
  await page.route(url => url.pathname === `${base}/${unavailable.id}/analysis`, route => denied
    ? route.fulfill({ status: 404, json: { status: 404, code: "DOCUMENT_NOT_FOUND", title: "Документ недоступен" } })
    : route.fallback());
  await page.reload();
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const chat = page.getByRole("dialog", { name: "Помощник" });
  await askAssistant(chat, "Проверь документы");
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toBeVisible();
  await chat.getByRole("button", { name: "Перенести в форму запроса" }).click();
  await expect(page.locator("#d-msg")).toHaveValue(/№118/u);
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  denied = true;
  await askAssistant(chat, "Проверь документы");
  await expect(chat.getByText("Документ недоступен", { exact: true }).last()).toBeVisible();
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toHaveCount(0);
  await expect(chat.getByText(/Демо Восток/)).toHaveCount(0);
  const accessibleFile = chat.getByText("Данные из 01-control.txt", { exact: true });
  await accessibleFile.click();
  await expect(accessibleFile.locator("..").getByText("Проверка завершена", { exact: true })).toBeVisible();
  await expect(page.locator("#d-msg")).toHaveCount(0);
  denied = false;
  await chat.getByRole("button", { name: "Повторить проверку" }).click();
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toBeVisible();
  expect(reads).toHaveLength(0);
  expect(state.commands).toHaveLength(0);
});

test("analyst sees the statement balance and existing profit request before opening extracted fields", async ({ page }) => {
  const reviewText = await readFile(new URL("../../demo/jury-documents/03_llc_liquidation/bank_statement.txt", import.meta.url), "utf8");
  const statement = {
    id: document, sha256: "a".repeat(64), file_name: "bank_statement.txt", document_type: "BANK_STATEMENT" as const,
    content_type: "text/plain", size_bytes: Buffer.byteLength(reviewText), uploaded_at: date,
  };
  const state = await dossier(page, {
    documents: [statement], reviewText, companyName: "ООО «Закрывающаяся мастерская»", needsInfo: true,
    infoRequest: { id: product, created_at: date, message: "Дополните данные заявки.", required_fields: ["COMPANY_PROFIT_12M"], required_document_types: [] },
  });
  await page.route(url => url.pathname.endsWith(`/documents/${document}/analysis`), route => route.fulfill({ json: {
    document_id: document, sha256: statement.sha256, profile_version: "statement-checks-v2", state: "not_analyzed",
    revision: 0, fields: [], checks: [],
  } }));
  await page.reload();
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  await askAssistant(page, "Проверь документы");
  const answer = page.getByLabel("Результат проверки документов");
  await expect(answer.getByText(/остаток сходится/iu).first()).toBeVisible();
  await expect(answer).toContainText(/2\s900\s000\s₽/u, { useInnerText: true });
  await expect(answer).toContainText(/прибыль за 12 месяцев/iu, { useInnerText: true });
  await expect(answer).toContainText(/операци[ий]|платеж[ией]/iu, { useInnerText: true });
  await expect(answer).not.toContainText(/statement-checks-v2|результата проверки пока нет/iu);
  await expect(answer.getByText("Черновик запроса клиенту", { exact: true })).toHaveCount(0);
  await expect(answer.getByText(/Валюта: RUB/u)).not.toBeVisible();
  await answer.getByRole("link", { name: "bank_statement.txt · строки 15–18" }).click();
  await expect(answer).toContainText("Исходящий остаток: 2900000.00", { useInnerText: true });
  await answer.getByRole("link", { name: "Открыть запрос банка" }).click();
  await expect(page.locator("#requirements")).toBeFocused();
  expect(state.commands).toHaveLength(0);
});

test("analyst follows both payment rows and transfers one unsent, editable request", async ({ page }) => {
  const state = await dossier(page, { documents: paymentDocuments });
  const reads = await servePayments(page, `/api/backoffice/applications/${id}/documents`, "385000000001", "employee-session");
  await page.reload();
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const chat = page.getByRole("dialog", { name: "Помощник" });
  await askAssistant(chat, "Проверь документы");
  const draft = chat.getByText("Черновик запроса клиенту", { exact: true });
  await expect(draft).toHaveCount(1);
  const answer = chat.getByLabel("Результат проверки документов");
  const visibleText = await answer.innerText();
  expect(visibleText.indexOf("Что стоит уточнить")).toBe(0);
  expect(visibleText.indexOf("Черновик запроса клиенту")).toBeLessThan(visibleText.indexOf("Данные из 01-control.txt"));
  const block = draft.locator("..");
  await expect(block).toContainText(/№101.*№118/su);
  expect(reads).toHaveLength(0);
  await block.getByRole("link", { name: "01-control.txt · строка 15" }).click();
  await expect(block.locator("mark")).toHaveText("Номер=101");
  await expect(block.locator("mark")).toBeFocused();
  expect(reads).toEqual([paymentDocuments[0].id]);
  expect(state.commands).toHaveLength(0);
  await block.getByRole("button", { name: "Перенести в форму запроса" }).click();
  const form = page.getByRole("group", { name: "Что запросить" });
  await expect(page.locator("#d-msg")).toHaveValue(/№101.*№118/su);
  await form.getByRole("link", { name: "10-changed-payment.txt · строка 15" }).click();
  await expect(form.locator("mark")).toHaveText("Номер=118");
  expect(reads).toEqual(paymentDocuments.map(d => d.id));
  expect(state.commands).toHaveLength(0);
  await page.locator("#d-msg").fill("Подтвердите платёж №118 по оригиналу банка.");
  await page.locator("#d-comment").fill("Проверены строки 15 в обеих версиях.");
  expect(state.commands).toHaveLength(0);
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(JSON.parse(state.commands[0].body!).info_request.message).toBe("Подтвердите платёж №118 по оригиналу банка.");
});

test("analyst sees a resolved payment query after a submitted reply and a manual-review reload", async ({ page }) => {
  const state = await dossier(page, { documents: [...paymentDocuments, agreeingPaymentDocument] });
  let submitted = false;
  await servePayments(page, `/api/backoffice/applications/${id}/documents`, "385000000001", "employee-session", () => submitted);
  const chat = page.getByRole("dialog", { name: "Помощник" });
  const reviewAfterReload = async () => {
    await page.reload();
    await page.getByRole("button", { name: "Помощник", exact: true }).click();
    await askAssistant(chat, "Проверь документы");
  };
  await reviewAfterReload();
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toBeVisible();
  submitted = true;
  await reviewAfterReload();
  await expect(chat.getByText(/Актуальная версия подтверждена ответом «11-agreeing-copy.txt»/u).first()).toBeVisible();
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toHaveCount(0);
  expect(state.commands).toHaveLength(0);
});

// A real one-page PDF lets the browser exercise its PDF viewer as well as download.
function documentPDF() {
  const stream = "BT /F1 12 Tf 30 100 Td (Bank document) Tj ET\n";
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
    `<< /Length ${Buffer.byteLength(stream)} >>\nstream\n${stream}endstream`,
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
  ];
  let pdf = "%PDF-1.4\n";
  const offsets = objects.map((object, index) => {
    const offset = Buffer.byteLength(pdf);
    pdf += `${index + 1} 0 obj\n${object}\nendobj\n`;
    return offset;
  });
  const xref = Buffer.byteLength(pdf);
  pdf += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
  pdf += offsets.map(offset => `${String(offset).padStart(10, "0")} 00000 n \n`).join("");
  pdf += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return Buffer.from(pdf);
}

async function dossier(page: Page, options: { documents?: DocumentMetadata[]; reviewText?: string; needsInfo?: boolean; infoRequest?: BankCase["info_request"]; companyName?: string; assigned?: boolean; planned?: boolean; bureauTimeout?: boolean; stalePeriod?: boolean; additionalProfileIssues?: boolean; submissionChannel?: "DIRECT" | "AGENT"; audit?: Record<string, unknown>[]; score?: ScoreResult } = {}) {
  if (page.url() !== "about:blank") {
    // Stop the previous case's background requests before replacing its API routes.
    await page.goto("about:blank");
    await page.unrouteAll({ behavior: "wait" });
  }
  const base = "/api/backoffice/applications/" + id;
  const state = {
    status: options.needsInfo ? "NEEDS_INFO" : "MANUAL_REVIEW", version: 3,
    commands: [] as { path: string; version: string; key: string; body: string | null }[],
    taken: false, bureauAvailable: !options.bureauTimeout,
    help: [] as Record<string, unknown>[], revision: 1, downloads: 0, documentQueries: [] as string[],
  };
  const application = {
    id, submission_channel: options.submissionChannel, info_request: options.infoRequest, company: { name: options.companyName ?? "ИП Тест", inn: "385000000001", okved: "62", registered_at: "2020-01-01" },
    score: options.score,
    product_id: product, product_name: "Кредитная линия", product_version: 1,
    application: { purpose: "WORKING_CAPITAL", term_months: 12, amount: rub(10000000), document_types: ["COLLATERAL_DOCUMENT"],
      credit_request: { financing_mode: "NON_REVOLVING_LINE", securities: [] } },
    ...(options.planned ? { requirements_plan: { policy_version: "sme-profile-v1", reference_date: "2026-01-01",
      route: "STANDARD", reason_codes: [], items: [
        { id: "collateral", kind: "DOCUMENT", label: "Подтверждение залога", status: "PROVIDED", required_at: "SUBMIT", document_ids: [document], accepted_document_types: ["COLLATERAL_DOCUMENT"] },
        { id: "profit", kind: "FIELD", label: "Уточнение прибыли", status: "PROVIDED", required_at: "ASSESSMENT", document_ids: [], accepted_document_types: [] },
      ] } } : {}),
    ...(options.stalePeriod && {
      triggered_rules: ["FINANCIAL_PERIOD_UNSUPPORTED"],
      requirements_plan: { policy_version: "sme-profile-v1", reference_date: "2026-11-29", route: "MANUAL_REVIEW",
        reason_codes: ["FINANCIAL_PERIOD_UNSUPPORTED", ...(options.additionalProfileIssues ? ["DEBT_DATE_STALE", "TAX_REGIME_REQUIRES_REVIEW"] : [])], items: [
          ["financial_period", "Финансовый период"], ["revenue_12m", "Выручка"], ["profit_12m", "Прибыль"],
          ...(options.additionalProfileIssues ? [["obligations_as_of", "Дата остатка"], ["obligations", "Остаток долгов"], ["tax_periods", "Налоговые режимы"], ["legal_form", "Организационная форма"]] : []),
        ].map(([key, label]) => ({ id: "company_" + key, field_path: "company." + key, label, kind: "FIELD",
          required_at: "SUBMIT", status: "PROVIDED", document_ids: [], accepted_document_types: [] })) },
    }),
    documents: options.documents ?? [{ id: document, sha256: "a".repeat(64), file_name: options.reviewText ? "Залог.txt" : "Залог.pdf", requirement_id: options.planned ? "collateral" : undefined, document_type: "COLLATERAL_DOCUMENT", content_type: options.reviewText ? "text/plain" : "application/pdf", size_bytes: options.reviewText ? Buffer.byteLength(options.reviewText) : documentPDF().length, uploaded_at: date }],
    assignee_id: options.assigned === false ? product : employee, created_at: date, updated_at: date,
  };
  const assessment = {
        assessment_id: "assessment-1", status: "READY_FOR_CONFIRMATION", as_of: date, valid_until: validUntil,
        checks: { codes: [], sources: [{
          id: "registry-check", kind: "REGISTRY", role: "BORROWER", status: "SUCCESS", conclusion: "CLEAR",
          match: "EXACT", subject_id: "7707083893", valid_until: validUntil,
          provenance: { source_ref: "demo:REGISTRY:7707083893", observed_at: date },
        }], conclusion: "CLEAR" },
        risk: { factors: [], score: 730, grade: "B", status: "ASSESSED" },
        candidates: [{ candidate_id: "candidate", product_id: product, product_name: "Кредитная линия", valid_until: validUntil, uncovered_need_kopecks: 0,
          schedule: { amount_kopecks: 10000000, term_months: 12, rate_bps: 1400, payment_kopecks: 897871, total_payment_kopecks: 10774452, total_interest_kopecks: 774452 },
          base_coverage_bps: 20000, stress_coverage_bps: 15000 }],
      };
  const snapshot = () => ({ ...application, status: state.status, version: state.version, audit_version: state.version,
    ...(options.bureauTimeout && {
      assignee_id: state.taken ? employee : undefined, recommendation: "MANUAL_REVIEW", triggered_rules: ["MANUAL_REVIEW"],
      checks: { company_status: "ACTIVE", total_debt: rub(0), overdue_count_12m: 0, max_overdue_days: 0,
        bureau_error: state.bureauAvailable ? null : "BUREAU_TIMEOUT" },
    }),
    allowed_actions: state.status === "MANUAL_REVIEW" && options.assigned !== false
      ? ["VIEW", options.bureauTimeout && !state.taken ? "TAKE" : "DECIDE"] : ["VIEW"] });
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (path === "/api/auth/refresh") return route.fulfill({ json: { access_token: "employee-session" } });
    if (path === "/api/auth/me") return route.fulfill({ json: { id: employee, role: "ADMIN", full_name: "Администратор", email: "user@example.test", can_submit: false } });
    if (path === "/api/backoffice/products") return route.fulfill({ json: { items: [{ id: product, name: "Кредитная линия", financing_modes: ["SINGLE", "NON_REVOLVING_LINE"], security_kinds: ["COLLATERAL", "GUARANTEE"] }] } });
    if (path === base) return route.fulfill({ json: snapshot() });
    if (options.bureauTimeout && path === base + "/take" && req.method() === "POST") {
      expect(req.headers()["if-match"]).toBe('"' + state.version + '"');
      state.taken = true;
      state.version++;
      return route.fulfill({ json: snapshot() });
    }
    if (path === base + "/audit") return route.fulfill({ json: { items: options.audit ?? [] } });
    if (path === base + "/documents/" + document + "/content") {
      expect(req.headers().authorization).toBe("Bearer employee-session");
      state.downloads++;
      state.documentQueries.push(new URL(req.url()).searchParams.get("download") ?? "false");
      return route.fulfill(options.reviewText ? { body: options.reviewText, contentType: "text/plain; charset=utf-8" } : { body: documentPDF(), contentType: "application/pdf" });
    }
    if (options.bureauTimeout && path === base + "/assessment" && !state.bureauAvailable) {
      return route.fulfill({ json: { version: state.version, case_status: state.status, freshness: "STALE", assessment: {
        ...assessment, status: "MANUAL_REVIEW", candidates: [], risk: { status: "NOT_RUN", factors: [] },
        checks: { codes: ["SOURCE_UNAVAILABLE", "CREDIT_HISTORY_INCOMPLETE"], conclusion: "REVIEW",
          sources: [...assessment.checks.sources, { ...assessment.checks.sources[0], id: "bureau", kind: "CREDIT_HISTORY", status: "UNAVAILABLE", conclusion: "REVIEW" }] },
      } } });
    }
    if (path === base + "/assessment") return route.fulfill({ json: {
      version: state.version, case_status: state.status, ...(options.stalePeriod ? { freshness: "NOT_RUN" } : { freshness: "CURRENT", assessment }),
    } });
    if (path === base + "/assessments") return route.fulfill({ json: { limit: 20, items: [{ ...assessment, assessment_id: "archived-calculation" }] } });
    if (path === base + "/help") {
      if (req.method() === "GET") return route.fulfill({ json: {
        catalog_version: "smart-credit-help-v1", context_id: "ctx" + state.revision, source_revision: "rev" + state.revision,
        targets: [{ id: "field-1", kind: "TARGET_KIND_REQUIREMENT", label: "Выручка" }, { id: "field-2", kind: "TARGET_KIND_REQUIREMENT", label: "Прибыль" }],
      } });
      state.help.push(req.postDataJSON());
      if (state.help.length === 1) {
        state.revision++;
        return route.fulfill({ status: 409, json: { type: "about:blank", title: "CONTEXT_STALE", code: "CONTEXT_STALE", status: 409 } });
      }
      return route.fulfill({ json: {
        source: "RESPONSE_SOURCE_TEMPLATE", blocks: [{ items: [{ text: "Ответ по выбранному полю." }] }],
        actions: [{ id: "timeline", kind: "ACTION_KIND_OPEN_TIMELINE", label: "Открыть историю дела" }],
      } });
    }
    if ([base + "/decision", base + "/recheck"].includes(path)) {
      state.commands.push({ path, version: req.headers()["if-match"], key: req.headers()["idempotency-key"], body: req.postData() });
      if (state.commands.length === 1 && path.endsWith("/decision")) return route.abort();
      state.version++;
      state.status = path.endsWith("/recheck") ? "VALIDATION" : "OFFER";
      return route.fulfill({ status: path.endsWith("/recheck") ? 202 : 200, json: path.endsWith("/recheck") ? { assessment_generation: 2 } : snapshot() });
    }
    return route.fulfill({ status: 404, json: {} });
  });
  await page.goto("/bank/cases/" + id);
  return state;
}

test("risk score shows the bank's category and discloses the inclusive ranges on a narrow screen", async ({ page }) => {
  const score: ScoreResult = {
    assessment_status: "ASSESSED", score: 650, grade: "B", reasons: [], data_issues: [],
    model_version: "v1", feature_schema_version: "v1",
  };
  await page.setViewportSize({ width: 375, height: 812 });
  await dossier(page, { score });
  const toggle = page.locator("summary").filter({ hasText: "Шкала категорий" });
  const scale = page.getByRole("table", { name: "Чем выше балл, тем ниже риск" });
  await expect(toggle).toContainText("650 из 1000 баллов");
  await expect(toggle).toContainText("Оферта после проверки");
  await expect(page.getByText("Сведения о скоринге")).toHaveCount(0);
  await expect(scale).toBeHidden();
  await toggle.press("Enter");
  await expect(scale.locator('[aria-current="true"]')).toContainText("650–799");
  await expect(scale.getByRole("row")).toHaveCount(6);
  expect(await scale.evaluate(el => el.getBoundingClientRect().right <= innerWidth)).toBe(true);
  await toggle.press("Space");
  await expect(scale).toBeHidden();
  await dossier(page, { score: { ...score, score: 0, grade: "E" } });
  await expect(toggle).toContainText("0 из 1000 баллов");
  await expect(toggle).toContainText("Отказ");
  await dossier(page, { score: {
    assessment_status: "INSUFFICIENT_DATA", reasons: [], model_version: "v1", feature_schema_version: "v1",
    data_issues: [{ code: "MISSING_VALUE", field_path: "features.revenue_12m" }],
  } });
  await expect(page.getByText("Нет данных по показателю «выручка за 12 месяцев».")).toBeVisible();
  await expect(page.getByText(/Сведения о скоринге|MISSING_VALUE|features\.revenue_12m/)).toHaveCount(0);
  await dossier(page);
  await expect(page.getByText(/Оценки нет: скоринг ещё не выполнен/)).toBeVisible();
  await expect(toggle).toHaveCount(0);
});

test("the case history explains scoring outcomes and decisions while preserving analyst notes", async ({ page }) => {
  const event = { occurred_at: date, actor_type: "SYSTEM", action: "SCORING_COMPLETED" };
  await dossier(page, { audit: [
    { ...event, id: "missing", reason: "BASELINE_INSUFFICIENT_DATA" },
    { ...event, id: "score", reason: "" },
    { ...event, id: "future", reason: "BASELINE_NEW_DIAGNOSTIC" },
    { ...event, id: "request", actor_type: "ANALYST", action: "DECISION", from_status: "MANUAL_REVIEW", to_status: "NEEDS_INFO", reason: "REQUEST_INFO" },
    { ...event, id: "note", actor_type: "ANALYST", action: "ANALYST_DECISION", reason: "COUNTER: Уточнили график по договору ABC_12" },
  ] });
  const history = page.getByRole("region", { name: "История дела" });
  const missing = history.getByRole("listitem").filter({ hasText: "Недостаточно данных для расчёта балла" });
  await expect(missing).toContainText("Скоринг завершён без балла");
  await expect(history.getByText("Скоринг выполнен", { exact: true })).toHaveCount(1);
  await expect(history.getByText("Запрошены данные", { exact: true })).toBeVisible();
  await expect(history.getByText("Предложены другие условия: Уточнили график по договору ABC_12")).toBeVisible();
  await expect(history).not.toContainText(/BASELINE_|REQUEST_INFO|COUNTER/);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    for (const row of await history.getByRole("listitem").all()) {
      const gap = await row.locator("small").evaluate(actor =>
        actor.getBoundingClientRect().top - actor.previousElementSibling!.getBoundingClientRect().bottom);
      expect(gap).toBeGreaterThanOrEqual(4);
    }
    const profile = page.locator("#case-company dl").first();
    const cards = profile.locator(":scope > div");
    await expect(cards).toHaveCount(2);
    const last = await cards.last().boundingBox();
    const grid = await profile.boundingBox();
    expect(Math.abs(last!.x + last!.width - grid!.x - grid!.width)).toBeLessThan(1);
    await test.info().attach(`case-history-${width}`, { body: await history.screenshot(), contentType: "image/png" });
  }
});

test("cash flow outcomes describe the assessment separately from the final decision", async ({ page }) => {
  const event = { occurred_at: date, actor_type: "SYSTEM", action: "ASSESSMENT_COMPLETED" };
  const outcomes = [
    ["REJECT", "Банк не сможет выдать кредит"],
    ["MANUAL_REVIEW", "Нужна проверка специалиста"],
    ["NEEDS_INFO", "Для оценки нужны данные"],
    ["NO_AFFORDABLE_OPTION", "Подходящих условий не нашлось"],
    ["READY_FOR_CONFIRMATION", "Банк рассчитал доступные условия"],
  ];
  await dossier(page, { audit: [
    ...outcomes.map(([reason]) => ({ ...event, id: reason, reason })),
    { ...event, id: "final", action: "DECISION_COMPLETED", reason: "REJECT" },
    { ...event, id: "security", actor_type: "ANALYST", action: "SECURITY_REVIEWED", reason: "VERIFIED" },
    { ...event, id: "unknown", action: "FUTURE_EVENT", reason: "Ошибка обработки: rpc error: UNAVAILABLE" },
    { ...event, id: "new-outcome", reason: "RESULT_V3" },
  ] });
  const history = page.getByRole("region", { name: "История дела" });
  for (const [, label] of outcomes) await expect(history.getByText(label, { exact: true })).toBeVisible();
  await expect(history.getByText("По заявке отказано", { exact: true })).toBeVisible();
  await expect(history.getByText("Обеспечение подтверждено", { exact: true })).toBeVisible();
  await expect(history.getByText("Событие по заявке", { exact: true })).toBeVisible();
  await expect(history.getByRole("listitem")).toHaveCount(9);
  await expect(history).not.toContainText(/[A-Za-z]/);
});

test("the original channel and the agent's participation in individual responses are shown independently", async ({ page }) => {
  const response = { action: "INFO_PROVIDED", actor_type: "CLIENT", reason: "", occurred_at: date };
  await dossier(page, { submissionChannel: "DIRECT", audit: [
    { ...response, id: "first", agent_participation: "ACTIVE_GRANT" },
    { ...response, id: "second", agent_participation: "CONFIRMED_PACKAGE" },
  ] });
  await expect(page.getByText("Напрямую", { exact: true })).toBeVisible();
  await expect(page.getByText("В момент ответа действовало сопровождение агента.")).toBeVisible();
  await expect(page.getByText("Клиент подтвердил отправку пакета агента для этого ответа.")).toBeVisible();
  await dossier(page, { submissionChannel: "AGENT" });
  await expect(page.getByText("С агентом", { exact: true })).toBeVisible();
  await dossier(page);
  await expect(page.getByText("Не зафиксирован", { exact: true })).toBeVisible();
});

test("a long text attachment keeps its filename and download action on a narrow screen", async ({ page }) => {
  const name = "Выписка_" + "операции".repeat(10) + ".txt";
  const state = await dossier(page, { reviewText: "Выписка", documents: [{
    id: document, sha256: "a".repeat(64), file_name: name, document_type: "BANK_STATEMENT",
    content_type: "text/plain", uploaded_at: date, is_mock: false,
  }] });
  await page.setViewportSize({ width: 320, height: 812 });
  const files = page.locator(".summary-documents").filter({ has: page.getByText("Файлы заявки", { exact: false }) });
  await expect(files).toHaveJSProperty("open", true);
  await expect(files.getByText(name, { exact: true })).toBeVisible();
  await expect(files.getByRole("button", { name: /^Открыть/ })).toHaveCount(0);
  expect(await files.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  const downloaded = page.waitForEvent("download");
  await files.getByRole("button", { name: `Скачать ${name}`, exact: true }).click();
  expect((await downloaded).suggestedFilename()).toBe(name);
  expect(state.documentQueries).toEqual(["true"]);
});

test("an employee can inspect a bank document and send a secured line offer with the same payload on retry", async ({ page }) => {
  const state = await dossier(page);
  const files = page.locator(".summary-documents").filter({ has: page.getByText("Файлы заявки", { exact: false }) });
  await expect(files).toHaveJSProperty("open", true);
  const file = files.getByRole("listitem");
  await expect(file.locator("time")).toHaveAttribute("datetime", date);
  await expect(file.getByText(/Сведения о файле|SHA-256|application\/pdf/)).toHaveCount(0);
  await page.setViewportSize({ width: 320, height: 812 });
  expect(await files.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
  await page.setViewportSize({ width: 1440, height: 900 });
  await file.getByRole("button", { name: "Открыть Залог.pdf", exact: true }).click();
  const preview = page.getByRole("dialog", { name: "Просмотр Залог.pdf", exact: true });
  await expect(preview).toBeVisible();
  const frame = preview.getByTitle("PDF: Залог.pdf", { exact: true });
  await expect(frame).toHaveAttribute("src", /^blob:/);
  const documentURL = await frame.getAttribute("src");
  await expect.poll(() => page.frames().map(child => child.url())).toContain(documentURL);
  await preview.getByRole("button", { name: "Закрыть просмотр", exact: true }).click();
  await expect(preview).toHaveCount(0);
  const download = page.waitForEvent("download");
  await file.getByRole("button", { name: "Скачать Залог.pdf", exact: true }).click();
  const downloaded = await download;
  expect(downloaded.suggestedFilename()).toBe("Залог.pdf");
  const saved = await downloaded.path();
  expect(saved).not.toBeNull();
  expect(await readFile(saved!)).toEqual(documentPDF());
  expect(state.downloads).toBe(2);
  expect(state.documentQueries).toEqual(["false", "true"]);
  await page.getByRole("button", { name: "История оценок" }).click();
  await page.getByText("Открыть исторический расчёт").click();
  const archive = page.locator("details").filter({ has: page.getByText("Открыть исторический расчёт", { exact: true }) });
  await expect(archive.getByText("График расчётного варианта")).toBeVisible();
  await expect(archive.getByRole("button", { name: "Предложить этот вариант" })).toHaveCount(0);
  await page.getByRole("button", { name: "Предложить этот вариант" }).click();
  await expect(page.getByLabel("Режим финансирования")).toHaveValue("NON_REVOLVING_LINE");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect(page.getByText("Укажите дату окончания выборки в пределах срока кредита.")).toBeVisible();
  expect(state.commands).toHaveLength(0);
  const deadline = new Date(Date.now() + 3 * 86400000).toISOString().slice(0, 10);
  await page.getByLabel("Последний день выборки транша").fill(deadline);
  await page.getByRole("button", { name: "Добавить залог" }).click();
  await page.getByLabel("Требование к обеспечению").fill("Залог оборудования");
  await page.getByLabel("Сумма покрытия").fill("12000,50");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await page.getByRole("button", { name: "Повторить отправку решения" }).click();
  await expect(page.getByRole("heading", { name: "Решение", exact: true })).toHaveCount(0);
  expect(state.commands).toHaveLength(2);
  expect(state.commands[1]).toEqual(state.commands[0]);
  expect(state.commands[0].version).toBe('"3"');
  expect(JSON.parse(state.commands[0].body!).offer).toEqual({ product_id: product, amount: rub(10000000), term_months: 12, rate_bps: 1400,
    credit_terms: { financing_mode: "NON_REVOLVING_LINE", drawdown_deadline: deadline, repayment_method: "DIFFERENTIATED",
      interest_day_count: "ACT_365_FIXED", security_requirements: [{ kind: "COLLATERAL", description: "Залог оборудования", coverage_amount: rub(1200050) }] } });
});

test("an assigned employee can restart a waiting case and an unassigned viewer cannot", async ({ page }) => {
  const state = await dossier(page, { needsInfo: true });
  await page.getByRole("button", { name: "Пересчитать оценку" }).click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(state.commands[0].version).toBe('"3"');
  await dossier(page, { needsInfo: true, assigned: false });
  await expect(page.getByRole("heading", { name: "Оценка денежного потока" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Пересчитать оценку" })).toHaveCount(0);
});

test("the case keeps even panel spacing and shows the client status above the actions", async ({ page }) => {
  await dossier(page);
  const status = page.getByRole("region", { name: "Статус у клиента" });
  await expect(status.getByText("На рассмотрении")).toBeVisible();
  const source = page.getByRole("row").filter({ hasText: "ЕГРЮЛ/ЕГРИП" });
  await expect(source.getByRole("cell")).toHaveText(["ЕГРЮЛ/ЕГРИП", "Заёмщик", "Ответ получен", "Чисто"]);

  const help = page.getByRole("button", { name: "Помощник", exact: true });
  const chat = page.getByRole("dialog", { name: "Помощник" });
  for (const width of [1440, 375]) {
    await page.setViewportSize({ width, height: 900 });
    await page.evaluate(() => window.scrollTo(0, 0));
    const gaps = await page.locator(".case-workspace").evaluate(workspace => {
      const bounds = (selector: string) => workspace.querySelector(selector)!.getBoundingClientRect();
      const request = bounds(".case-request");
      const side = bounds(".case-side");
      const main = bounds(".case-main");
      const assessment = bounds("#assessment");
      return [
        request.top - bounds(".application-progress").bottom,
        bounds(".case-side > :nth-child(2)").top - bounds(".case-side > :first-child").bottom,
        bounds(".case-main > :nth-child(2)").top - assessment.bottom,
        side.left > request.left ? side.left - request.right : side.top - request.bottom,
        main.top - (side.left > request.left ? request.bottom : side.bottom),
      ].map(gap => Math.round(gap));
    });
    expect(gaps).toEqual([16, 16, 16, 16, 16]);
    const initial = (await help.boundingBox())!;
    expect(width - initial.x - initial.width).toBeLessThanOrEqual(24);
    expect(900 - initial.y - initial.height).toBeLessThanOrEqual(24);
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
    expect(await help.boundingBox()).toEqual(initial);
    await help.click();
    await expect(chat).toBeInViewport({ ratio: 1 });
    const dock = (await chat.boundingBox())!;
    expect(dock.x + dock.width).toBeCloseTo(initial.x + initial.width);
    expect(initial.y - (dock.y + dock.height)).toBeCloseTo(12);
    if (width === 1440) expect(dock.x).toBeGreaterThan(width / 2);
    await expect(chat.getByRole("textbox", { name: "Свой вопрос" })).toBeInViewport();
    await page.keyboard.press("Escape");
    await expect(chat).toBeHidden();
  }
});

test("case help keeps the selected requirement and analyst response detail when its context expires", async ({ page }) => {
  const state = await dossier(page);
  const trigger = page.getByRole("button", { name: "Помощник", exact: true });
  const dialog = page.getByRole("dialog", { name: "Помощник" });
  await expect(dialog).toBeHidden();
  await trigger.click();
  await expect(dialog.getByText("Подробность ответа", { exact: true })).toHaveCount(0);
  await askAssistant(dialog, "Объясните требование банка");
  await dialog.getByRole("checkbox", { name: "Прибыль" }).check();
  await dialog.getByRole("button", { name: "Получить объяснение" }).click();
  await expect(dialog.getByText("Ответ по выбранному полю.")).toBeVisible();
  expect(state.help).toHaveLength(2);
  expect(state.help[1]).toMatchObject({ source_revision: "rev2", target_ids: ["field-2"], mode: "REQUIREMENT", detail: "DETAILED" });
  await dialog.getByText("Ответ по выбранному полю.").click();
  await expect(dialog).toBeVisible();
  const box = (await dialog.boundingBox())!;
  await page.mouse.click(box.x - 16, box.y + box.height / 2);
  await expect(dialog).toBeHidden();
  await expect(trigger).toBeFocused();
  await trigger.click();
  await expect(dialog.getByText("Ответ по выбранному полю.")).toBeVisible();
  await dialog.getByRole("button", { name: "Открыть историю дела" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole("region", { name: "История дела" })).toBeFocused();
});

test("case help can be resized in both directions while staying docked", async ({ page }) => {
  await dossier(page);
  const trigger = page.getByRole("button", { name: "Помощник", exact: true });
  await trigger.click();
  const chat = page.getByRole("dialog", { name: "Помощник" });
  const grip = chat.getByRole("button", { name: "Изменить размер окна" });
  const log = chat.getByRole("log");
  const initial = (await chat.boundingBox())!;
  const logHeight = (await log.boundingBox())!.height;
  const handle = (await grip.boundingBox())!;
  const x = handle.x + handle.width / 2;
  const y = handle.y + handle.height / 2;

  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x - 180, y - 150, { steps: 5 });
  await page.mouse.up();

  const expanded = (await chat.boundingBox())!;
  expect(expanded.width).toBeCloseTo(initial.width + 180);
  expect(expanded.height).toBeCloseTo(initial.height + 150);
  expect(expanded.x + expanded.width).toBeCloseTo(initial.x + initial.width);
  expect(expanded.y + expanded.height).toBeCloseTo(initial.y + initial.height);
  expect((await log.boundingBox())!.height).toBeGreaterThan(logHeight);

  await grip.press("ArrowRight");
  await grip.press("ArrowDown");
  const smaller = (await chat.boundingBox())!;
  expect(smaller.width).toBeLessThan(expanded.width);
  expect(smaller.height).toBeLessThan(expanded.height);
  const close = chat.getByRole("button", { name: "Закрыть" });
  await expect(close).toHaveText("×");
  await close.click();
  await expect(chat).toBeHidden();
  await trigger.click();
  expect(await chat.boundingBox()).toEqual(smaller);

  await page.setViewportSize({ width: 375, height: 640 });
  await expect(chat).toBeInViewport({ ratio: 1 });
  await expect(chat.getByRole("textbox", { name: "Свой вопрос" })).toBeInViewport();
});

test("help keeps the conversation, the reader's scroll position and the question behind a clarification", async ({ page }) => {
  await dossier(page);
  const requests: { question: string; target_ids: string[] }[] = [];
  let finishReply!: () => void;
  const delayed = new Promise<void>(resolve => { finishReply = resolve; });
  await page.route("**/help", async route => {
    if (route.request().method() !== "POST") return route.fallback();
    requests.push(route.request().postDataJSON());
    const number = requests.length;
    if (number === 2) await delayed;
    await route.fulfill({ json: {
      blocks: [{ items: Array.from({ length: 24 }, (_, i) => ({ text: `Пояснение ${number}, пункт ${i + 1}.` })) }],
      clarify_targets: number === 1 ? [{ id: "field-2", label: "Уточнить прибыль" }] : [],
    } });
  });
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const log = page.getByRole("log", { name: "Переписка с помощником" });
  const input = page.getByRole("textbox", { name: "Свой вопрос" });
  await input.fill("Что влияет на сумму?");
  await input.press("Enter");
  await expect(log.getByText("Пояснение 1, пункт 24.", { exact: true })).toBeInViewport();
  await input.fill("Какие сроки?");
  await input.press("Enter");
  await expect(log.locator(".assistant-typing")).toBeInViewport();
  await expect(input).toBeEmpty();
  await input.fill("Мой черновик");
  await log.focus();
  await log.press("Home");
  await expect.poll(() => log.evaluate(el => el.scrollTop)).toBe(0);
  finishReply();
  await expect(log.getByText("Пояснение 2, пункт 24.")).toHaveCount(1);
  await expect(log.getByText("Что влияет на сумму?")).toBeInViewport();
  await log.getByRole("button", { name: "Уточнить прибыль" }).click();
  await expect(log.getByText("Пояснение 3, пункт 24.")).toBeInViewport();
  await expect(input).toHaveValue("Мой черновик");
  expect(requests[2]).toMatchObject({ question: "Что влияет на сумму?", target_ids: ["field-2"] });
});

test("requests accept replacements for attached documents, repeatable fields and legacy collateral documents", async ({ page }) => {
  const planned = await dossier(page, { planned: true });
  await page.getByRole("radio", { name: /Запросить данные/ }).check();
  await page.getByRole("checkbox", { name: /Подтверждение залога/ }).check();
  await page.getByRole("checkbox", { name: /Уточнение прибыли/ }).check();
  await page.getByLabel("Сообщение клиенту").fill("Уточните прибыль.");
  await page.getByLabel("Внутренний комментарий").fill("Нужны уточнения.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect.poll(() => planned.commands.length).toBe(1);
  expect(JSON.parse(planned.commands[0].body!).info_request).toEqual({ message: "Уточните прибыль.", required_fields: [], required_document_types: [], requirement_ids: ["collateral", "profit"] });

  const legacy = await dossier(page);
  await page.getByRole("radio", { name: /Запросить данные/ }).check();
  await page.getByRole("checkbox", { name: "Документы по залогу" }).check();
  await page.getByLabel("Сообщение клиенту").fill("Приложите документ по залогу.");
  await page.getByLabel("Внутренний комментарий").fill("Нужны уточнения.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect.poll(() => legacy.commands.length).toBe(1);
  expect(JSON.parse(legacy.commands[0].body!).info_request).toEqual({ message: "Приложите документ по залогу.", required_fields: [], required_document_types: ["COLLATERAL_DOCUMENT"] });
});

test("the queue loads subsequent overview pages and filters by assignee", async ({ page }) => {
  await dossier(page);
  const queries: URLSearchParams[] = [];
  await page.route(url => url.pathname === "/api/backoffice/applications", route => {
    const query = new URL(route.request().url()).searchParams;
    queries.push(query);
    const summary = query.get("limit") === "100";
    const cursor = query.get("cursor");
    return route.fulfill({ json: { items: [{ id: cursor ? document : id, company_name: cursor ? "Компания Б" : "Компания А", requested_amount: rub(100000),
      status: "MANUAL_REVIEW", assignee_id: employee, created_at: date }], next_cursor: summary && !cursor ? "next-overview" : null } });
  });
  await page.goto("/bank");
  await page.getByText("Сводка очереди", { exact: true }).click();
  await page.getByRole("button", { name: "Загрузить ещё дела в сводку" }).click();
  await expect(page.getByText("Все дела по этапам: 2")).toBeVisible();
  await page.getByRole("combobox", { name: "Исполнитель" }).selectOption("me");
  await expect.poll(() => queries.some(query => query.get("assignee") === "me")).toBeTruthy();
});

test('analyst reviews the attached document and edits the suggested request before explicitly sending', async ({ page }) => {
  const state = await dossier(page, { planned: true, reviewText: 'Тип документа: BANK_STATEMENT\nИНН: 7700000001' });
  await page.getByRole('button', { name: 'Помощник', exact: true }).click();
  await expect(page.getByRole("textbox", { name: "Свой вопрос" })).toBeVisible();
  expect(state.downloads).toBe(0);
  await askAssistant(page, "Проверь документы");
  const transfer = page.getByRole('button', { name: 'Перенести в форму запроса' });
  await expect(transfer).toBeVisible();
  expect(state.downloads).toBe(1);
  expect(state.commands).toHaveLength(0);
  await transfer.click();
  const message = page.locator('#d-msg');
  await expect(message).toBeFocused();
  await expect(message).toHaveAttribute("data-assistant-focus", "");
  await expect(message).not.toHaveValue('');
  await expect(page.getByRole('checkbox', { name: /Подтверждение залога/ })).toBeChecked();
  expect(state.commands).toHaveLength(0);
  const edited = 'Проверьте тип файла и приложите исправленный документ по залогу.';
  await message.fill(edited);
  await page.locator('#d-comment').fill('Сверено аналитиком.');
  expect(state.commands).toHaveLength(0);
  await page.getByRole('button', { name: 'Зафиксировать решение' }).click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(JSON.parse(state.commands[0].body!).info_request).toMatchObject({ message: edited, requirement_ids: ['collateral'] });
});

test("assistant guides the assigned analyst to the next missing decision field", async ({ page }) => {
  const state = await dossier(page);
  await page.getByRole("radio", { name: /Запросить данные/ }).check();
  const chat = page.getByRole("region", { name: "Помощник" });
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  await askAssistant(chat, "Какой следующий шаг?");
  await chat.getByRole("link", { name: "Напишите клиенту, что нужно уточнить." }).click();
  await expect(page.locator("#d-msg")).toBeFocused();
  await page.locator("#d-msg").fill("Уточните период выписки.");
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  await askAssistant(chat, "Какой следующий шаг?");
  await chat.getByRole("link", { name: "Отметьте хотя бы одно поле или документ." }).last().click();
  await expect(page.locator("#d-requirements")).toBeFocused();
  expect(state.commands).toHaveLength(0);
});

test("partner case keeps the collection and compares two saved statements before transferring a draft", async ({ page }) => {
  const docs = [
    { id: document, sha256: "a".repeat(64), file_name: "Январь.txt" },
    { id: "00000000-0000-4000-8000-000000000025", sha256: "b".repeat(64), file_name: "Февраль.txt" },
  ].map(doc => ({ ...doc, uploaded_at: date, is_mock: false, document_type: "BANK_STATEMENT" as const }));
  const state = await dossier(page, { documents: docs, submissionChannel: "AGENT" });
  let revision = 1, contentReads = 0;
  await page.route(url => url.pathname.endsWith("/partner-collection"), route => route.fulfill({ json: {
    dossier_version: 3, supplied_documents: [], request_from_client: [], tasks: [],
  } }));
  await page.route(url => url.pathname.endsWith("/content"), route => { contentReads++; return route.abort(); });
  await page.route(url => url.pathname.endsWith("/analysis"), route => {
    const index = docs.findIndex(doc => route.request().url().includes(doc.id));
    const doc = docs[index];
    expect(route.request().headers().authorization).toBe("Bearer employee-session");
    return route.fulfill({ json: {
      document_id: doc.id, sha256: doc.sha256, profile_version: "statement-checks-v1", state: "ready", revision,
      fields: Object.entries({ account: "40702810000000000001", currency: "RUB", inn: "385000000001",
        period_from: index ? "2026-02-01" : "2026-01-01", period_to: index ? "2026-02-28" : "2026-01-31",
        opening: index ? "100.01" : "0.00", closing: index ? "200.01" : "100.00", credits: "100.00", debits: "0.00",
      }).map(([key, value], i) => ({ key, label: key, value, source: "Строка " + (i + 1) })),
      checks: ["owner", "totals"].map(code => ({ code, status: "passed", label: code, message: "Проверено" })),
    } });
  });
  await page.reload();
  await expect(page.getByRole("heading", { name: "Папка заёмщика", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Проверка документов" })).toHaveCount(0);
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Помощник" });
  await askAssistant(dialog, "Проверь документы");
  await expect(dialog.getByText(/Остатки по одному счёту на стыке/)).toContainText("Строка 7");
  await expect(dialog.getByText("Черновик запроса клиенту")).toBeVisible();
  expect(contentReads).toBe(0);
  expect(state.commands).toHaveLength(0);
  revision = 2;
  await dialog.getByRole("button", { name: "Перенести в форму запроса" }).click();
  await expect(dialog.getByText("Проверка документа обновилась. Повторите проверку.")).toBeVisible();
  await dialog.getByRole("button", { name: "Повторить проверку" }).click();
  await dialog.getByRole("button", { name: "Перенести в форму запроса" }).click();
  await expect(page.locator("#d-msg")).toHaveValue(/100,01 ₽/);
  await expect(page.locator("#d-msg")).toBeEditable();
  expect(contentReads).toBe(0);
  expect(state.commands).toHaveLength(0);
});

test("a stopped cash flow assessment opens a correction request for the frozen reporting year", async ({ page }, testInfo) => {
  const state = await dossier(page, { stalePeriod: true, documents: [] });
  const panel = page.getByRole("region", { name: "Оценка денежного потока" });
  const decision = page.locator("#d-outcome");
  await expect(decision.getByRole("radio")).toHaveCount(2);
  await expect(decision.getByRole("radio", { name: /Запросить данные/ })).toBeEnabled();
  await expect(decision.getByRole("radio", { name: /Отказать/ })).toBeEnabled();
  await decision.screenshot({ path: testInfo.outputPath("reporting-period-decision.png") });
  await expect(panel.getByRole("button", { name: "Пересчитать оценку" })).toHaveCount(0);
  await panel.getByRole("button", { name: "Запросить уточнение периода" }).click();
  await expect(page.getByLabel("Сообщение клиенту")).toHaveValue(/01\.11\.2025.*31\.10\.2026/);
  await expect(page.getByRole("checkbox", { checked: true })).toHaveCount(3);
  expect(state.commands).toHaveLength(0);
  await page.getByLabel("Внутренний комментарий").fill("Период заявки требует уточнения.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(JSON.parse(state.commands[0].body!)).toMatchObject({
    outcome: "REQUEST_INFO",
    info_request: { requirement_ids: ["company_financial_period", "company_revenue_12m", "company_profit_12m"] },
  });
});

test("the analyst sees all profile issues and can prepare one request from the requirements or decision", async ({ page }) => {
  const state = await dossier(page, { stalePeriod: true, additionalProfileIssues: true, audit: [
    { id: "check", occurred_at: date, action: "VALIDATION_COMPLETED", actor_type: "SYSTEM", reason: "FINANCIAL_PERIOD_UNSUPPORTED" },
  ] });
  const history = page.getByRole("region", { name: "История дела" });
  await expect(history).toContainText("Финансовый период не подходит для автоматической оценки");
  await expect(history).not.toContainText("FINANCIAL_PERIOD_UNSUPPORTED");
  const requirements = page.locator(".case-request details").filter({ has: page.locator("summary", { hasText: "Требования к заявке" }) });
  await expect(requirements).toContainText("01.11.2025 — 31.10.2026");
  await expect(requirements.getByText("Организационная форма", { exact: true })).toBeHidden();
  await requirements.getByRole("button", { name: "Запросить уточнения у клиента" }).click();
  await expect(page.getByRole("checkbox", { checked: true })).toHaveCount(6);
  await expect(page.getByLabel("Сообщение клиенту")).toHaveValue(/остаток кредитных обязательств[\s\S]*налоговые режимы/);
  await page.reload();
  await page.getByRole("radio", { name: /Запросить данные/ }).check();
  await expect(page.getByRole("checkbox", { checked: true })).toHaveCount(6);
  expect(state.commands).toHaveLength(0);
  await dossier(page, { stalePeriod: true, additionalProfileIssues: true, needsInfo: true });
  const assessment = page.getByRole("region", { name: "Оценка денежного потока" });
  await expect(assessment).toContainText("Банк ожидает ответ клиента");
  await expect(assessment.getByRole("button", { name: "Пересчитать оценку" })).toHaveCount(0);
});

for (const width of [1440, 390]) {
  test(`a bureau timeout distinguishes missing data from zero and permits an assigned recheck at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const state = await dossier(page, { bureauTimeout: true, audit: [
      { id: "scoring", occurred_at: date, action: "SCORING_COMPLETED", actor_type: "SYSTEM", reason: "SCORING_INPUT_NOT_READY" },
    ] });
    const risk = page.locator("#bank-risk");
    const assessment = page.getByRole("region", { name: "Оценка денежного потока" });
    const debt = page.getByText("Долг по БКИ", { exact: true }).locator("..").locator("dd");
    await expect(debt).toHaveText("Нет данных");
    await expect(risk).toContainText("Банк не получил кредитную историю из БКИ");
    await expect(page.locator("#timeline")).toContainText("Скоринг завершён без балла");
    await expect(page.locator("#timeline")).not.toContainText("SCORING_INPUT_NOT_READY");
    const row = assessment.getByText("Бюро кредитных историй", { exact: true }).locator("..");
    await expect(row).toContainText("Источник недоступен");
    expect(await row.evaluate(el => el.getBoundingClientRect().right <= document.documentElement.clientWidth)).toBe(true);
    const recheck = assessment.getByRole("button", { name: "Пересчитать оценку" });
    await expect(recheck).toHaveCount(0);
    await page.getByRole("button", { name: "Взять в работу" }).click();
    await expect(assessment).toContainText("Когда источник станет доступен");
    await recheck.click();
    await expect.poll(() => state.commands.length).toBe(1);
    expect(state.commands[0].path).toMatch(/\/recheck$/);
    await expect(recheck).toHaveCount(0);
    state.bureauAvailable = true;
    await page.reload();
    await expect(debt).toHaveText(/0\s*₽/);
    await expect(risk).not.toContainText("Банк не получил кредитную историю из БКИ");
  });
}

test("the case lists files and reads their reports only when the analyst asks the assistant", async ({ page }) => {
  const file = paymentDocuments[0];
  const analysisRequests: string[] = [];
  page.on("request", request => {
    if (request.url().endsWith("/analysis")) analysisRequests.push(request.url());
  });
  await dossier(page, { documents: [file] });
  await servePayments(page, `/api/backoffice/applications/${id}/documents`, "385000000001", "employee-session");
  const files = page.getByRole("list", { name: "Файлы заявки" });
  await expect(files).toContainText(file.file_name);
  await expect(files.getByRole("button", { name: /Скачать/ })).toBeVisible();
  await expect(page.getByRole("region", { name: "Проверка документов", exact: true })).toHaveCount(0);
  expect(analysisRequests).toHaveLength(0);

  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const chat = page.getByRole("dialog", { name: "Помощник" });
  await askAssistant(chat, "Проверь документы");
  await expect(chat.getByText(`Данные из ${file.file_name}`, { exact: true })).toBeVisible();
  expect(analysisRequests.some(url => url.endsWith(`/${file.id}/analysis`))).toBe(true);
});
