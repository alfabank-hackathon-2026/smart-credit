import { askAssistant } from "./support";
import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { agreeingPaymentDocument, paymentDocuments, servePayments } from "./fixtures/payment-review";
import type { AssessmentSubmission, ClientApplication } from "../src/api/types";

const fixture = (name: string) => JSON.parse(readFileSync(new URL(`../../seed/profile-requirements/${name}.json`, import.meta.url), "utf8"));
const product = fixture("product-v2");
const user = { id: "test", full_name: "Test", email: "test@example.test", role: "CLIENT", can_submit: true };

async function openAssistant(page: Page) {
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Помощник", exact: true });
  await expect(dialog).toBeVisible();
  return dialog;
}

test("client sees how to correct the changed payment and opens the cited statement row", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.documents = paymentDocuments;
  const { answer } = await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const reads = await servePayments(page, `/api/client/applications/${app.id}/documents`, app.company.inn, "test");
  await page.reload();
  const dialog = await openAssistant(page);
  await askAssistant(dialog, "Проверь документы");
  const chat = dialog.getByRole("log");
  const finding = chat.getByRole("listitem").filter({ hasText: /Состав платежей различается/u });
  await expect(finding).toContainText(/Что исправить.*№101.*№118/su);
  await expect(chat.getByText("Черновик запроса клиенту", { exact: true })).toHaveCount(0);
  expect(reads).toHaveLength(0);
  await finding.getByRole("link", { name: "10-changed-payment.txt · строка 15" }).click();
  await expect(finding.locator("mark")).toHaveText("Номер=118");
  await expect(finding.locator("ol")).toHaveAttribute("start", "13");
  await expect(finding.locator("mark")).toBeFocused();
  expect(reads).toEqual([paymentDocuments[1].id]);
  expect(answer()).toBeUndefined();
});

test("client opens a line from the saved PDF extraction without downloading binary content", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  const file = { ...paymentDocuments[0], document_type: "BUSINESS_PLAN" as const, file_name: "План.pdf", content_type: "application/pdf" };
  app.documents = [file];
  const { answer } = await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const base = `/api/client/applications/${app.id}/documents/${file.id}`;
  const extracted = "Бизнес-план\nТип документа: BUSINESS_PLAN\nИНН: 7707083893\nСрок: 18 месяцев";
  let downloads = 0;
  await page.route(url => url.pathname === base + "/content", route => { downloads++; return route.abort(); });
  await page.route(url => url.pathname === base + "/analysis", route => route.fulfill({ json: {
    document_id: file.id, sha256: file.sha256, profile_version: "statement-checks-v2", revision: 1, state: "partial",
    format: "Apache Tika", extracted_text: extracted, fields: [],
    checks: [{ code: "extraction", label: "Чтение оригинала", status: "passed", message: "Извлечён текст для сверки с заявкой." }],
  } }));
  await page.reload();
  const dialog = await openAssistant(page);
  const input = dialog.getByPlaceholder("Вопрос о вашей заявке");
  await input.fill("Проверь документы");
  await input.press("Enter");
  const finding = dialog.getByRole("log").getByRole("listitem").filter({ hasText: "В прочитанном поле указан ИНН" });
  await finding.getByRole("link", { name: "План.pdf · строка 3" }).click();
  await expect(finding.locator("mark")).toHaveText("ИНН: 7707083893");
  await expect(finding.locator("mark")).toBeFocused();
  expect(downloads).toBe(0);
  expect(answer()).toBeUndefined();
});

test("client opens an excerpt from the end of a compact PDF report and can inspect its original for a conflict", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  const file = { ...paymentDocuments[0], document_type: "BUSINESS_PLAN" as const, file_name: "План.pdf", content_type: "application/pdf" };
  app.documents = [file];
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const base = `/api/client/applications/${app.id}/documents/${file.id}`;
  await page.clock.install();
  let downloads = 0;
  let completed = false;
  await page.route(url => url.pathname === base + "/content", route => { downloads++; return route.abort(); });
  await page.route(url => url.pathname === base + "/analysis", route => route.fulfill({ json: completed ? {
    document_id: file.id, sha256: file.sha256, profile_version: "document-fields-qwen-v3", revision: 2, state: "partial", format: "Apache Tika",
    fields: [{ key: "amount", label: "Сумма", value: "8246000", source: "Строка 100345", raw: "Для закупки просим 8246000 RUB." },
      { key: "owner", label: "Владелец", value: "Лён", source: "Строка 100347", raw: "Организация Лён" }],
    checks: [{ code: "extraction", label: "Чтение оригинала", status: "passed", message: "Извлечён текст для сверки с заявкой." },
      { code: "qwen_fields", label: "Разбор", status: "passed", message: "Реквизиты распознаны." },
      { code: "model_conflict_term", label: "Срок", status: "unknown", message: "Проверьте срок по оригиналу.", source: "Строка 8, Строка 100347" }],
  } : { document_id: file.id, sha256: file.sha256, profile_version: "document-fields-qwen-v3", revision: 1, state: "processing", fields: [], checks: [] } }));
  await page.reload();
  const card = page.getByRole("region", { name: "Проверка документов" });
  await expect(card).toContainText("Идёт проверка");
  const pending = page.waitForResponse(response => response.url().endsWith(base + "/analysis"));
  await page.clock.fastForward(95_000);
  await (await pending).finished();
  completed = true;
  await page.clock.fastForward(16_000);
  await card.getByRole("button", { name: "Срок · План.pdf" }).click();
  await expect(card).toContainText("Документ прочитан. Проверьте отмеченные реквизиты.");
  const dialog = await openAssistant(page);
  await askAssistant(dialog, "Проверь документы");
  const details = dialog.getByRole("log").locator(".review-file");
  await details.locator("summary").click();
  await expect(details.getByText("Документ прочитан. Проверьте отмеченные реквизиты.", { exact: true })).toBeVisible();
  await details.getByRole("link", { name: "План.pdf · строка 100345" }).first().click();
  await expect(details.locator("mark")).toHaveText("Для закупки просим 8246000 RUB.");
  const conflict = details.getByRole("listitem").filter({ hasText: "Проверьте срок по оригиналу." });
  await conflict.getByRole("link", { name: "План.pdf · строка 100347" }).click();
  const missing = details.locator(".review-source-preview").filter({ hasText: "Текст этих строк не сохранён" });
  await expect(missing.getByRole("button", { name: "Открыть План.pdf", exact: true })).toBeVisible();
  await expect(missing.locator("mark")).toHaveCount(0);
  expect(downloads).toBe(0);
});

async function serveApplication(page: Page, app: ClientApplication, initial: AssessmentSubmission, profile?: ClientApplication["company"]) {
  const path = "/api/client/applications/" + app.id;
  const writes: AssessmentSubmission[] = [];
  let submission = initial;
  let answered: unknown;
  await (profile ? page.context() : page).route(/\/api\/(?:auth|client)\//, async route => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname.endsWith("/refresh")) return route.fulfill({ json: { access_token: "test" } });
    if (pathname.endsWith("/me")) return route.fulfill({ json: user });
    if (pathname.endsWith("/products")) return route.fulfill({ json: { items: [product] } });
    if (pathname === "/api/client/company" && profile) {
      if (request.method() === "PUT") Object.assign(profile, request.postDataJSON());
      return route.fulfill({ json: { profile, version: request.method() === "PUT" ? 2 : 1 } });
    }
    if (pathname === path) return route.fulfill({ json: app });
    if (pathname.endsWith("/assessment-input")) {
      if (request.method() === "PUT") {
        if (request.headers()["if-match"] !== '"' + app.version + '"') return route.fulfill({ status: 412, json: { title: "Version conflict" } });
        submission = request.postDataJSON();
        writes.push(submission);
        app.version++;
      }
      const stored = request.method() === "GET" && submission.financials
        ? { ...submission, financials: Object.fromEntries(Object.entries(submission.financials).reverse()) }
        : submission;
      return route.fulfill({ json: { version: app.version, assessment_input: stored } });
    }
    if (pathname.endsWith("/info") && request.method() === "POST") {
      answered = request.postDataJSON();
      app.pending_action = "INFO_SENT";
      app.version++;
      return route.fulfill({ json: { application_id: app.id, pending_action: app.pending_action } });
    }
    if (pathname.endsWith("/analysis")) return route.fulfill({ status: 404, json: { status: 404, title: "DOCUMENT_ANALYSIS_DISABLED", code: "DOCUMENT_ANALYSIS_DISABLED" } });
    if (pathname.endsWith("/assessment")) return route.fulfill({ json: { freshness: "PENDING", assessment: null } });
    return route.fulfill({ json: { items: [] } });
  });
  await page.goto("/cabinet/applications/" + app.id);
  return { writes, answer: () => answered };
}

for (const width of [1440, 375]) {
  test(`early document groups open an upload form and submit the document period at ${width}px`, async ({ page }, testInfo) => {
    const app = fixture("application-draft-ip-psn") as ClientApplication;
    const period = { from: "2025-11-01", to: "2026-10-31" };
    const report = "Управленческий отчёт";
    const balance = "Расшифровка дебиторской и кредиторской задолженности";
    const statement = "Выписка по расчётному счёту";
    const common = { kind: "DOCUMENT" as const, reason: "Файл нужен для проверки данных за указанный период",
      status: "MISSING" as const, document_ids: [], period };
    app.requirements_plan = { ...fixture("requirements-plan-ip-psn"), items: [
      { id: "form_term_months", code: "FORM_TERM_MONTHS", field_path: "form.term_months", kind: "FIELD",
        label: "Срок кредита", reason: "Нужно для рассмотрения заявки", required_at: "SUBMIT", status: "MISSING", document_ids: [], accepted_document_types: [] },
      { ...common, id: "cash", code: "CASH_FLOW", label: statement, required_at: "ASSESSMENT", accepted_document_types: ["BANK_STATEMENT"] },
      { ...common, id: "report", code: "MANAGEMENT_REPORT", label: report, required_at: "ON_REQUEST", accepted_document_types: ["MANAGEMENT_REPORT"] },
      { ...common, id: "balance", code: "DEBT", label: balance, required_at: "ON_REQUEST", accepted_document_types: ["RECEIVABLES_PAYABLES"], period: { from: "2026-11-28", to: "2026-11-28" } },
    ] };
    app.draft_fields = { amount: app.form!.amount, purpose: app.form!.purpose };
    delete app.form;
    app.requirements_plan!.can_submit = false;
    app.documents = [];
    await page.setViewportSize({ width, height: width === 375 ? 812 : 900 });
    await serveApplication(page, app, { schema_version: 1, preferences: {} });
    const register = page.getByRole("region", { name: "Приложить заранее", exact: true });
    await expect(register.getByRole("button", { name: /^Добавить/ })).toHaveCount(3);
    const documents = page.getByRole("region", { name: "Документы", exact: true });
    await expect(documents).not.toContainText("срок кредита", { ignoreCase: true });
    await expect(page.getByText("Заполните перед отправкой: срок.", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Отправить заявку", exact: true })).toBeDisabled();
    await page.evaluate(() => document.fonts.ready);
    await register.evaluate(el => el.scrollIntoView({ block: "center", behavior: "instant" }));
    await documents.screenshot({ path: testInfo.outputPath("register.png") });
    const trigger = register.getByRole("button", { name: "Добавить · " + report });
    await trigger.click();
    const modal = page.getByRole("dialog", { name: report, exact: true });
    const choose = modal.getByRole("button", { name: "Выбрать файл" });
    await expect(choose).toBeDisabled();
    await modal.getByRole("button", { name: "Указать запрошенный период" }).click();
    await expect(choose).toBeEnabled();
    await page.mouse.move(0, 0);
    await page.screenshot({ path: testInfo.outputPath("dialog.png"), animations: "disabled" });
    expect(await modal.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await modal.getByLabel("По", { exact: true }).fill(period.from);
    await expect(choose).toBeDisabled();
    await page.keyboard.press("Escape");
    await expect(trigger).toBeFocused();

    await register.getByRole("button", { name: "Добавить · " + balance }).click();
    const point = page.getByRole("dialog", { name: balance });
    await expect(point.locator("input[type=date]")).toHaveCount(1);
    await point.getByLabel("На дату").fill("2026-11-28");
    await expect(point.getByRole("button", { name: "Выбрать файл" })).toBeEnabled();
    await point.getByRole("button", { name: "Закрыть" }).click();

    await register.getByRole("button", { name: "Добавить · " + statement }).click();
    const cash = page.getByRole("dialog", { name: statement });
    await cash.getByLabel("С", { exact: true }).fill("2026-01-01");
    await cash.getByLabel("По", { exact: true }).fill("2026-01-31");
    const uploadPath = "/api/client/applications/" + app.id + "/documents";
    await page.route(url => url.pathname === uploadPath, route => {
      const file = { ...paymentDocuments[0], file_name: "statement.txt", requirement_id: "cash" };
      app.documents = [file];
      return route.fulfill({ status: 201, json: file });
    });
    const request = page.waitForRequest(req => new URL(req.url()).pathname === uploadPath && req.method() === "POST");
    const chooser = page.waitForEvent("filechooser");
    await cash.getByRole("button", { name: "Выбрать файл" }).click();
    await (await chooser).setFiles({ name: "statement.txt", mimeType: "text/plain", buffer: Buffer.from("Учебная выписка") });
    const body = (await request).postData();
    for (const [key, value] of Object.entries({ requirement_id: "cash", document_type: "BANK_STATEMENT", coverage_from: "2026-01-01", coverage_to: "2026-01-31" })) {
      expect(body).toContain(`name="${key}"\r\n\r\n${value}`);
    }
    await expect(cash).toHaveCount(0);
    await expect(register.getByRole("button", { name: "Подробнее · " + statement })).toBeVisible();
  });
}

test("short attachment lists are visible and long lists stay compact with access to the last file", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.status = "UNDER_REVIEW";
  app.documents = paymentDocuments;
  const reads: string[] = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname.endsWith("/content")) reads.push(request.url());
  });
  await page.setViewportSize({ width: 320, height: 812 });
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const summary = page.getByText("Данные заявки", { exact: true });
  const files = page.locator(".summary-documents");
  const toggle = files.locator("summary");
  await summary.click();
  await expect(files).toHaveJSProperty("open", true);
  await expect(toggle).toContainText("2");
  await expect(files.getByRole("listitem")).toHaveCount(2);

  app.documents = Array.from({ length: 18 }, (_, index) => ({
    ...paymentDocuments[0],
    id: `00000000-0000-4000-8000-${String(index + 1).padStart(12, "0")}`,
    file_name: `Выписка_${"подтверждение".repeat(3)}_${index + 1}.txt`,
  }));
  const last = app.documents[app.documents.length - 1];
  const contentPath = `/api/client/applications/${app.id}/documents/${last.id}/content`;
  await page.route(url => url.pathname === contentPath, route => route.fulfill({ contentType: "text/plain", body: "Учебная выписка" }));
  await page.reload();
  await summary.click();
  await expect(toggle).toContainText("18");
  await expect(files).toHaveJSProperty("open", false);
  await toggle.press("Enter");
  const list = files.getByRole("list");
  await expect(list.getByRole("listitem")).toHaveCount(18);
  expect(await list.evaluate(el => el.scrollHeight > el.clientHeight && el.scrollWidth <= el.clientWidth)).toBe(true);
  const download = files.getByRole("button", { name: `Скачать ${last.file_name}`, exact: true });
  await download.scrollIntoViewIfNeeded();
  expect(await list.evaluate(el => el.scrollTop)).toBeGreaterThan(0);
  expect(reads).toEqual([]);
  const downloaded = page.waitForEvent("download");
  await download.click();
  expect((await downloaded).suggestedFilename()).toBe(last.file_name);
  expect(reads.map(url => new URL(url).pathname)).toEqual([contentPath]);
});

test("the document register keeps twenty reports within its scroll area on desktop and mobile", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.documents = Array.from({ length: 20 }, (_, i) => ({
    ...paymentDocuments[0], id: `30000000-0000-4000-8000-${String(i + 1).padStart(12, "0")}`,
    file_name: `Выписка_за_отчётный_период_${i + 1}.pdf`, content_type: "application/pdf",
  }));
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  await page.route(url => url.pathname.endsWith("/analysis"), route => {
    const id = new URL(route.request().url()).pathname.split("/").at(-2);
    return route.fulfill({ json: { document_id: id, sha256: app.documents[0].sha256, revision: 1,
      state: "needs_review", fields: [], checks: [{ code: "ocr", label: "Чтение изображения",
        status: "unknown", message: "Сверьте цифры с оригиналом." }] } });
  });
  await page.reload();
  const register = page.getByRole("region", { name: "Результаты по файлам" });
  for (const width of [1440, 320]) {
    await page.setViewportSize({ width, height: 820 });
    const buttons = register.getByRole("button", { name: /^Цифры на скане/ });
    await expect(buttons).toHaveCount(20);
    expect(await register.evaluate(el => el.scrollHeight > el.clientHeight && el.scrollWidth <= el.clientWidth)).toBe(true);
    await buttons.last().focus();
    await buttons.last().press("Enter");
    await expect(register.getByRole("button", { name: "Открыть " + app.documents[19].file_name })).toBeVisible();
    await expect(register.getByText("Требует уточнения · Сверьте цифры с оригиналом.")).toBeVisible();
    expect(await register.evaluate(el => el.scrollTop)).toBeGreaterThan(0);
    await buttons.last().press("Enter");
  }
});

test("an application disappears when a refresh reports loss of access", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  await expect(page.locator("h1")).toBeVisible();
  const path = "/api/client/applications/" + app.id;
  await page.route(url => url.pathname === path, route => route.fulfill({ status: 403, json: {} }));
  await expect(page.getByRole("alert").filter({ hasText: "недоступно" })).toBeVisible();
  await expect(page.locator("h1")).toHaveCount(0);
});

test.describe("offer terms in a western time zone", () => {
  test.use({ timezoneId: "America/Los_Angeles" });

  test("the counter-offer retains kopecks and its drawdown date through signing", async ({ page }) => {
    await page.clock.setFixedTime(new Date("2026-11-28T12:00:00Z"));
    const app = fixture("application-needs-info") as ClientApplication;
    app.status = "OFFER_AVAILABLE";
    app.allowed_actions = ["ACCEPT_OFFER"];
    app.form!.amount = { amount_kopecks: 125000050, currency: "RUB" };
    const offer = app.offer = {
      id: "40000000-0000-4000-8000-000000000021", kind: "COUNTER_OFFER", product_id: app.product_id,
      product_version: 1, product_name: product.name, amount: { amount_kopecks: 125000049, currency: "RUB" },
      term_months: app.form!.term_months, rate_bps: 1800, expires_at: "2026-12-01T00:00:00Z", explanation: "",
      credit_terms: { financing_mode: "NON_REVOLVING_LINE", drawdown_deadline: "2027-11-28",
        repayment_method: "DIFFERENTIATED", interest_day_count: "ACT_365_FIXED", security_requirements: [] },
    };
    await serveApplication(page, app, { schema_version: 1, preferences: {} });
    const offerPanel = page.locator("#offer");
    await expect(offerPanel.locator(".offer-main .amount")).toHaveText("1 250 000,49 ₽");
    await expect(offerPanel.getByText("запрошено 1 250 000,5 ₽, предложено 1 250 000,49 ₽")).toBeAttached();
    await expect(offerPanel.getByText("меньше", { exact: true })).toBeVisible();
    await expect(offerPanel.getByText(/28 ноября 2027/)).toBeVisible();

    const endpoint = `/api/client/applications/${app.id}`;
    await page.route(url => url.pathname === endpoint + "/offer/accept", route => {
      expect(route.request().postDataJSON()).toEqual({ offer_id: offer.id });
      app.status = "FORMALIZING";
      app.allowed_actions = ["SIGN"];
      app.version++;
      return route.fulfill({ json: { application_id: app.id, pending_action: "ACCEPT_PENDING" } });
    });
    await offerPanel.getByRole("button", { name: "Принять предложение" }).click();
    await expect(offerPanel.getByRole("heading", { name: "Подписание договора" })).toBeVisible();
    await expect(offerPanel.locator(".offer-main .amount")).toHaveText("1 250 000,49 ₽");
    await expect(offerPanel.getByText(/28 ноября 2027/)).toBeVisible();
    await page.route(url => url.pathname === endpoint + "/sign", route => {
      app.loan_id = "40000000-0000-4000-8000-000000000099";
      app.allowed_actions = [];
      app.version++;
      return route.fulfill({ status: 202, json: { application_id: app.id, pending_action: "SIGN_PENDING" } });
    });
    const sign = page.waitForRequest(req => new URL(req.url()).pathname === endpoint + "/sign");
    await offerPanel.getByRole("checkbox").check();
    await offerPanel.getByRole("button", { name: "Подписать договор" }).click();
    expect((await sign).postDataJSON()).toEqual({ offer_id: offer.id });
    await expect(page.getByRole("heading", { name: "Кредитная линия открыта" })).toBeVisible();
    await expect(page.getByRole("link", { name: "Перейти к траншам" })).toHaveAttribute("href", `/cabinet/loans/${app.loan_id}#tranches`);
  });
});

test("a client supplies financial inputs to a bank request, including known zero and an unknown month", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.info_request!.requirements = [{
    id: "assessment_input", code: "ASSESSMENT_INPUT", label: "Финансовые сведения", reason: "Нужны помесячные данные",
    field_path: "assessment_input", kind: "FIELD", required_at: "ASSESSMENT", status: "MISSING", accepted_document_types: [], document_ids: [],
  }];
  const { writes, answer } = await serveApplication(page, app, { schema_version: 1, preferences: { priority: "KEEP_AMOUNT" } });
  const send = page.getByRole("button", { name: "Отправить ответ банку" });
  await expect(send).toBeDisabled();
  await page.getByRole("button", { name: "Заполнить финансовые сведения" }).click();
  await page.getByLabel("Доступный денежный резерв").fill("0");
  await page.getByLabel("Доля поступлений от крупнейшего клиента").fill("37,25");
  await page.getByText("Поступления и расходы по месяцам", { exact: true }).click();
  await page.getByLabel("Поступления от клиентов").first().fill("15 000,55");
  await page.getByRole("button", { name: "Сохранить финансовые сведения" }).click();
  await expect(send).toBeEnabled();
  expect(writes).toHaveLength(1);
  const saved = writes[0];
  expect(saved.preferences.priority).toBe("KEEP_AMOUNT");
  expect(saved.financials).toMatchObject({ initial_cash_kopecks: 0, largest_customer_share_bps: 3725, provenance: { quality: "DECLARED", is_mock: false } });
  expect(saved.financials?.months).toHaveLength(12);
  expect(saved.financials?.months?.[0]).toMatchObject({ operating_receipts_kopecks: 1500055, taxes_kopecks: null });
  expect(saved.financials?.months?.[1].operating_receipts_kopecks).toBeNull();
  await page.getByRole("button", { name: "Изменить финансовые сведения" }).click();
  await page.getByLabel("Доступный денежный резерв").fill("50");
  await page.getByRole("button", { name: "Сохранить финансовые сведения" }).click();
  await expect.poll(() => writes.length).toBe(2);
  expect(writes[1].financials?.initial_cash_kopecks).toBe(5000);
  await page.getByLabel("Максимальный платёж в месяц").fill("10500");
  await page.getByRole("button", { name: "Сохранить потребность" }).click();
  await expect.poll(() => writes.length).toBe(3);
  expect(writes[2].preferences.max_payment_kopecks).toBe(1050000);
  expect(writes[2].financials).toEqual(writes[1].financials);
  await send.click();
  await expect.poll(answer).toMatchObject({ request_id: app.info_request!.id });
});

test("saving draft preferences retains the submitted financial input", async ({ page }) => {
  const app = fixture("application-draft-ip-psn") as ClientApplication;
  const financials: NonNullable<AssessmentSubmission["financials"]> = {
    currency: "RUB", provenance: { observed_at: app.created_at, quality: "DECLARED", is_mock: false, source_ref: app.id },
    months: null, initial_cash_kopecks: 12500, debt_schedule_known: null, debt_schedule_through: "", debt_payments: null, largest_customer_share_bps: null,
  };
  const { writes } = await serveApplication(page, app, { schema_version: 1, preferences: { priority: "LOW_PAYMENT" }, financials });
  await page.getByText("Если всю сумму дать не получится", { exact: true }).click();
  await page.getByLabel("Максимальный платёж в месяц").fill("10500");
  await expect.poll(() => writes.length).toBe(1);
  expect(writes[0].financials).toEqual(financials);
  expect(writes[0].preferences.max_payment_kopecks).toBe(1050000);
});

test("a status filter queries the server and resets pagination", async ({ page }) => {
  const filters: string[] = [];
  await page.route(/\/api\/(?:auth|client)\//, async route => {
    const url = new URL(route.request().url());
    if (url.pathname.endsWith("/refresh")) return route.fulfill({ json: { access_token: "test" } });
    if (url.pathname.endsWith("/me")) return route.fulfill({ json: user });
    if (url.pathname.endsWith("/applications")) {
      filters.push(url.searchParams.get("status") ?? "");
      return route.fulfill({ json: { items: [], next_cursor: url.searchParams.has("status") ? null : "older" } });
    }
    return route.fulfill({ json: { items: [] } });
  });
  await page.goto("/cabinet?source=overview");
  await expect(page.getByRole("button", { name: "Показать ещё" })).toBeVisible();
  const status = page.getByRole("combobox", { name: "Статус заявки" });
  await status.selectOption("NEEDS_INFO");
  await expect(page.getByText("Заявок со статусом «Нужны данные» нет.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Показать ещё" })).toHaveCount(0);
  expect(filters).toContain("NEEDS_INFO");
  await page.getByRole("button", { name: "Снять фильтр «Статус заявки — Нужны данные»" }).press("Enter");
  await expect(status).toBeFocused();
  await expect(status).toHaveValue("");
  await expect(page).toHaveURL(/\/cabinet\?source=overview$/);
  await expect(page.getByRole("button", { name: "Показать ещё" })).toBeVisible();
  expect(filters.at(-1)).toBe("");
});

test("the company profile submits historical regimes and a closed period", async ({ page }) => {
  const profile = fixture("company-ip-psn");
  let sent: typeof profile | undefined;
  await page.route(/\/api\/(?:auth|client)\//, async route => {
    const { pathname } = new URL(route.request().url());
    if (pathname.endsWith("/refresh")) return route.fulfill({ json: { access_token: "test" } });
    if (pathname.endsWith("/me")) return route.fulfill({ json: user });
    if (pathname.endsWith("/company")) {
      if (route.request().method() === "PUT") sent = route.request().postDataJSON();
      return route.fulfill({ json: { version: sent ? 2 : 1, profile: sent ?? profile } });
    }
    return route.fulfill({ json: { items: [] } });
  });
  await page.goto("/cabinet/company");
  await page.getByLabel("Режим действует с").fill("2024-01-01");
  await page.getByText("Предыдущие налоговые периоды", { exact: true }).click();
  await page.getByRole("button", { name: "Добавить предыдущий период" }).click();
  const previous = page.getByRole("group", { name: "Период 1", exact: true });
  await previous.getByLabel("С", { exact: true }).fill("2021-01-01");
  await previous.getByLabel("По", { exact: true }).fill("2023-12-31");
  await previous.getByLabel("УСН «Доходы»", { exact: true }).check();
  await previous.getByLabel("НДС в этом периоде").selectOption("PAYER");
  await page.getByRole("button", { name: "Сохранить", exact: true }).click();
  await expect.poll(() => sent?.tax_periods).toEqual([
    { from: "2021-01-01", to: "2023-12-31", regimes: ["USN_INCOME"], vat_status: "PAYER" },
    { ...profile.tax_periods[0], from: "2024-01-01" },
  ]);
});

test("a draft uses its original product terms after a catalog update", async ({ page }) => {
  const app = fixture("application-draft-ip-psn") as ClientApplication;
  app.product_snapshot = { ...product, name: "Исходные условия", min_term_months: 12, max_term_months: 18 };
  await serveApplication(page, app, { schema_version: 1, preferences: { priority: "" } });
  await expect(page.getByText("Финансовые сведения для оценки", { exact: true })).toHaveCount(0);
  await expect(page.getByText("Исходные условия", { exact: true })).toBeVisible();
  await expect(page.getByText("Срок от 12 до 18 месяцев.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Отправить заявку" })).toBeDisabled();
});


test("the financial editor validates debt payments and the balance sheet before writing", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.info_request!.requirements = [{
    id: "assessment_input", code: "ASSESSMENT_INPUT", label: "Финансовые сведения", reason: "Нужны сведения",
    field_path: "assessment_input", kind: "FIELD", required_at: "ASSESSMENT", status: "MISSING", accepted_document_types: [], document_ids: [],
  }];
  app.company = fixture("company-llc-usn");
  const { writes } = await serveApplication(page, app, { schema_version: 1, preferences: { priority: "" } });
  await page.getByRole("button", { name: "Заполнить финансовые сведения" }).click();
  await page.getByText("Действующие долги", { exact: true }).click();
  await page.getByLabel("График платежей по действующим долгам").selectOption("yes");
  await page.getByLabel("По какой месяц известен график").fill("2099-01");
  await page.getByRole("button", { name: "Добавить платёж" }).click();
  await page.getByLabel("Название или номер обязательства").fill("Договор 1");
  await page.getByLabel("Месяц платежа", { exact: true }).fill("2099-02");
  await page.getByLabel("Платёж по обязательству").fill("123,45");
  const save = page.getByRole("button", { name: "Сохранить финансовые сведения" });
  await save.click();
  await expect(page.getByRole("alert").filter({ hasText: "Месяц платежа" })).toBeVisible();
  expect(writes).toHaveLength(0);
  await page.getByLabel("Месяц платежа", { exact: true }).fill("2099-01");
  await page.getByText("Бухгалтерский баланс", { exact: true }).click();
  await page.getByLabel("Включить баланс в сведения").check();
  await page.getByLabel("Дата баланса").fill("2025-12-31");
  for (const [label, value] of [["Активы", "50"], ["Обязательства", "100"], ["Собственный капитал", "-50"], ["Дебиторская задолженность", "0"], ["Кредиторская задолженность", "10"]]) {
    await page.getByLabel(label + ", ₽", { exact: true }).fill(value);
  }
  await save.click();
  await expect.poll(() => writes.length).toBe(1);
  expect(writes[0].financials).toMatchObject({ debt_schedule_known: true, debt_schedule_through: "2099-01",
    debt_payments: [{ obligation_id: "Договор 1", period: "2099-01", amount_kopecks: 12345 }],
    balance_sheet: { as_of: "2025-12-31", equity_kopecks: -5000, receivables_kopecks: 0, provenance: { quality: "DECLARED" } },
  });
});

test("a bank request for one monthly amount only asks for that amount", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  const path = "months.2026-03.taxes_kopecks";
  app.info_request!.requirements = [{
    id: "assessment_input:" + path, code: "ASSESSMENT_INPUT", label: "Налоги за март", reason: "Сумма неизвестна",
    field_path: "financials." + path, kind: "FIELD", required_at: "ASSESSMENT", status: "MISSING", accepted_document_types: [], document_ids: [],
  }];
  const { writes, answer } = await serveApplication(page, app, { schema_version: 1, preferences: { priority: "" } });
  const send = page.getByRole("button", { name: "Отправить ответ банку" });
  await expect(send).toBeDisabled();
  await page.getByRole("button", { name: "Заполнить финансовые сведения" }).click();
  await expect(page.getByLabel("Поступления от клиентов")).toHaveCount(0);
  await expect(page.getByLabel("Доступный денежный резерв")).toHaveCount(0);
  await expect(page.getByText("Действующие долги", { exact: true })).toHaveCount(0);
  await page.getByLabel("Налоги, ₽").fill("0");
  await page.getByRole("button", { name: "Сохранить финансовые сведения" }).click();
  await expect(send).toBeEnabled();
  expect(writes[0].financials?.months).toHaveLength(1);
  expect(writes[0].financials?.months?.[0]).toMatchObject({ period: "2026-03", taxes_kopecks: 0 });
  await send.click();
  await expect.poll(answer).toMatchObject({ request_id: app.info_request!.id });
});

test("BANK-01: a client sees the agreed differentiated schedule before acceptance", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.status = "OFFER_AVAILABLE";
  app.info_request = undefined;
  app.allowed_actions = ["ACCEPT_OFFER", "DECLINE_OFFER"];
  const anchor = new Date("2026-01-01T00:00:00Z");
  await page.clock.install({ time: anchor });
  const due = "2026-02-01";
  app.offer = {
    id: "00000000-0000-4000-8000-000000000099", kind: "OFFER", product_id: app.product_id,
    product_version: 1, product_name: "Кредит", amount: { amount_kopecks: 100_000_000, currency: "RUB" },
    term_months: 12, rate_bps: 1800, explanation: "Проверьте график до принятия предложения.",
    expires_at: "2026-01-02T00:00:00Z",
    credit_terms: { financing_mode: "SINGLE", repayment_method: "DIFFERENTIATED", interest_day_count: "ACT_365_FIXED", security_requirements: [],
      schedule_date: anchor.toISOString().slice(0, 10), payment_limit_kopecks: 9_900_000,
      payment_schedule: [{ number: 1, period: due.slice(0, 7), due_date: due, payment_kopecks: 9_862_098, principal_kopecks: 8_333_333, interest_kopecks: 1_528_765, balance_kopecks: 91_666_667 }],
    },
  };
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const offer = page.locator("#offer");
  await expect(offer.getByText("Дифференцированные платежи", { exact: true })).toBeVisible();
  await expect(offer.getByText(/Максимальный платёж:.*98.*620,98/)).toBeVisible();
  await expect(offer.getByRole("table")).toContainText(/83.*333,33/);
  await expect(offer.getByRole("table")).toContainText(/15.*287,65/);
  await expect(offer.getByRole("button", { name: "Принять предложение", exact: true })).toBeVisible();

  // Once those dates have passed the UI asks for new terms instead of signing blindly.
  app.offer.credit_terms!.payment_schedule![0].due_date = "2020-02-01";
  await page.reload();
  await expect(page.getByText(/Даты графика устарели/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Принять предложение", exact: true })).toHaveCount(0);
});

test('client can review by asking in chat and must upload a replacement before replying to the bank', async ({ page }) => {
  const app = fixture('application-needs-info') as ClientApplication;
  const period = { from: '2026-01-01', to: '2026-01-31' };
  const original = { id: '10000000-0000-4000-8000-000000000001', document_type: 'BANK_STATEMENT' as const, file_name: 'Выписка.txt', sha256: 'a'.repeat(64), uploaded_at: app.created_at, is_mock: false, coverage_period: period, requirement_id: 'statement' };
  const replacement = { ...original, id: '10000000-0000-4000-8000-000000000002', file_name: 'Уточнение.txt', sha256: 'b'.repeat(64) };
  app.documents = [original];
  app.info_request!.requirements = [{ id: 'statement', code: 'CASH_FLOW', kind: 'DOCUMENT', label: 'Выписка банка', reason: 'Приложите исправленный файл', status: 'PROVIDED', period, accepted_document_types: ['BANK_STATEMENT'], document_ids: [original.id], required_at: 'ON_REQUEST' }];
  const { answer } = await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const base = `/api/client/applications/${app.id}/documents`;
  let reads = 0;
  await page.route(url => url.pathname === `${base}/${original.id}/content`, route => {
    expect(route.request().headers().authorization).toBe('Bearer test');
    reads++;
    return route.fulfill({ body: 'Выписка по расчётному счёту\nИНН: 7700000001', contentType: 'text/plain' });
  });
  const send = page.getByRole('button', { name: 'Отправить ответ банку' });
  await expect(send).toBeDisabled();
  const slot = page.locator('.doc-slot').filter({ hasText: 'Для ответа банку приложите исправленную версию.' });
  await expect(slot).toContainText('ранее приложен');
  await expect(slot).not.toHaveClass(/doc-slot-done/);
  const dialog = await openAssistant(page);
  const input = dialog.getByPlaceholder('Вопрос о вашей заявке');
  expect(reads).toBe(0);
  await input.fill('Проверь мою выписку');
  await input.press('Enter');
  await expect(page.getByText('Что стоит уточнить', { exact: true })).toBeVisible();
  expect(reads).toBe(1);
  await expect(page.getByRole('button', { name: 'Перенести в форму запроса' })).toHaveCount(0);
  expect(answer()).toBeUndefined();
  await dialog.getByRole('button', { name: 'Закрыть', exact: true }).click();
  await expect(dialog).toBeHidden();
  await page.route(url => url.pathname === base, route => {
    expect(route.request().method()).toBe('POST');
    app.documents = [...app.documents, replacement];
    return route.fulfill({ status: 201, json: replacement });
  });
  await expect(slot.getByRole("button", { name: /Добавить выписку|Заменить файл/ })).toBeDisabled();
  await slot.getByLabel("С", { exact: true }).fill(period.from);
  await slot.getByLabel("По", { exact: true }).fill(period.to);
  await page.locator('.doc-slot input[type="file"]').first().setInputFiles({ name: replacement.file_name, mimeType: 'text/plain', buffer: Buffer.from(`ИНН: ${app.company.inn}`) });
  await expect(send).toBeEnabled();
  await send.click();
  await expect.poll(answer).toMatchObject({ document_ids: [replacement.id] });
});

test("draft guidance follows unsaved values and only asks for a document required at submission", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.status = "DRAFT";
  app.allowed_actions = ["EDIT_DRAFT", "SUBMIT", "UPLOAD_DOCUMENT"];
  delete app.info_request;
  delete app.form;
  app.draft_fields = { purpose: "WORKING_CAPITAL", term_months: 7 };
  const needed = { id: "statement", kind: "DOCUMENT", label: "Выписка за квартал", reason: "Проверка оборотов",
    status: "MISSING", required_at: "SUBMIT", accepted_document_types: ["BANK_STATEMENT"], document_ids: [] } as const;
  app.requirements_plan = { ...app.requirements_plan!, can_submit: false, route: "STANDARD", reason_codes: [], items: [
    { ...needed, accepted_document_types: ["BANK_STATEMENT"], document_ids: [] },
    { ...needed, id: "later", label: "Баланс по запросу", required_at: "ON_REQUEST", accepted_document_types: ["ACCOUNTING_REPORT"], document_ids: [] },
  ] };
  const { answer } = await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const dialog = await openAssistant(page);
  const log = dialog.getByRole("log");
  await askAssistant(dialog, "Что делать дальше?");
  await log.getByRole("link", { name: "Укажите сумму кредита." }).click();
  await expect(page.locator("#amount")).toBeFocused();
  await expect(page.locator("#amount")).toHaveAttribute("data-assistant-focus", "");
  await expect(dialog).toBeHidden();
  await page.locator("#amount").fill("1000000");
  await openAssistant(page);
  await expect(log.getByRole("link", { name: "Укажите сумму кредита." })).toBeVisible();
  await askAssistant(dialog, "Что делать дальше?");
  await expect(log).not.toContainText("Баланс по запросу");
  await expect(log).not.toContainText("Недоступные действия");
  await log.getByRole("link", { name: /Приложите документ «Выписка за квартал»/ }).click();
  await expect(dialog).toBeHidden();
  await expect(page.locator('[id="help-target-requirement:statement"]')).toBeFocused();
  expect(answer()).toBeUndefined();
});

test("a free-text next-step question opens the requested financial field without sending an answer", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  const path = "months.2026-01.operating_receipts_kopecks";
  app.info_request!.requirements = [{
    id: "assessment_input:" + path, code: "ASSESSMENT_INPUT", kind: "FIELD", field_path: "assessment_input." + path,
    label: "Поступления от клиентов за январь", reason: "Уточнение поступлений", status: "MISSING", required_at: "ASSESSMENT", accepted_document_types: [], document_ids: [],
  }, {
    id: "assessment_input:initial_cash_kopecks", code: "ASSESSMENT_INPUT", kind: "FIELD", field_path: "assessment_input.initial_cash_kopecks",
    label: "Доступный денежный резерв", reason: "Уточнение резерва", status: "MISSING", required_at: "ASSESSMENT", accepted_document_types: [], document_ids: [],
  }];
  const { writes, answer } = await serveApplication(page, app, { schema_version: 1, preferences: {} });
  await expect(page.locator("#financial-open")).toBeVisible();
  const chat = await openAssistant(page);
  await chat.getByRole("textbox").fill("Что мне ещё нужно заполнить?");
  await chat.getByRole("button", { name: "Отправить", exact: true }).click();
  await chat.getByRole("link", { name: /Поступления от клиентов за январь/ }).click();
  const receipts = page.locator('[id="financial-field:' + path + '"]');
  await expect(receipts).toBeFocused();
  await expect(receipts).toHaveAttribute("data-assistant-focus", "");
  await expect(chat).toBeHidden();
  await page.getByText("Поступления и расходы по месяцам", { exact: true }).click();
  await openAssistant(page);
  await chat.getByRole("link", { name: /Поступления от клиентов за январь/ }).click();
  await expect(receipts).toBeFocused();
  await receipts.fill("0");
  await openAssistant(page);
  await askAssistant(chat, "Что делать дальше?");
  await chat.getByRole("link", { name: /Заполните показатель «Доступный денежный резерв»/ }).click();
  await expect(page.getByLabel("Доступный денежный резерв")).toBeFocused();
  expect(writes).toHaveLength(0);
  expect(answer()).toBeUndefined();
});

test("new attachment shows a saved check, mixed help hides internal rule sources and lost access never reads the file", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.documents = [];
  app.info_request!.requirements = [{ id: "cash", code: "CASH_FLOW", kind: "DOCUMENT", label: "Выписка", reason: "Проверка оборотов", status: "MISSING", accepted_document_types: ["BANK_STATEMENT"], document_ids: [], required_at: "ON_REQUEST" }];
  const { answer } = await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const root = "/api/client/applications/" + app.id;
  const file = { id: "10000000-0000-4000-8000-000000000021", sha256: "c".repeat(64), file_name: "Выписка.txt", document_type: "BANK_STATEMENT" as const, is_mock: false, uploaded_at: app.created_at, requirement_id: "cash" };
  let ready = false, contentReads = 0, forbidden = false;
  await page.route(url => url.pathname === root + "/documents", route => {
    app.documents = [file];
    return route.fulfill({ status: 201, json: file });
  });
  await page.route(url => url.pathname.endsWith("/" + file.id + "/analysis"), route => {
    expect(route.request().headers().authorization).toBe("Bearer test");
    if (forbidden) return route.fulfill({ status: 404, json: { status: 404, code: "DOCUMENT_NOT_FOUND", title: "Документ недоступен" } });
    return route.fulfill({ json: {
      document_id: file.id, sha256: file.sha256, profile_version: "v1", revision: 1, state: ready ? "needs_review" : "queued", fields: [],
      checks: ready ? [{ code: "totals", label: "Обороты", status: "issue", message: "Остатки расходятся на копейку.", source: "Строка 12" }] : [],
    } });
  });
  await page.route(url => url.pathname.endsWith("/" + file.id + "/content"), route => { contentReads++; return route.abort(); });
  const requests: string[] = [];
  await page.route(url => url.pathname === root + "/help", route => {
    if (route.request().method() === "GET") return route.fulfill({ json: { context_id: "ctx", source_revision: "r1", catalog_version: "smart-credit-help-v1" } });
    requests.push(route.request().postDataJSON().question);
    return route.fulfill({ json: { blocks: [{ items: [{ text: "Покрытие рассчитано по данным заявки." }, { text: "Выписка подтверждает период оборотов." }] }],
      evidence: [{ id: "requirement-rule", source_ref: "rule:REQ.CASH_FLOW.COVERAGE@1", label: "Выписка · REQ.CASH_FLOW.COVERAGE · версия 1" },
        { id: "internal", source_ref: "private", label: "Внутренний комментарий" }] } });
  });
  await page.locator('.doc-slot input[type="file"]').first().setInputFiles({ name: file.file_name, mimeType: "text/plain", buffer: Buffer.from("Текст выписки") });
  const card = page.getByRole("region", { name: "Проверка документов" });
  await expect(card).toContainText("В очереди на проверку");
  ready = true;
  await card.getByRole("button", { name: "Расхождение · Обороты · Выписка.txt" }).click();
  await expect(card).toContainText("Строка 12");
  expect(contentReads).toBe(0);
  const dialog = await openAssistant(page);
  const input = dialog.getByPlaceholder("Вопрос о вашей заявке");
  await input.fill("Проверь выписку, посчитай покрытие и объясни правило");
  await input.press("Enter");
  const log = dialog.getByRole("log");
  await expect(log.getByText(/Остатки расходятся на копейку/).first()).toBeVisible();
  if (process.env.VITE_ASSISTANT_ADVISOR_ENABLED === "false") {
    expect(requests).toHaveLength(0);
    await expect(log).not.toContainText("Покрытие рассчитано");
  } else {
    await expect(log.getByText("Покрытие рассчитано по данным заявки.", { exact: true })).toBeVisible();
    await expect(log.getByText("На чём основан ответ")).toHaveCount(0);
    await expect(log).not.toContainText("REQ.CASH_FLOW.COVERAGE");
    await expect(log).not.toContainText("Внутренний комментарий");
    expect(requests).toHaveLength(1);
    expect(requests[0]).toMatch(/посчитай покрытие.*объясни правило/i);
    expect(requests[0]).not.toMatch(/выписку/i);
  }
  forbidden = true;
  await input.fill("Проверь документы");
  await input.press("Enter");
  await expect(log.getByText("Документ недоступен").last()).toBeVisible();
  await expect(log).not.toContainText("Остатки расходятся на копейку");
  await dialog.getByRole("button", { name: "Закрыть", exact: true }).click();
  await openAssistant(page);
  await expect(log).not.toContainText("Остатки расходятся на копейку");
  expect(contentReads).toBe(0);
  expect(answer()).toBeUndefined();
});

test("standalone status uses the same narrow context for GET and POST without screen or chat data", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const methods: string[] = [];
  await page.route(url => url.pathname.endsWith("/help"), route => {
    const request = route.request();
    const enabled = process.env.VITE_ASSISTANT_ADVISOR_ENABLED !== "false";
    expect(new URL(request.url()).searchParams.get("projection")).toBe(enabled ? "status" : null);
    methods.push(request.method());
    if (request.method() === "GET") return route.fulfill({ json: { context_id: "ctx", source_revision: "r1", catalog_version: "smart-credit-help-v1" } });
    const body = request.postDataJSON();
    expect(body.question).toBe(methods.length === 2 ? "Подскажите, почему моя заявка застряла?" : "На каком этапе заявка?");
    expect(Object.hasOwn(body, "untrusted_screen")).toBe(false);
    expect(Object.hasOwn(body, "untrusted_history")).toBe(false);
    return route.fulfill({ json: { blocks: [{ items: [{ text: "Банк ожидает ответ по заявке." }] }] } });
  });
  const dialog = await openAssistant(page);
  const shortcut = dialog.getByRole("button", { name: "На каком этапе заявка?" });
  const input = dialog.getByPlaceholder("Вопрос о вашей заявке");
  await input.fill("Подскажите, почему моя заявка застряла?");
  await input.press("Enter");
  await expect(dialog.getByRole("log")).toContainText("Банк ожидает ответ по заявке.");
  await input.fill("Ещё один вопрос");
  await shortcut.click();
  await expect(dialog.getByRole("log").getByText("Банк ожидает ответ по заявке.", { exact: true })).toHaveCount(2);
  await expect(input).toHaveValue("Ещё один вопрос");
  expect(methods).toEqual(["GET", "POST", "GET", "POST"]);
});

test("help clears previous revisions and keeps conversation history out of requests", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  let revision = "A", contextId = "first";
  const histories: string[][] = [];
  await page.route(url => url.pathname.endsWith("/help"), route => {
    if (route.request().method() === "GET") return route.fulfill({ json: { context_id: contextId, source_revision: revision, catalog_version: "smart-credit-help-v1" } });
    const body = route.request().postDataJSON();
    expect(Object.hasOwn(body, "untrusted_history")).toBe(false);
    histories.push(body.untrusted_history ?? []);
    return route.fulfill({ json: { context_id: contextId, source_revision: revision, blocks: [{ items: [{ text: "Ответ номер " + histories.length }] }] } });
  });
  const dialog = await openAssistant(page);
  const input = dialog.getByPlaceholder("Вопрос о вашей заявке");
  for (let i = 1; i <= 4; i++) {
    if (i === 2) revision = "B";
    if (i === 4) contextId = "second";
    await input.fill("Вопрос номер " + i);
    await input.press("Enter");
    await expect(dialog.getByRole("log").getByText("Ответ номер " + i)).toBeVisible();
  }
  expect(histories).toEqual([[], [], [], []]);
  await expect(dialog.getByRole("log")).not.toContainText("Ответ номер 3");
});

test("financial evidence opens the matching offer and confirmed amounts and detects a changed source", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.status = "OFFER_AVAILABLE";
  app.allowed_actions = [];
  app.offer = { id: "40000000-0000-4000-8000-000000000021", kind: "COUNTER_OFFER", product_id: app.product_id,
    product_version: 1, product_name: "Оборотный кредит", amount: { amount_kopecks: 300000000, currency: "RUB" },
    term_months: 18, rate_bps: 1800, expires_at: new Date(Date.now() + 86400000).toISOString(), explanation: "" };
  const revision = "client:" + app.version + ":4";
  let current = revision;
  await serveApplication(page, app, { schema_version: 1, preferences: { purchase_need: {
    confirmed: true, mode: "STAGED", total_kopecks: 500000000, required_now_kopecks: 280000000, own_funds_kopecks: 0,
  } } });
  await page.route(url => url.pathname.endsWith("/help"), route => route.fulfill({ json: route.request().method() === "GET"
    ? { catalog_version: "smart-credit-help-v1", context_id: "finance", source_revision: current }
    : { context_id: "finance", source_revision: revision, blocks: [{ kind: "BLOCK_KIND_DETAILS", items: [{ text: "На первый этап средств хватает." }] }],
      evidence: [{ id: "offer", label: "Действующая оферта", source_ref: "offer:" + app.offer!.id },
        { id: "budget", label: "Подтверждённый бюджет", source_ref: "assessment-input:" + revision },
        { id: "private", label: "Служебная запись", source_ref: "internal:42" }] } }));
  const chat = await openAssistant(page);
  await askAssistant(chat, "Хватит ли денег на закупку?");
  await chat.getByText("На чём основан ответ").click();
  await expect(chat.getByText("Служебная запись")).toHaveCount(0);
  const offer = chat.getByRole("button", { name: "Действующая оферта" });
  await offer.click();
  await expect(chat.getByRole("status").filter({ hasText: "Оборотный кредит" })).toContainText(/3\s*000\s*000/u);
  const budget = chat.getByRole("button", { name: "Подтверждённый бюджет" });
  await budget.click();
  await expect(chat.getByRole("status").filter({ hasText: "Первый этап" })).toContainText(/2\s*800\s*000/u);
  current = revision + "-new";
  await budget.click();
  await expect(chat.getByRole("status").filter({ hasText: "Источник изменился" })).toBeVisible();
  await expect(chat.getByRole("status").filter({ hasText: "Первый этап" })).toHaveCount(0);
});

for (const legalForm of ["IP", "LLC"]) {
  test(`a ${legalForm} client sees the bank request and replies with the corrected reporting period`, async ({ page }) => {
    const app = fixture("application-needs-info") as ClientApplication;
    app.company = fixture(legalForm === "LLC" ? "company-llc-usn" : "company-ip-psn");
    const period = { from: "2025-11-01", to: "2026-10-31" };
    const paths = ["company.financial_period", "company.revenue_12m", "company.profit_12m", "company.obligations_as_of", "company.obligations", "company.tax_periods"];
    app.info_request!.requirements = app.requirements_plan!.items.filter(item => paths.includes(item.field_path ?? ""));
    expect(app.info_request!.requirements).toHaveLength(6);
    app.requirements_plan!.reference_date = "2026-11-29";
    app.requirements_plan!.reason_codes = ["FINANCIAL_PERIOD_UNSUPPORTED", "DEBT_DATE_STALE", "TAX_REGIME_REQUIRES_REVIEW"];
    const profile = { ...app.company, obligations_as_of: "2026-10-20", financial_period: { from: "2025-10-01", to: "2026-09-30" } };
    const reviewing = { ...app, status: "UNDER_REVIEW" as const, stage_label: "На рассмотрении", info_request: undefined, allowed_actions: [] };
    const { answer } = await serveApplication(page, reviewing, { schema_version: 1, preferences: {} }, profile);
    await expect(page.getByRole("heading", { name: "На рассмотрении" })).toBeVisible();
    Object.assign(reviewing, app, { version: app.version + 1 });
    const submit = page.locator("#info-submit");
    await page.locator("#info-COMPANY_REVENUE_12M").fill("1500000");
    await page.locator("#info-COMPANY_PROFIT_12M").fill("0");
    await page.locator("#info-COMPANY_OBLIGATIONS").fill("0");
    await expect(page.getByText(/В разделе «Компания» укажите период/).first()).toContainText("01.11.2025 — 31.10.2026");
    await expect(submit).toBeDisabled();
    await expect(page.getByText(/Обновите в профиле дату остатка долга/).first()).toContainText("29 октября 2026");
    const profileLink = page.getByRole("link", { name: /Открыть сведения о бизнесе/ });
    const opened = page.waitForEvent("popup");
    await profileLink.click();
    const companyPage = await opened;
    await companyPage.getByLabel("Начало периода", { exact: true }).fill(period.from);
    await companyPage.getByLabel("Конец периода", { exact: true }).fill(period.to);
    await companyPage.getByLabel("Долг указан на дату").fill("2026-10-29");
    await companyPage.getByRole("button", { name: "Сохранить", exact: true }).click();
    await expect(companyPage.getByText("Сохранено", { exact: true })).toBeVisible();
    await companyPage.close();
    await page.bringToFront();
    await expect(page.getByText(/Отчётный период в ответе банку/)).toContainText("31 октября 2026");
    await expect(submit).toBeEnabled();
    await submit.click();
    await expect(submit).toBeHidden();
    await expect.poll(answer).toMatchObject({ company: { financial_period: period, obligations_as_of: "2026-10-29", obligations: { amount_kopecks: 0 },
      revenue_12m: { amount_kopecks: 150000000 }, profit_12m: { amount_kopecks: 0 } } });
  });
}

test("a manual reporting period in the draft explains when documents will be determined", async ({ page }) => {
  const app = fixture("application-draft-ip-psn") as ClientApplication;
  app.requirements_plan = { ...app.requirements_plan!, route: "MANUAL_REVIEW", reference_date: "2026-11-29",
    reason_codes: ["FINANCIAL_PERIOD_UNSUPPORTED"], items: app.requirements_plan!.items.filter(item => item.kind === "FIELD") };
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const docs = page.getByRole("region", { name: "Документы", exact: true });
  await expect(docs).toContainText("01.11.2025 — 31.10.2026");
  await expect(docs).toContainText("Банк уточнит список документов");
});

for (const width of [1440, 390]) {
  test(`company facts keep their cards after the application leaves review at ${width}px`, async ({ page }, testInfo) => {
    const app = fixture("application-needs-info") as ClientApplication;
    app.documents = [...paymentDocuments, agreeingPaymentDocument];
    await page.setViewportSize({ width, height: 900 });
    await serveApplication(page, app, { schema_version: 1, preferences: {} });
    const summary = page.locator("details.summary");
    await summary.locator(":scope > summary").click();
    await expect(summary.locator(".summary-documents > summary")).toHaveText("Документы 3");
    await expect(summary.getByRole("list", { name: "Документы" })).toBeHidden();
    const cards = summary.locator(".company-snapshot-cards");
    for (const label of ["Компания", "ИНН", "Налоговые периоды", "Отчётный период", "Выручка за 12 мес.", "Прибыль за 12 мес.", "Кредиты и займы"]) {
      await expect(cards.getByText(label, { exact: true })).toBeVisible();
    }
    expect(await cards.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
    await page.evaluate(() => document.fonts.ready);
    await summary.screenshot({ path: testInfo.outputPath(`application-${width}.png`), animations: "disabled" });
  });
}
test("the client document link opens signing without another submission or offer decision", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  app.status = "FORMALIZING";
  app.info_request = undefined;
  app.allowed_actions = ["SIGN"];
  app.offer = {
    id: "40000000-0000-4000-8000-000000000021", kind: "OFFER", product_id: app.product_id,
    product_version: 1, product_name: product.name, amount: app.form?.amount ?? { amount_kopecks: 100_000_000, currency: "RUB" },
    term_months: 12, rate_bps: 1800, expires_at: "2030-12-01T00:00:00Z", explanation: "Условия согласованы агентом",
  };
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  await page.goto(`/cabinet/applications/${app.id}#documents`);
  await expect(page.locator("#documents").getByRole("heading", { name: "Подписание договора" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Принять предложение", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Отправить заявку", exact: true })).toHaveCount(0);
  await expect(page.locator("#documents").getByRole("button", { name: "Подписать договор", exact: true })).toBeDisabled();
});


test("a direct application stops polling for an absent partner folder", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  await page.goto("about:blank");
  let reads = 0;
  await page.clock.install();
  await page.route(url => url.pathname.endsWith("/partner-collection"), route => {
    reads++;
    return route.fulfill({ status: 404, json: { code: "NOT_FOUND" } });
  });
  await page.goto("/cabinet/applications/" + app.id);
  await expect.poll(() => reads).toBeGreaterThan(0);
  // StrictMode can cancel and restart the initial read on mount.
  await page.clock.runFor(500);
  const initialReads = reads;
  await page.clock.runFor(11_000);
  expect(reads).toBe(initialReads);
  await expect(page.getByRole("heading", { name: "Запросы по папке" })).toHaveCount(0);
});

test("a borrower replaces a PDF for a partner collection request before sending it", async ({ page }) => {
  const app = fixture("application-needs-info") as ClientApplication;
  await serveApplication(page, app, { schema_version: 1, preferences: {} });
  const base = `**/api/client/applications/${app.id}/partner-collection`;
  const item = { kind: "DOCUMENT", requirement_id: "statement", document_type: "BANK_STATEMENT" };
  const task = { item, recipient: "BORROWER_DIRECT", version: 1, status: "OPEN" };
  await page.route(base, route => route.fulfill({ json: { items: [task] } }));
  await page.route(base + "/statement/answer", route => {
    expect(route.request().postDataBuffer()?.toString()).toContain("updated.pdf");
    task.status = "ANSWERED";
    return route.fulfill({ status: 204 });
  });
  await page.reload();
  const card = page.locator("section").filter({ has: page.getByRole("heading", { name: "Запросы по папке" }) });
  const picker = card.getByLabel("Файл PDF");
  const send = card.getByRole("button", { name: "Отправить банку" });
  await expect(send).toBeDisabled();
  for (const name of ["initial.pdf", "updated.pdf"]) {
    await picker.setInputFiles({ name, mimeType: "application/pdf", buffer: Buffer.from("%PDF-test") });
    await expect(card.getByText(name)).toBeVisible();
  }
  await send.click();
  await expect(card.getByText("Ответ получен")).toBeVisible();
});
