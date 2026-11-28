import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";
import type { ScoreResult } from "../src/api/types";

const id = "00000000-0000-4000-8000-000000000001";
const product = "00000000-0000-4000-8000-000000000002";
const document = "00000000-0000-4000-8000-000000000003";
const employee = "00000000-0000-4000-8000-000000000004";
const rub = (amount_kopecks: number) => ({ currency: "RUB", amount_kopecks });
const date = new Date().toISOString();
const validUntil = new Date(Date.now() + 86_400_000).toISOString();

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

async function dossier(page: Page, options: { needsInfo?: boolean; assigned?: boolean; planned?: boolean; submissionChannel?: "DIRECT" | "AGENT"; audit?: Record<string, unknown>[]; score?: ScoreResult } = {}) {
  if (page.url() !== "about:blank") {
    // Stop the previous case's background requests before replacing its API routes.
    await page.goto("about:blank");
    await page.unrouteAll({ behavior: "wait" });
  }
  const base = "/api/backoffice/applications/" + id;
  const state = {
    status: options.needsInfo ? "NEEDS_INFO" : "MANUAL_REVIEW", version: 3,
    commands: [] as { path: string; version: string; key: string; body: string | null }[],
    help: [] as Record<string, unknown>[], revision: 1, downloads: 0, documentQueries: [] as string[],
  };
  const application = {
    id, submission_channel: options.submissionChannel, company: { name: "ИП Тест", inn: "385000000001", okved: "62", registered_at: "2020-01-01" },
    score: options.score,
    product_id: product, product_name: "Кредитная линия", product_version: 1,
    application: { purpose: "WORKING_CAPITAL", term_months: 12, amount: rub(10000000), document_types: ["COLLATERAL_DOCUMENT"],
      credit_request: { financing_mode: "NON_REVOLVING_LINE", securities: [] } },
    ...(options.planned ? { requirements_plan: { policy_version: "sme-profile-v1", reference_date: "2026-01-01",
      route: "STANDARD", reason_codes: [], items: [
        { id: "collateral", kind: "DOCUMENT", label: "Подтверждение залога", status: "PROVIDED", required_at: "SUBMIT", document_ids: [document], accepted_document_types: ["COLLATERAL_DOCUMENT"] },
        { id: "profit", kind: "FIELD", label: "Уточнение прибыли", status: "PROVIDED", required_at: "ASSESSMENT", document_ids: [], accepted_document_types: [] },
      ] } } : {}),
    documents: [{ id: document, file_name: "Залог.pdf", document_type: "COLLATERAL_DOCUMENT", content_type: "application/pdf", size_bytes: documentPDF().length, uploaded_at: date }],
    assignee_id: options.assigned === false ? product : employee, created_at: date, updated_at: date,
  };
  const assessment = {
        assessment_id: "assessment-1", status: "READY_FOR_CONFIRMATION", as_of: date, valid_until: validUntil, checks: { codes: [], sources: [], conclusion: "CLEAR" },
        risk: { factors: [], score: 730, grade: "B", status: "ASSESSED" },
        candidates: [{ candidate_id: "candidate", product_id: product, product_name: "Кредитная линия", valid_until: validUntil, uncovered_need_kopecks: 0,
          schedule: { amount_kopecks: 10000000, term_months: 12, rate_bps: 1400, payment_kopecks: 897871, total_payment_kopecks: 10774452, total_interest_kopecks: 774452 },
          base_coverage_bps: 20000, stress_coverage_bps: 15000 }],
      };
  const snapshot = () => ({ ...application, status: state.status, version: state.version, audit_version: state.version,
    allowed_actions: state.status === "MANUAL_REVIEW" && options.assigned !== false ? ["VIEW", "DECIDE"] : ["VIEW"] });
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (path === "/api/auth/refresh") return route.fulfill({ json: { access_token: "employee-session" } });
    if (path === "/api/auth/me") return route.fulfill({ json: { id: employee, role: "ADMIN", full_name: "Администратор", email: "user@example.test", can_submit: false } });
    if (path === "/api/backoffice/products") return route.fulfill({ json: { items: [{ id: product, name: "Кредитная линия", financing_modes: ["SINGLE", "NON_REVOLVING_LINE"], security_kinds: ["COLLATERAL", "GUARANTEE"] }] } });
    if (path === base) return route.fulfill({ json: snapshot() });
    if (path === base + "/audit") return route.fulfill({ json: { items: options.audit ?? [] } });
    if (path === base + "/documents/" + document + "/content") {
      expect(req.headers().authorization).toBe("Bearer employee-session");
      state.downloads++;
      state.documentQueries.push(new URL(req.url()).searchParams.get("download") ?? "false");
      return route.fulfill({ body: documentPDF(), contentType: "application/pdf" });
    }
    if (path === base + "/assessment") return route.fulfill({ json: {
      version: state.version, case_status: state.status, freshness: "CURRENT", assessment,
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
      return route.fulfill({ json: { source: "RESPONSE_SOURCE_TEMPLATE", blocks: [{ items: [{ text: "Ответ по выбранному полю." }] }] } });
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
  await dossier(page);
  await expect(page.getByText(/Оценки нет: скоринг ещё не выполнен/)).toBeVisible();
  await expect(toggle).toHaveCount(0);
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

test("an employee can inspect a bank document and send a secured line offer with the same payload on retry", async ({ page }) => {
  const state = await dossier(page);
  await page.getByText("Файлы заявки (1)").click();
  await page.getByText("Сведения о файле").click();
  await expect(page.getByText("Формат · application/pdf")).toBeVisible();
  await expect(page.getByText(`Размер · ${documentPDF().length} байт`)).toBeVisible();
  await page.getByRole("button", { name: "Залог.pdf", exact: true }).click();
  const preview = page.getByRole("dialog", { name: "Просмотр Залог.pdf", exact: true });
  await expect(preview).toBeVisible();
  const frame = preview.getByTitle("PDF: Залог.pdf", { exact: true });
  await expect(frame).toHaveAttribute("src", /^blob:/);
  const documentURL = await frame.getAttribute("src");
  await expect.poll(() => page.frames().map(child => child.url())).toContain(documentURL);
  await preview.getByRole("button", { name: "Закрыть просмотр", exact: true }).click();
  await expect(preview).toHaveCount(0);
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Скачать Залог.pdf", exact: true }).click();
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

test("case help keeps the selected requirement and detail level when its context expires", async ({ page }) => {
  const state = await dossier(page);
  await page.getByLabel("Подробность ответа").selectOption("CONCISE");
  await page.getByRole("button", { name: "Разобрать требование" }).click();
  await page.getByRole("checkbox", { name: "Прибыль" }).check();
  await page.getByRole("button", { name: "Получить объяснение" }).click();
  await expect(page.getByText("Ответ по выбранному полю.")).toBeVisible();
  expect(state.help).toHaveLength(2);
  expect(state.help[1]).toMatchObject({ source_revision: "rev2", target_ids: ["field-2"], mode: "REQUIREMENT", detail: "CONCISE" });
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
  const log = page.getByRole("log", { name: "Переписка с помощником" });
  const input = page.getByRole("textbox", { name: "Свой вопрос" });
  await input.fill("Что влияет на сумму?");
  await input.press("Enter");
  await expect(log.getByText("Пояснение 1, пункт 24.", { exact: true })).toBeInViewport();
  await input.fill("Какие сроки?");
  await input.press("Enter");
  await expect(log.getByText("Готовлю ответ…")).toBeInViewport();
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

test("requests distinguish repeatable fields from completed documents and accept legacy collateral documents", async ({ page }) => {
  const planned = await dossier(page, { planned: true });
  await page.getByRole("radio", { name: /Запросить данные/ }).check();
  await expect(page.getByRole("checkbox", { name: /Подтверждение залога/ })).toBeDisabled();
  await page.getByRole("checkbox", { name: /Уточнение прибыли/ }).check();
  await page.getByLabel("Сообщение клиенту").fill("Уточните прибыль.");
  await page.getByLabel("Внутренний комментарий").fill("Нужны уточнения.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect.poll(() => planned.commands.length).toBe(1);
  expect(JSON.parse(planned.commands[0].body!).info_request).toEqual({ message: "Уточните прибыль.", required_fields: [], required_document_types: [], requirement_ids: ["profit"] });

  const legacy = await dossier(page);
  await page.getByRole("radio", { name: /Запросить данные/ }).check();
  await page.getByRole("checkbox", { name: "Документы по залогу" }).check();
  await page.getByLabel("Сообщение клиенту").fill("Приложите документ по залогу.");
  await page.getByLabel("Внутренний комментарий").fill("Нужны уточнения.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect.poll(() => legacy.commands.length).toBe(1);
  expect(JSON.parse(legacy.commands[0].body!).info_request).toEqual({ message: "Приложите документ по залогу.", required_fields: [], required_document_types: ["COLLATERAL_DOCUMENT"] });
});

test("the queue loads subsequent overview pages and filters by an employee UUID", async ({ page }) => {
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
  await page.getByRole("combobox", { name: "Исполнитель" }).selectOption("custom");
  await page.getByRole("textbox", { name: "ID аналитика", exact: true }).fill(employee);
  await page.getByRole("button", { name: "Применить" }).click();
  await expect.poll(() => queries.some(query => query.get("assignee") === employee)).toBeTruthy();
});
