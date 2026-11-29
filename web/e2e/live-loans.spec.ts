import { expect, test, type Page } from "@playwright/test";

const loanId = "01010101-0000-4000-8000-000000000001";
const requestId = "01010101-0000-4000-8000-000000000002";
const rub = (amount_kopecks: number) => ({ currency: "RUB", amount_kopecks });
async function servicing(page: Page, role: "CLIENT" | "ANALYST" = "CLIENT", line = false) {
  if (line) await page.clock.setFixedTime(new Date("2026-11-01T12:00:00Z"));
  const state = { gets: 0, histories: 0, forbidden: false, loseReply: false, pending: role === "ANALYST", paginated: false, cursorReads: [] as (string | null)[], version: 1,
    signedSchedule: false, partialPayment: false, scheduleReads: 0, status: "ACTIVE", drawdown: "2027-11-01", available: 500000, lineDebt: 0, requiresSecurity: false,
    portfolioSize: 0, listReads: [] as { cursor: string | null; limit: number; status: string | null }[],
    trancheStatus: "" as "" | "PENDING" | "DISBURSED" | "REJECTED", reason: "",
    commands: [] as { path: string; key: string; etag: string; body: string }[] };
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
      id: loanId, application_id: loanId, org_id: "loan-org", borrower_name: "Тестовая компания", version: state.version, status: state.status,
      terms: { financing_mode: line ? "NON_REVOLVING_LINE" : "SINGLE", drawdown_deadline: line ? state.drawdown : undefined,
        ...(state.signedSchedule && { schedule_date: "2026-11-01", payment_schedule: [{
          number: 1, due_date: "2026-12-01", payment_kopecks: 401000, principal_kopecks: 400000,
          interest_kopecks: 1000, balance_kopecks: 0,
        }] }),
        security_requirements: state.requiresSecurity ? [{ kind: "COLLATERAL", description: "Оборудование" }] : [] }, securities: [], as_of_date: "2026-11-01", rate_bps: 1000,
      limit_amount: rub(500000), total_disbursed: rub(line ? state.lineDebt : 500000), principal_outstanding: rub(line ? state.lineDebt : 400000), accrued_interest: rub(line ? 0 : 200),
      ...(state.partialPayment && { next_payment: {
        id: requestId, due_date: "2026-12-01", status: "PARTIALLY_PAID",
        principal_due: rub(400000), interest_due: rub(1000), principal_paid: rub(200000), interest_paid: rub(750),
      } }),
      available_limit: rub(line ? state.available : 0), overdue_interest: rub(0), overdue_principal: rub(0), maturity_date: "2027-11-01",
    };
    if (req.method() === "POST") {
      state.commands.push({ path, key: req.headers()["idempotency-key"], etag: req.headers()["if-match"], body: req.postData()! });
      if (state.loseReply) return route.abort();
      if (path.endsWith("/tranche-requests")) state.trancheStatus = "PENDING";
      else if (path.includes("/tranche-requests/") && path.endsWith("/decision")) {
        state.trancheStatus = req.postDataJSON().outcome === "APPROVE" ? "DISBURSED" : "REJECTED";
        state.reason = req.postDataJSON().public_reason ?? "";
      } else state.pending = role === "CLIENT";
      state.version++;
      return route.fulfill({ headers, status: role === "CLIENT" ? 202 : 200, json: { id: requestId } });
    }
    if (path === prefix) {
      if (!state.portfolioSize) return route.fulfill({ headers, json: { items: [loan] } });
      const query = new URL(req.url()).searchParams;
      const cursor = query.get("cursor");
      const limit = Number(query.get("limit"));
      const status = query.get("status");
      state.listReads.push({ cursor, limit, status });
      const portfolio = Array.from({ length: state.portfolioSize }, (_, index) => ({
        ...loan,
        id: `01010101-0000-4000-8000-${String(index + 1).padStart(12, "0")}`,
        borrower_name: `Компания ${index + 1}`,
        status: index === state.portfolioSize - 1 ? "CLOSED" : "ACTIVE",
      })).filter(item => !status || item.status === status);
      const offset = Number(cursor ?? 0);
      const end = offset + limit;
      return route.fulfill({ headers, json: { items: portfolio.slice(offset, end), next_cursor: end < portfolio.length ? String(end) : undefined } });
    }
    if (path === prefix + "/" + loanId) {
      state.gets++;
      return route.fulfill({ headers, json: loan });
    }
    state.histories++;
    if (path.endsWith("/schedule")) state.scheduleReads++;
    if (state.paginated && path.endsWith("/transactions")) {
      state.cursorReads.push(new URL(req.url()).searchParams.get("cursor"));
      return route.fulfill({ headers, json: { items: [], next_cursor: "repeat" } });
    }
    if (path.endsWith("/tranche-requests")) return route.fulfill({ headers, json: { items: state.trancheStatus ? [{
      id: requestId, loan_id: loanId, amount: rub(500000), status: state.trancheStatus, requested_at: "2026-11-01T00:00:00Z",
      public_reason: state.reason || undefined,
    }] : [] } });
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

test("a signed client loan shows only its agreed schedule and skips the duplicate history request", async ({ page }) => {
  const state = await servicing(page);
  state.signedSchedule = true;
  await page.goto("/cabinet/loans/" + loanId);
  await page.getByText("Условия и обеспечение", { exact: true }).click();
  const schedule = page.getByRole("region", { name: "Таблица графика платежей" });
  await expect(schedule.getByRole("columnheader", { name: "Остаток" })).toBeVisible();
  await expect(schedule.locator("tbody tr")).toHaveCount(1);
  await expect(page.getByRole("heading", { name: "График платежей", exact: true })).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Проводки" })).toBeVisible();
  expect(state.scheduleReads).toBe(0);
});

test("a partially paid instalment shows the remaining amount above the repayment form on mobile", async ({ page }) => {
  const state = await servicing(page);
  state.partialPayment = true;
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/cabinet/loans/" + loanId);
  const next = page.getByRole("region", { name: "Ближайший платёж по графику" });
  await expect(next.getByText(/2\s?002,5 ₽/)).toBeVisible();
  await expect(next.getByText(/1 декабря 2026/)).toBeVisible();
  const form = page.getByRole("region", { name: "Погашение кредита" });
  expect((await next.boundingBox())!.y).toBeLessThan((await form.boundingBox())!.y);
  await form.getByLabel("Сумма", { exact: true }).fill("2002,50");
  const submit = form.getByRole("button", { name: "Отправить запрос в банк" });
  await expect(submit).toBeEnabled();
  await submit.evaluate(button => button.scrollIntoView({ block: "end" }));
  await expect.poll(() => submit.evaluate(button => {
    const rect = button.getBoundingClientRect();
    return button.contains(document.elementFromPoint(rect.right - 12, rect.bottom - 8));
  })).toBe(true);
  expect(state.commands).toHaveLength(0);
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
  const registry = page.getByRole("table", { name: "Реестр кредитов" });
  await expect(registry.getByRole("columnheader", { name: "Просрочка" })).toBeVisible();
  await page.getByRole("link", { name: /Разовый кредит на/ }).click();
  const section = page.locator("section").filter({ has: page.getByRole("heading", { name: "Погашения", exact: true }) });
  await section.getByRole("button", { name: "Подтвердить платёж" }).click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(JSON.parse(state.commands[0].body)).toEqual({ outcome: "CONFIRM" });
  expect(state.commands[0].etag).toBe('"1"');
  expect(state.commands[0].key).toBeTruthy();
  await expect(section.getByRole("button", { name: "Подтвердить платёж" })).toHaveCount(0);
});

test("bank loan registry replaces rows when paging and resets the cursor after filtering", async ({ page }) => {
  const state = await servicing(page, "ANALYST");
  state.portfolioSize = 43;
  await page.goto("/bank/loans");
  const registry = page.getByRole("table", { name: "Реестр кредитов" });
  const rows = registry.locator("tbody tr");
  const pager = page.getByRole("navigation", { name: "Страницы реестра кредитов" });
  const previous = pager.getByRole("button", { name: "Назад" });
  const next = pager.getByRole("button", { name: "Дальше" });

  await expect(rows).toHaveCount(20);
  await expect(previous).toBeDisabled();
  await next.click();
  await expect(pager.getByRole("status")).toHaveText("Страница 2");
  await expect(rows).toHaveCount(20);
  await expect(rows.first()).toContainText("Компания 21");

  await next.click();
  await expect(rows).toHaveCount(3);
  await expect(next).toBeDisabled();
  await previous.click();
  await expect(rows.first()).toContainText("Компания 21");
  await page.getByRole("button", { name: "Обновить" }).click();
  await expect.poll(() => state.listReads.slice(-2).map(read => read.cursor)).toEqual(["20", "20"]);
  await expect(pager.getByRole("status")).toHaveText("Страница 2");
  await expect(next).toBeEnabled();

  await page.getByLabel("Статус", { exact: true }).selectOption("CLOSED");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("Компания 43");
  await expect(pager).toHaveCount(0);
  expect(state.listReads.slice(-6)).toEqual([
    { cursor: null, limit: 20, status: null },
    { cursor: "20", limit: 20, status: null },
    { cursor: "40", limit: 20, status: null },
    { cursor: "20", limit: 20, status: null },
    { cursor: "20", limit: 20, status: null },
    { cursor: null, limit: 20, status: "CLOSED" },
  ]);

  await page.setViewportSize({ width: 390, height: 844 });
  expect((await rows.first().getByRole("cell").first().boundingBox())?.width).toBeGreaterThanOrEqual(160);
  expect(await registry.evaluate(table => table.parentElement!.scrollWidth > table.parentElement!.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.getByRole("button", { name: "Сбросить фильтры" }).click();
  await expect(page.getByRole("combobox", { name: "Статус", exact: true })).toBeFocused();
  await expect(pager.getByRole("status")).toHaveText("Страница 1");
  await expect(rows.first()).toContainText("Компания 1");
  await expect(rows).toHaveCount(20);
  expect(state.listReads.at(-1)).toEqual({ cursor: null, limit: 20, status: null });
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
      id: loanId, loan_id: loanId, status: "DISBURSED", product_id: loanId, product_name: "Кредит", product_version: 1,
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

test("a newly opened credit line offers a tranche up to the bank's available limit", async ({ page }) => {
  const state = await servicing(page, "CLIENT", true);
  await page.goto("/cabinet/loans/" + loanId);
  const section = page.getByRole("region", { name: "Транши", exact: true });
  const submit = section.getByRole("button", { name: "Запросить транш" });
  const amount = section.getByLabel("Сумма транша, ₽");
  await amount.fill("5000,01");
  await expect(submit).toBeDisabled();
  await amount.fill("5000");
  await submit.click();
  await expect.poll(() => state.commands.length).toBe(1);
  expect(state.commands[0]).toMatchObject({ path: `/api/client/loans/${loanId}/tranche-requests`, etag: '"1"' });
  expect(state.commands[0].key).toBeTruthy();
  expect(JSON.parse(state.commands[0].body)).toEqual({ amount: rub(500000) });
  await expect(section.getByRole("heading", { name: /Ожидает решения банка/ })).toBeVisible();
});

test("a repaid credit line with available funds stays visible and a lost tranche is retried once with its original key", async ({ page }) => {
  const state = await servicing(page, "CLIENT", true);
  state.status = "REPAID";
  await page.goto("/cabinet/loans");
  await page.getByRole("link", { name: "Перейти к траншам" }).click();
  await expect(page.getByRole("heading", { name: "Транши", exact: true })).toBeFocused();
  const amount = page.getByLabel("Сумма транша, ₽");
  await amount.fill("42,37");
  state.loseReply = true;
  await page.getByRole("button", { name: "Запросить транш" }).click();
  const retry = page.getByRole("button", { name: "Повторить запрос" });
  await expect(retry).toBeVisible();
  state.version++;
  state.status = "ACTIVE";
  state.lineDebt = 500;
  await page.reload();
  await expect(amount).toHaveValue("42,37");
  await expect(page.getByLabel("Операция", { exact: true })).toBeDisabled();
  state.loseReply = false;
  await retry.click();
  await expect(page.getByRole("heading", { name: /Ожидает решения банка/ })).toBeVisible();
  expect(state.commands).toHaveLength(2);
  expect(state.commands[1]).toEqual(state.commands[0]);
  expect(JSON.parse(state.commands[0].body)).toEqual({ amount: rub(4237) });
});

test("the bank can approve a fully reserved tranche and reject an unsecured one with a public reason", async ({ page }) => {
  const state = await servicing(page, "ANALYST", true);
  state.available = 0;
  state.trancheStatus = "PENDING";
  await page.goto(`/bank/loans/${loanId}#tranches`);
  const section = page.getByRole("region", { name: "Транши", exact: true });
  const approve = section.getByRole("button", { name: "Выдать транш" });
  await approve.click();
  await expect(section.getByRole("heading", { name: /Выдан$/ })).toBeVisible();
  expect(state.commands[0]).toMatchObject({ path: `/api/backoffice/loans/${loanId}/tranche-requests/${requestId}/decision`, etag: '"1"' });
  expect(JSON.parse(state.commands[0].body)).toEqual({ outcome: "APPROVE" });
  state.trancheStatus = "PENDING";
  state.requiresSecurity = true;
  state.version++;
  await page.reload();
  await expect(approve).toBeDisabled();
  await section.getByRole("button", { name: "Отклонить", exact: true }).click();
  await section.getByLabel("Причина для клиента").fill("Обеспечение не подтверждено");
  await section.getByRole("button", { name: "Подтвердить отказ" }).click();
  await expect(section.getByText("Причина: Обеспечение не подтверждено")).toBeVisible();
  expect(JSON.parse(state.commands[1].body)).toEqual({ outcome: "REJECT", public_reason: "Обеспечение не подтверждено" });
});

test("the deadline is inclusive and an overdue or expired line cannot request a new tranche", async ({ page }) => {
  const state = await servicing(page, "CLIENT", true);
  await page.clock.setFixedTime(new Date("2026-11-01T23:59:00Z"));
  state.drawdown = "2026-11-01";
  await page.goto(`/cabinet/loans/${loanId}`);
  const submit = page.getByRole("button", { name: "Запросить транш" });
  await page.getByLabel("Сумма транша, ₽").fill("1");
  await expect(submit).toBeEnabled();
  state.status = "OVERDUE";
  state.version++;
  await page.getByRole("button", { name: "Обновить данные" }).click();
  await expect(submit).toBeDisabled();
  await expect(page.getByText("Выдача возможна после погашения просрочки.")).toBeVisible();
  state.status = "ACTIVE";
  await page.clock.setFixedTime(new Date("2026-11-02T00:01:00Z"));
  state.version++;
  await page.reload();
  await expect(page.getByText("Срок получения траншей закончился.")).toBeVisible();
  await expect(submit).toBeDisabled();
  expect(state.commands).toHaveLength(0);
});

test("loan pagination restarts at the first page when the portfolio version changes", async ({ page }) => {
  await servicing(page);
  const cursors: (string | null)[] = [];
  await page.route(url => url.pathname === "/api/client/loans", route => {
    const cursor = new URL(route.request().url()).searchParams.get("cursor");
    cursors.push(cursor);
    return cursor ? route.fulfill({ status: 409 }) :
      route.fulfill({ json: { items: [], next_cursor: cursors.includes("old-snapshot") ? undefined : "old-snapshot" } });
  });
  await page.goto("/cabinet/loans");
  await page.getByRole("button", { name: "Ещё кредиты" }).click();
  await expect.poll(() => cursors.slice(-3), { timeout: 2000 }).toEqual([null, "old-snapshot", null]);
  await expect(page.getByText("Кредитов пока нет.", { exact: false })).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
});

test("a bank analyst can find the posting for a settled repayment", async ({ page }) => {
  await servicing(page, "ANALYST");
  const postedAt = "2026-11-02T12:20:00Z";
  const postingId = "01010101-0000-4000-8000-000000000003";
  const headers = { ETag: '"1"' };
  await page.route("**/repayments?*", route => route.fulfill({ headers, json: { items: [{
    id: requestId, loan_id: loanId, kind: "SCHEDULED", status: "POSTED", amount: rub(12345),
    requested_at: "2026-11-01T00:00:00Z", processed_at: postedAt, principal_applied: rub(12000), interest_applied: rub(345),
  }] } }));
  await page.route("**/transactions?*", route => route.fulfill({ headers, json: { items: [{
    id: postingId, loan_id: loanId, request_id: requestId, kind: "REPAYMENT", business_date: "2026-11-02",
    posted_at: postedAt, amount: rub(12345), principal_component: rub(12000), interest_component: rub(345),
  }] } }));
  await page.goto("/bank/loans/" + loanId);
  await page.getByText("Реквизиты проводки", { exact: true }).click();
  await expect(page.getByText(postingId, { exact: true })).toBeVisible();
  await expect(page.getByRole("columnheader", { name: "Время проведения" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Подтвердить демо-поступление" })).toHaveCount(0);
});

for (const role of ["CLIENT", "ANALYST"] as const) {
  test(`posting columns and mobile labels keep each value separate for ${role}`, async ({ page }, testInfo) => {
    await servicing(page, role);
    const issuance = {
      id: loanId, loan_id: loanId, business_date: "2026-11-29", posted_at: "2026-11-29T07:00:00Z",
      kind: "DISBURSEMENT", amount: rub(100000000), principal_component: rub(100000000), interest_component: rub(0),
    };
    await page.route("**/transactions?*", route => route.fulfill({ headers: { ETag: '"1"' }, json: { items: [
      issuance, { ...issuance, id: requestId, kind: "REPAYMENT", amount: rub(1234567), principal_component: rub(1200000), interest_component: rub(34567) },
    ] } }));
    await page.goto((role === "CLIENT" ? "/cabinet" : "/bank") + "/loans/" + loanId);
    const panel = page.locator("#loan-transactions");
    const table = panel.getByRole("table", { name: "Проводки" });
    const columns = table.getByRole("columnheader");
    await expect(columns).toHaveCount(6);
    const cells = table.getByRole("row").nth(1).getByRole("cell");
    await expect(cells.nth(3)).toHaveAccessibleName(/1\s000\s000\s₽/);
    const content = cells.locator("span:last-child");
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      await panel.scrollIntoViewIfNeeded();
      const rects = await content.evaluateAll(elements => elements.map(element => {
        const range = document.createRange();
        range.selectNodeContents(element);
        return range.getBoundingClientRect().toJSON();
      }));
      if (width === 1440) {
        expect(rects.slice(1).every((rect, i) => rect.left - rects[i].right >= 16)).toBe(true);
      } else {
        const labels = cells.locator(".posting-label");
        for (const label of await labels.all()) await expect(label).toBeVisible();
        expect(await labels.allTextContents()).toEqual(await columns.allTextContents());
        expect(rects.slice(1).every((rect, i) => rect.top > rects[i].bottom)).toBe(true);
        expect(await table.evaluate(el => el.parentElement!.scrollWidth <= el.parentElement!.clientWidth)).toBe(true);
      }
      if (role === "CLIENT" && width !== 320) await panel.screenshot({ path: testInfo.outputPath(`postings-${width}.png`) });
    }
  });
}
