import { expect, test, type Page } from "@playwright/test";

const partnerId = "01010101-0000-4000-8000-000000000010";
const caseId = "01010101-0000-4000-8000-000000000011";
const applicationId = "01010101-0000-4000-8000-000000000014";
const statementId = "01010101-0000-4000-8000-000000000012";
const payoutId = "01010101-0000-4000-8000-000000000013";
const rub = (amount_kopecks: number) => ({ currency: "RUB", amount_kopecks });
const tariff = { rule_version: 2, rate_bps: 110, basis: "POSTED_DISBURSEMENT", currency: "RUB", incentive: { qualifying_period: "2026-10", financed_companies: 5, tier_threshold: 5, bonus: rub(200000), minimum_funded: rub(10000000) } };

async function settlements(page: Page, role: "ADMIN" | "AGENT" = "AGENT") {
  const state = { role, manager: true, closed: true, approved: false, started: false, confirmed: false, version: 1, payoutReads: 0, financialReads: 0, repeatCursor: false, changeDuringRead: false,
    loseApprovalReply: false, commands: [] as { path: string; key: string; etag?: string; body: unknown }[] };
  await page.clock.install({ time: new Date("2026-11-15T12:00:00Z") });
  const statement = () => ({ id: statementId, version: state.version, partner_id: partnerId, period: "2026-11", status: state.confirmed ? "PAID" : state.started ? "PAYING" : state.approved ? "APPROVED" : "REVIEW", total: rub(750000), opening_carry: rub(0), opened_at: "2026-11-15T12:00:00Z", payout_id: state.started ? payoutId : undefined });
  const payout = () => ({ id: payoutId, version: state.confirmed ? 2 : 1, partner_id: partnerId, statement_id: statementId, amount: rub(750000), status: state.confirmed ? "PAID" : "PENDING", attempt_id: "attempt-1", requested_at: "2026-11-15T12:00:00Z", confirmed_at: state.confirmed ? "2026-11-15T12:02:00Z" : undefined });
  const entries = [
    { id: "commission-first", kind: "ACCRUAL", amount: rub(330000), basis_amount: rub(30000000), posting_id: "bank-posting-300k" },
    { id: "bonus-first", kind: "NEW_CUSTOMER_BONUS", amount: rub(200000), basis_amount: rub(30000000), posting_id: "bank-posting-300k" },
    { id: "commission-second", kind: "ACCRUAL", amount: rub(220000), basis_amount: rub(20000000), posting_id: "bank-posting-200k" },
  ].map(entry => ({ ...entry, case_id: caseId, application_id: applicationId, loan_id: caseId, statement_id: statementId, tariff, posted_on: "2026-11-14", recorded_at: "2026-11-14T12:00:00Z" }));
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    if (path === "/api/auth/refresh") return route.fulfill({ json: { access_token: "test" } });
    if (path === "/api/auth/me") return route.fulfill({ json: { id: "agent", role: state.role, full_name: "Тест", email: "finance@example.test", can_submit: true } });
    if (path === "/api/agent/partner") return route.fulfill({ json: { partner_id: partnerId, legal_name: "Агентство Тест", membership: { agent_id: "agent", display_name: "Тест", role: state.manager ? "MANAGER" : "MEMBER", active: true } } });
    if (path === "/api/agent/wallet/cases/" + caseId) return route.fulfill({ json: { case_id: caseId, earned: rub(750000), paid: rub(state.confirmed ? 750000 : 0), forecast: rub(550000), tariff, new_customer_bonus_status: "EARNED",
      attribution: { case_id: caseId, application_id: applicationId, partner_id: partnerId, originating_agent_id: "agent", channel: "AGENT", fixed_at: "2026-11-15T12:00:00Z" } } });
    if (request.method() === "POST") {
      state.commands.push({ path, key: request.headers()["idempotency-key"], etag: request.headers()["if-match"], body: request.postData() ? request.postDataJSON() : undefined });
      if (path.endsWith("/approve")) {
        state.approved = true;
        state.version = 2;
        if (state.loseApprovalReply) { state.loseApprovalReply = false; return route.abort(); }
      } else if (path.endsWith("/payout")) { state.started = true; state.version = 3; }
      else if (path === "/api/backoffice/partner-settlements/statements") { state.closed = true; state.version = 1; }
      return route.fulfill({ status: path.endsWith("/payout") ? 202 : 200, headers: { ETag: `"${state.version}"` }, json: path.endsWith("/payout") ? payout() : statement() });
    }
    if (path === "/api/agent/wallet") {
      state.financialReads++;
      return route.fulfill({ json: { partner_id: partnerId, forecast: rub(550000), unsettled: rub(state.closed ? 0 : 750000), payable: rub(state.closed && !state.started && !state.confirmed ? 750000 : 0), in_transfer: rub(state.started && !state.confirmed ? 750000 : 0), paid: rub(state.confirmed ? 750000 : 0), as_of: "2026-11-15T12:00:00Z", tier_progress: { period: "2026-11", financed_companies: 1, target_companies: 5, next_rate_bps: 110 } } });
    }
    if (path.endsWith("/unsettled-partners")) return route.fulfill({ json: { items: state.closed ? [] : [{ partner_id: partnerId, legal_name: "Агентство Тест", period: "2026-11", entry_count: 3, balance: rub(750000) }] } });
    if (path.endsWith("/payouts/" + payoutId)) { state.payoutReads++; return route.fulfill({ headers: { ETag: `"${payout().version}"` }, json: payout() }); }
    if (path.endsWith("/statements/" + statementId)) return route.fulfill({ headers: { ETag: `"${state.version}"` }, json: statement() });
    if (path.endsWith("/statements")) { state.financialReads++; return route.fulfill({ json: { items: state.closed ? [statement()] : [] } }); }
    if (path.endsWith("/entries")) {
      state.financialReads++;
      if (state.changeDuringRead) { state.version++; state.changeDuringRead = false; }
      if (state.repeatCursor) return route.fulfill({ json: { items: [], next_cursor: "repeat" } });
      const exact = path.includes("/backoffice/") || url.searchParams.has("statement_id");
      return route.fulfill({ json: exact ? url.searchParams.has("cursor") ? { items: entries.slice(2) } : { items: entries.slice(0, 2), next_cursor: "last" } : { items: entries } });
    }
    return route.fulfill({ status: 404, json: {} });
  });
  return state;
}

test("settlement filter chips reflect applied values and restore the initial period", async ({ page }) => {
  await settlements(page, "ADMIN");
  await page.goto("/bank/partner-settlements");
  const period = page.getByLabel("Расчётный период");
  const status = page.getByLabel("Состояние реестра");
  const initialPeriod = await period.inputValue();
  const filters = page.getByRole("group", { name: "Выбранные фильтры" });
  await period.fill("2022-01");
  await status.selectOption("REVIEW");
  await expect(filters).toHaveCount(0);
  await page.getByRole("button", { name: "Найти / обновить" }).click();
  await expect(filters.getByRole("button", { name: /Период — 2022-01/ })).toBeVisible();
  await period.fill("2022-03");
  await filters.getByRole("button", { name: /Состояние реестра — На согласовании/ }).click();
  await expect(status).toBeFocused();
  await expect(period).toHaveValue("2022-03");
  await expect(filters.getByRole("button", { name: /Период — 2022-01/ })).toBeVisible();
  await filters.getByRole("button", { name: "Сбросить фильтры" }).click();
  await expect(period).toHaveValue(initialPeriod);
  await expect(period).toBeFocused();
  await expect(filters).toHaveCount(0);
});

test("admin closes real component rows, manager approves exact version, payout waits for bank confirmation", async ({ page }) => {
  const state = await settlements(page, "ADMIN");
  state.closed = false;
  await page.goto("/bank/partner-settlements");
  await page.getByRole("button", { name: "Закрыть 2026-11" }).click();
  await expect(page.getByText("Ожидается согласование менеджером партнёра в его кошельке.")).toBeVisible();
  expect(state.commands[0].body).toEqual({ partner_id: partnerId, period: "2026-11" });
  expect(state.commands[0].key).toBeTruthy();
  await expect(page.getByRole("button", { name: "Начать банковскую выплату" })).toHaveCount(0);
  state.role = "AGENT";
  await page.goto("/agent/wallet");
  await expect(page.getByRole("heading", { name: "Рублёвый кошелёк" })).toBeVisible();
  await expect(page.getByText("Бонус за нового клиента", { exact: true })).toBeVisible();
  await page.getByRole("link", { name: "Реестр за 2026-11" }).click();
  await expect(page.getByText("Все включённые записи: 3.", { exact: false })).toBeVisible();
  await expect(page.getByText("bank-posting-200k", { exact: false })).toBeVisible();
  await page.getByRole("button", { name: "Согласовать реестр" }).click();
  await expect(page.getByRole("heading", { name: "Согласован", exact: true })).toBeVisible();
  expect(state.commands[1].etag).toBe('"1"');
  state.role = "ADMIN";
  await page.goto("/bank/partner-settlements/statements/" + statementId);
  await page.getByRole("button", { name: "Начать банковскую выплату" }).click();
  await expect(page.getByText("Ожидаем подтверждение банка", { exact: true })).toBeVisible();
  await expect(page.getByText("Оплата подтверждена банком", { exact: true })).toHaveCount(0);
  expect(state.commands[2].etag).toBe('"2"');
  state.confirmed = true;
  state.version = 4;
  await page.clock.runFor(3100);
  await expect(page.getByText("Оплата подтверждена банком", { exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Оплачен", exact: true })).toBeVisible();
  state.role = "AGENT";
  await page.goto("/agent/wallet");
  const paid = page.locator("section.wallet-balance").filter({ has: page.getByRole("heading", { name: "Выплачено", exact: true }) });
  await expect(paid.locator("strong")).toHaveText(/7\s*500 ₽/);
  for (const label of ["К выплате", "В переводе", "Не включено в реестр"]) {
    await expect(page.locator("section.wallet-balance").filter({ has: page.getByRole("heading", { name: label, exact: true }) }).locator("strong")).toHaveText("0 ₽");
  }
});

test("lost approval response retries the same key and reviewed version", async ({ page }) => {
  const state = await settlements(page);
  state.loseApprovalReply = true;
  await page.goto("/agent/wallet/statements/" + statementId);
  await page.getByRole("button", { name: "Согласовать реестр" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await page.getByRole("button", { name: "Согласовать реестр" }).click();
  await expect(page.getByRole("heading", { name: "Согласован", exact: true })).toBeVisible();
  expect(state.commands).toHaveLength(2);
  expect(state.commands[0]).toEqual(state.commands[1]);
  expect(state.commands[0].key).toBeTruthy();
});

test("member has an independent receipt without agency wallet reads or borrower documents", async ({ page }) => {
  const state = await settlements(page);
  state.manager = false;
  await page.goto("/agent/wallet");
  await expect(page.getByText(/Полный кошелёк и согласование реестров доступны менеджеру/)).toBeVisible();
  expect(state.financialReads).toBe(0);
  const receipt = page.locator("section").filter({ has: page.getByRole("heading", { name: "Квитанция по привлечённой сделке" }) });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const heading = await receipt.getByRole("heading").boundingBox();
    const hint = await receipt.locator("p").boundingBox();
    const form = await receipt.locator("form").boundingBox();
    const input = await receipt.getByRole("textbox").boundingBox();
    const button = await receipt.getByRole("button").boundingBox();
    expect(hint!.y - heading!.y - heading!.height).toBeGreaterThanOrEqual(8);
    expect(form!.y - hint!.y - hint!.height).toBeGreaterThanOrEqual(12);
    if (width === 390) {
      expect(button!.y - input!.y - input!.height).toBeGreaterThanOrEqual(8);
      expect(button!.x + button!.width).toBeLessThanOrEqual(width);
    } else {
      expect(button!.x - input!.x - input!.width).toBeGreaterThanOrEqual(8);
    }
    await test.info().attach(`wallet-${width}`, { body: await page.screenshot(), contentType: "image/png" });
  }
  await page.getByLabel("Идентификатор дела").fill(caseId);
  await page.getByRole("button", { name: "Открыть квитанцию" }).click();
  await expect(page.getByRole("heading", { name: "Квитанция по сделке" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Тариф v2" })).toBeVisible();
  await expect(page.getByText("5 из 5", { exact: true })).toBeHidden();
  await page.getByText("Условия тарифа", { exact: true }).click();
  await expect(page.getByText(/октябрь 2026/)).toBeVisible();
  await expect(page.getByText("5 из 5", { exact: true })).toBeVisible();
  expect(state.financialReads).toBe(0);
});

for (const width of [1440, 390]) test(`receipt cards, case number and deal details at ${width}px`, async ({ page }) => {
  const state = await settlements(page);
  state.manager = false;
  await page.setViewportSize({ width, height: 900 });
  await page.goto("/agent/wallet/cases/" + caseId);
  const card = (label: string) => page.locator("section").filter({ has: page.getByRole("heading", { name: label, exact: true }) });
  const earned = card("Начислено");
  const paid = card("Выплачено");
  const forecast = card("Оставшийся прогноз");
  await expect(earned).toContainText(/7\s*500 ₽/);
  await expect(paid).toContainText("0 ₽");
  await expect(forecast).toContainText(/5\s*500 ₽/);
  await expect(card("Бонус нового клиента")).toContainText("Начислен");
  for (const next of [paid, forecast]) {
    const first = (await earned.boundingBox())!;
    const other = (await next.boundingBox())!;
    if (width === 390) expect(other.y).toBeGreaterThanOrEqual(first.y + first.height);
    else expect(other.y).toBe(first.y);
  }
  await expect(page.getByText(applicationId, { exact: true })).toBeHidden();
  await test.info().attach(`receipt-${width}`, { body: await page.screenshot({ fullPage: true }), contentType: "image/png" });
  await page.getByText("Детали сделки", { exact: true }).click();
  await expect(page.getByText(applicationId, { exact: true })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  await page.getByText("Детали сделки", { exact: true }).click();
  await expect(page.getByText(applicationId, { exact: true })).toBeHidden();

  const copied: string[] = [];
  await page.exposeFunction("recordCopy", (text: string) => { copied.push(text); });
  await page.evaluate(() => {
    const recorder = window as Window & { recordCopy: (text: string) => Promise<void> };
    navigator.clipboard.writeText = recorder.recordCopy;
  });
  await page.getByRole("button", { name: "Скопировать номер дела" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Скопировано" })).toBeVisible();
  expect(copied).toEqual([caseId]);
  await page.evaluate(() => {
    navigator.clipboard.writeText = async () => { throw new DOMException("Clipboard unavailable", "NotAllowedError"); };
  });
  await page.getByRole("button", { name: "Скопировать номер дела" }).click();
  await expect(page.getByText("Дело " + caseId, { exact: true })).toBeVisible();
  state.confirmed = true;
  await page.getByRole("button", { name: "Обновить", exact: true }).click();
  await expect(paid).toContainText(/7\s*500 ₽/);
  expect(state.financialReads).toBe(0);
});

for (const failure of ["change", "cursor"] as const) test(`incomplete or changed report cannot be approved: ${failure}`, async ({ page }) => {
  const state = await settlements(page);
  state.changeDuringRead = failure === "change";
  state.repeatCursor = failure === "cursor";
  await page.goto("/agent/wallet/statements/" + statementId);
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(page.getByRole("button", { name: "Согласовать реестр" })).toHaveCount(0);
  expect(state.commands).toHaveLength(0);
});


test("admin chat follows the selected settlement page", async ({ page }) => {
  await settlements(page, "ADMIN");
  for (const [path, question, answer] of [
    ["/bank/partner-settlements", "Где посмотреть реестры за период?", "Выберите расчётный период"],
    ["/bank/partner-settlements/statements/" + statementId, "Где посмотреть состав реестра?", "Точный состав реестра"],
  ]) {
    await page.goto(path);
    await page.getByRole("button", { name: "Помощник", exact: true }).click();
    const chat = page.getByRole("dialog", { name: "Помощник" });
    await chat.getByRole("button", { name: question }).click();
    await expect(chat.getByRole("log")).toContainText(answer);
  }
});
