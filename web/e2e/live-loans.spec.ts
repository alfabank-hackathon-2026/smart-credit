import { expect, test, type Page } from "@playwright/test";

const loanId = "01010101-0000-4000-8000-000000000001";
const requestId = "01010101-0000-4000-8000-000000000002";
const rub = (amount_kopecks: number) => ({ currency: "RUB", amount_kopecks });
async function servicing(page: Page, role: "CLIENT" | "ANALYST" = "CLIENT") {
  const state = { gets: 0, histories: 0, forbidden: false, loseReply: false, pending: role === "ANALYST", paginated: false, cursorReads: [] as (string | null)[], version: 1, commands: [] as { key: string; etag: string; body: string }[] };
  const prefix = role === "CLIENT" ? "/api/client/loans" : "/api/backoffice/loans";
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    const headers = { ETag: '"' + state.version + '"' };
    if (path === "/api/auth/refresh") return route.fulfill({ json: { access_token: "test-session" } });
    if (path === "/api/auth/me") return route.fulfill({ json: { id: "loan-user", role, full_name: "Тест", email: "user@example.test", can_submit: true } });
    if (!path.startsWith(prefix)) return route.fulfill({ status: 404 });
    if (state.forbidden) return route.fulfill({ status: 403, json: {} });
    const loan = {
      id: loanId, application_id: loanId, org_id: "loan-org", borrower_name: "Тестовая компания", version: state.version, status: "ACTIVE",
      terms: { financing_mode: "SINGLE", security_requirements: [] }, securities: [], as_of_date: "2026-11-01", rate_bps: 1000,
      limit_amount: rub(500000), total_disbursed: rub(500000), principal_outstanding: rub(400000), accrued_interest: rub(200),
      available_limit: rub(0), overdue_interest: rub(0), overdue_principal: rub(0), maturity_date: "2027-11-01",
    };
    if (req.method() === "POST") {
      state.commands.push({ key: req.headers()["idempotency-key"], etag: req.headers()["if-match"], body: req.postData()! });
      if (state.loseReply) return route.abort();
      state.pending = role === "CLIENT";
      state.version++;
      return route.fulfill({ headers, status: role === "CLIENT" ? 202 : 200, json: { id: requestId } });
    }
    if (path === prefix) return route.fulfill({ headers, json: { items: [loan] } });
    if (path === prefix + "/" + loanId) {
      state.gets++;
      return route.fulfill({ headers, json: loan });
    }
    state.histories++;
    if (state.paginated && path.endsWith("/transactions")) {
      state.cursorReads.push(new URL(req.url()).searchParams.get("cursor"));
      return route.fulfill({ headers, json: { items: [], next_cursor: "repeat" } });
    }
    const items = path.endsWith("/repayments") && state.pending ? [{
      id: requestId, loan_id: loanId, kind: "SCHEDULED", amount: rub(12345), status: "PENDING", requested_at: "2026-11-01T00:00:00Z",
    }] : [];
    return route.fulfill({ headers, json: { items } });
  });
  return state;
}

test("reload after lost payment reply reuses the original amount, version and key", async ({ page }) => {
  const state = await servicing(page);
  await page.goto("/cabinet/loans/" + loanId);
  const amount = page.locator("#loan-command-amount");
  await amount.fill("9999999999999999999");
  await expect(page.getByText(/Сумма слишком большая/)).toBeVisible();
  await amount.fill("123,45");
  state.loseReply = true;
  await page.getByRole("button", { name: "Отправить запрос в банк" }).click();
  await expect(page.getByRole("button", { name: "Повторить запрос" })).toBeVisible();
  state.version++;
  await page.reload();
  await expect(amount).toHaveValue("123,45");
  state.loseReply = false;
  await page.getByRole("button", { name: "Повторить запрос" }).click();
  await expect.poll(() => state.commands.length).toBe(2);
  expect(state.commands[1]).toEqual(state.commands[0]);
  expect(state.commands[0].key).toBeTruthy();
  await expect(page.getByText(/Запрос принят/)).toBeVisible();
});

test("unchanged loan version reuses history and loss of access removes financial details", async ({ page }) => {
  const state = await servicing(page);
  await page.clock.install();
  await page.goto("/cabinet/loans/" + loanId);
  await expect(page.getByRole("heading", { name: "График платежей" })).toBeVisible();
  const initialReads = state.histories;
  const initialGets = state.gets;
  await page.clock.runFor(5100);
  await expect.poll(() => state.gets).toBeGreaterThan(initialGets);
  expect(state.histories).toBe(initialReads);
  state.forbidden = true;
  await page.getByRole("button", { name: "Обновить данные" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(page.getByRole("heading", { name: "График платежей" })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Все кредиты" })).toBeVisible();
  await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toBeVisible();
});

test("bank analyst opens a credit and confirms the requested repayment", async ({ page }) => {
  const state = await servicing(page, "ANALYST");
  await page.goto("/bank/loans");
  await expect(page.getByText("Просроченный основной долг", { exact: true })).toBeVisible({ timeout: 2000 });
  await page.getByRole("link", { name: /Кредит №/ }).click();
  const section = page.locator("section").filter({ has: page.getByRole("heading", { name: "Погашения", exact: true }) });
  await section.getByRole("button", { name: "Подтвердить платёж" }).click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(JSON.parse(state.commands[0].body)).toEqual({ outcome: "CONFIRM" });
  expect(state.commands[0].etag).toBe('"1"');
  expect(state.commands[0].key).toBeTruthy();
  await expect(section.getByRole("button", { name: "Подтвердить платёж" })).toHaveCount(0);
});

test("additional history is loaded on demand and a repeated cursor stops pagination", async ({ page }) => {
  const state = await servicing(page);
  state.paginated = true;
  await page.goto("/cabinet/loans/" + loanId);
  const more = page.getByRole("button", { name: "Ещё проводки" });
  await expect(more).toBeVisible({ timeout: 2500 });
  expect(state.cursorReads).toEqual([null]);
  await more.click();
  await expect(page.getByText(/Не удалось получить продолжение истории/)).toBeVisible();
  expect(state.cursorReads).toEqual([null, "repeat"]);
});

test("rejecting a bank operation requires a visible reason and a single decision", async ({ page }) => {
  const state = await servicing(page, "ANALYST");
  await page.goto("/bank/loans/" + loanId);
  const section = page.locator("section").filter({ has: page.getByRole("heading", { name: "Погашения", exact: true }) });
  await section.getByRole("button", { name: "Отклонить" }).click();
  const confirm = section.getByRole("button", { name: "Подтвердить отказ" });
  await expect(confirm).toBeDisabled();
  await section.getByLabel("Причина для клиента").fill("  Уточните сумму платежа.  ");
  await confirm.click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(JSON.parse(state.commands[0].body)).toEqual({ outcome: "REJECT", public_reason: "Уточните сумму платежа." });
});

test("bank verifies collateral only after its supporting document is attached", async ({ page }) => {
  await servicing(page, "ANALYST");
  const application = "/api/backoffice/applications/" + loanId;
  const item = { id: requestId, kind: "COLLATERAL", description: "Оборудование", provider_name: "Компания", status: "PENDING", document_ids: [requestId] };
  let docs: { id: string; document_type: string; file_name: string }[] = [];
  let version = 2;
  let decision: unknown;
  await page.route(url => url.pathname.startsWith(application), route => {
    const path = new URL(route.request().url()).pathname;
    if (path === application) return route.fulfill({ json: {
      id: loanId, status: "MANUAL_REVIEW", product_id: loanId, product_name: "Кредит", product_version: 1,
      company: { name: "Компания", inn: "7707083893", legal_form: "OOO" },
      application: { amount: rub(12345), term_months: 6, purpose: "WORKING_CAPITAL", document_types: [] },
      securities: [item], documents: docs, allowed_actions: ["VIEW"], version, audit_version: version,
      created_at: "2026-11-01T00:00:00Z", updated_at: "2026-11-01T00:00:00Z",
    } });
    if (path === application + "/securities/" + requestId + "/review") {
      decision = { body: route.request().postDataJSON(), version: route.request().headers()["if-match"] };
      item.status = "VERIFIED";
      version++;
      return route.fulfill({ json: item });
    }
    return route.fulfill({ status: 404, json: {} });
  });
  await page.goto("/bank/cases/" + loanId);
  const verify = page.getByRole("button", { name: "Подтвердить обеспечение" });
  await expect(verify).toBeDisabled();
  docs = [{ id: requestId, document_type: "COLLATERAL_DOCUMENT", file_name: "Залог.pdf" }];
  version++;
  await page.reload();
  await verify.click();
  await expect(page.getByRole("heading", { name: /Залог · Проверено банком/ })).toBeVisible();
  expect(decision).toEqual({ body: { status: "VERIFIED" }, version: '"3"' });
});
