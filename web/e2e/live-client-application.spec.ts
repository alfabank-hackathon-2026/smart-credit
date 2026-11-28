import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import type { AssessmentSubmission, ClientApplication } from "../src/api/types";

const fixture = (name: string) => JSON.parse(readFileSync(new URL(`../../seed/profile-requirements/${name}.json`, import.meta.url), "utf8"));
const product = fixture("product-v2");
const user = { id: "test", full_name: "Test", email: "test@example.test", role: "CLIENT", can_submit: true };

async function serveApplication(page: Page, app: ClientApplication, initial: AssessmentSubmission) {
  const path = "/api/client/applications/" + app.id;
  const writes: AssessmentSubmission[] = [];
  let submission = initial;
  let answered: unknown;
  await page.route(/\/api\/(?:auth|client)\//, async route => {
    const request = route.request();
    const { pathname } = new URL(request.url());
    if (pathname.endsWith("/refresh")) return route.fulfill({ json: { access_token: "test" } });
    if (pathname.endsWith("/me")) return route.fulfill({ json: user });
    if (pathname.endsWith("/products")) return route.fulfill({ json: { items: [product] } });
    if (pathname === path) return route.fulfill({ json: app });
    if (pathname.endsWith("/assessment-input")) {
      if (request.method() === "PUT") {
        expect(request.headers()["if-match"]).toBe('"' + app.version + '"');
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
  await page.goto("/cabinet");
  await expect(page.getByRole("button", { name: "Показать ещё" })).toBeVisible();
  await page.getByLabel("Статус заявки").selectOption("NEEDS_INFO");
  await expect(page.getByText("Заявок со статусом «Нужны данные» нет.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Показать ещё" })).toHaveCount(0);
  expect(filters).toContain("NEEDS_INFO");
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
  const input = page.getByPlaceholder('Вопрос о вашей заявке');
  expect(reads).toBe(0);
  await input.fill('Проверь мою выписку');
  await input.press('Enter');
  await expect(page.getByText('Что стоит уточнить', { exact: true })).toBeVisible();
  expect(reads).toBe(1);
  await expect(page.getByRole('button', { name: 'Перенести в форму запроса' })).toHaveCount(0);
  expect(answer()).toBeUndefined();
  await page.route(url => url.pathname === base, route => {
    expect(route.request().method()).toBe('POST');
    app.documents = [...app.documents, replacement];
    return route.fulfill({ status: 201, json: replacement });
  });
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
  const next = page.getByRole("button", { name: "Что делать дальше" });
  const log = page.getByRole("log");
  await next.click();
  await log.getByRole("link", { name: "Укажите сумму кредита." }).click();
  await expect(page.locator("#amount")).toBeFocused();
  await expect(page.locator("#amount")).toHaveAttribute("data-assistant-focus", "");
  await page.locator("#amount").fill("1000000");
  await next.click();
  await log.getByRole("link", { name: /Приложите документ «Выписка за квартал»/ }).click();
  await expect(page.locator('[id="help-target-requirement:statement"]')).toBeFocused();
  await expect(log).not.toContainText("Баланс по запросу");
  await expect(log).not.toContainText("Недоступные действия");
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
  const chat = page.getByRole("region", { name: "Помощник" });
  await chat.getByRole("textbox").fill("Что мне ещё нужно заполнить?");
  await chat.getByRole("button", { name: "Отправить", exact: true }).click();
  await chat.getByRole("link", { name: /Поступления от клиентов за январь/ }).click();
  const receipts = page.locator('[id="financial-field:' + path + '"]');
  await expect(receipts).toBeFocused();
  await expect(receipts).toHaveAttribute("data-assistant-focus", "");
  await page.getByText("Поступления и расходы по месяцам", { exact: true }).click();
  await chat.getByRole("link", { name: /Поступления от клиентов за январь/ }).click();
  await expect(receipts).toBeFocused();
  await receipts.fill("0");
  await chat.getByRole("button", { name: "Что делать дальше" }).click();
  await chat.getByRole("link", { name: /Заполните показатель «Доступный денежный резерв»/ }).click();
  await expect(page.getByLabel("Доступный денежный резерв")).toBeFocused();
  expect(writes).toHaveLength(0);
  expect(answer()).toBeUndefined();
});

test("new attachment shows a saved check, mixed help preserves rule sources and lost access never reads the file", async ({ page }) => {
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
  await expect(card).toContainText("Строка 12");
  expect(contentReads).toBe(0);
  const input = page.getByPlaceholder("Вопрос о вашей заявке");
  await input.fill("Проверь выписку, посчитай покрытие и объясни правило");
  await input.press("Enter");
  const log = page.getByRole("log");
  await expect(log).toContainText("Остатки расходятся на копейку");
  if (process.env.VITE_ASSISTANT_ADVISOR_ENABLED === "false") {
    expect(requests).toHaveLength(0);
    await expect(log).not.toContainText("Покрытие рассчитано");
  } else {
    await expect(log).toContainText("Покрытие рассчитано");
    await log.getByText("На чём основан ответ").click();
    await expect(log.getByText(/REQ.CASH_FLOW.COVERAGE/)).toBeVisible();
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
    expect(body.question).toBe("Подскажите, почему моя заявка застряла?");
    expect(Object.hasOwn(body, "untrusted_screen")).toBe(false);
    expect(Object.hasOwn(body, "untrusted_history")).toBe(false);
    return route.fulfill({ json: { blocks: [{ items: [{ text: "Банк ожидает ответ по заявке." }] }] } });
  });
  const input = page.getByPlaceholder("Вопрос о вашей заявке");
  await input.fill("Подскажите, почему моя заявка застряла?");
  await input.press("Enter");
  await expect(page.getByRole("log")).toContainText("Банк ожидает ответ по заявке.");
  expect(methods).toEqual(["GET", "POST"]);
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
  const input = page.getByPlaceholder("Вопрос о вашей заявке");
  for (let i = 1; i <= 4; i++) {
    if (i === 2) revision = "B";
    if (i === 4) contextId = "second";
    await input.fill("Вопрос номер " + i);
    await input.press("Enter");
    await expect(page.getByRole("log").getByText("Ответ номер " + i)).toBeVisible();
  }
  expect(histories).toEqual([[], [], [], []]);
  await expect(page.getByRole("log")).not.toContainText("Ответ номер 3");
});
