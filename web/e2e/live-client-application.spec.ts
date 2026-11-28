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
