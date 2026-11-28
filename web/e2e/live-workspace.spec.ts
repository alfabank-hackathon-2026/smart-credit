import { expect, test, type Page } from "@playwright/test";
import { once } from "node:events";
import { readFileSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { buffer } from "node:stream/consumers";

const cases = JSON.parse(readFileSync(new URL("../../pkg/requirements/testdata/cases.json", import.meta.url), "utf8")).cases;
const { profile, product, form } = cases.find((value: { scenario_id: string }) => value.scenario_id === "regime_changed");

async function session(page: Page, role: "AGENT" | "CLIENT") {
  await page.route("**/api/auth/refresh", (route) => route.fulfill({ json: { access_token: "test" } }));
  await page.route("**/api/auth/me", (route) => route.fulfill({ json: {
    id: "test", email: "test@example.test", full_name: "Тест", role, can_submit: true,
    ...(role === "CLIENT" && { organization: { id: "org", name: profile.name, inn: profile.inn } }),
  } }));
}
test("editing a company name preserves every tax period in the submitted profile", async ({ page }) => {
  await session(page, "CLIENT");
  await page.route("**/api/client/company", (route) => route.fulfill({ json: { profile, version: 1 } }));
  await page.goto("/cabinet/company");
  await page.locator("#name").fill("ИП Новое имя");
  const saved = page.waitForRequest((r) => r.method() === "PUT" && r.url().endsWith("/api/client/company"));
  await page.getByRole("button", { name: "Сохранить", exact: true }).click();
  expect((await saved).postDataJSON().tax_periods).toEqual(profile.tax_periods);
});

async function workspace(page: Page) {
  await session(page, "AGENT");
  await page.clock.install();
  await page.route("**/api/agent/coins?*", route => route.fulfill({ json: { balance: 0, items: [] } }));
  const data = {
    assistance: { lifecycle: "OPEN" }, profile, profile_version: 1, need: { need_version: 1 },
    products: [product], prepared_documents: [],
    application: { id: "application", product_id: product.id, version: 1, stage_label: "Черновик", status: "DRAFT", form, company: profile, documents: [] },
  };
  const requests = { reads: 0, status: 200 };
  await page.route("**/api/agent/assignments/test/workspace", (route) => {
    requests.reads++;
    return route.fulfill({ status: requests.status, json: requests.status === 200 ? data : {} });
  });
  await page.route("**/api/agent/assignments/test/workspace/packages", (route) => route.fulfill({ json: {} }));
  await page.goto("/agent/assignments/test/workspace");
  await expect(page.locator("#package-description")).toBeVisible();
  return { data, requests };
}

test("invalid agent financial input blocks a package; a valid edit sends the other figures unchanged", async ({ page }) => {
  const { requests } = await workspace(page);
  await page.getByLabel("Предложить уточнение финансовых данных заявки").check();
  await page.locator("#package-revenue").fill("abc");
  const send = page.getByRole("button", { name: "Передать пакет клиенту" });
  await expect(send).toBeDisabled({ timeout: 1200 });
  await expect(page.locator("#package-revenue")).toHaveAttribute("aria-invalid", "true");
  await page.locator("#package-revenue").fill("123,45");
  const reads = requests.reads;
  const sent = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/packages"));
  await send.click();
  expect((await sent).postDataJSON().patch.company).toEqual({ ...profile, revenue_12m: { currency: "RUB", amount_kopecks: 12345 } });
  await expect(send).toBeEnabled();
  expect(requests.reads - reads).toBe(1);
  await page.locator("#package-revenue").fill("");
  await page.locator("#package-obligations").fill("0");
  const cleared = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/packages"));
  await send.click();
  const updated = (await cleared).postDataJSON().patch.company;
  expect(updated).not.toHaveProperty("revenue_12m");
  expect(updated.profit_12m).toEqual(profile.profit_12m);
  expect(updated.obligations).toEqual({ currency: "RUB", amount_kopecks: 0 });
});

test("a temporary outage and a newer draft preserve the edit until the agent reloads the form", async ({ page }) => {
  const { data, requests } = await workspace(page);
  const description = page.locator("#package-description");
  await description.fill("Несохранённая правка");
  requests.status = 503;
  await page.clock.fastForward(5500);
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(description).toHaveValue("Несохранённая правка", { timeout: 1200 });
  requests.status = 200;
  data.application.version++;
  await page.clock.fastForward(5500);
  await expect(page.getByRole("alert")).not.toBeVisible();
  await expect(description).toHaveValue("Несохранённая правка");
  await expect(page.getByRole("button", { name: "Передать пакет клиенту" })).toBeDisabled();
  await page.getByRole("button", { name: "Загрузить новую версию заявки" }).click();
  await expect(description).not.toHaveValue("Несохранённая правка");
  requests.status = 403;
  await page.clock.fastForward(5500);
  await expect(description).not.toBeVisible();
});

test("a removed or updated product requires the agent to review their comparison", async ({ page }) => {
  const { data } = await workspace(page);
  const recommendation = page.getByRole("heading", { name: "Подготовить рекомендацию" }).locator("..");
  await recommendation.locator("summary").click();
  await page.getByLabel("Добавить в сравнение").check();
  await page.locator("#recommendation-reason").fill("Подходит по сроку");
  const send = page.getByRole("button", { name: "Передать клиенту", exact: true });
  await expect(send).toBeEnabled();
  data.products[0] = { ...product, version: product.version + 1 };
  await page.clock.fastForward(5500);
  await expect(send).toBeDisabled({ timeout: 1200 });
  await page.getByRole("button", { name: "Обновить сравнение" }).click();
  await page.getByLabel("Добавить в сравнение").check();
  await expect(send).toBeEnabled();
  data.products.length = 0;
  await page.clock.fastForward(5500);
  await expect(recommendation.locator("summary")).toHaveCount(0);
  await expect(send).toBeDisabled({ timeout: 1200 });
  await page.locator("#recommendation-kind").selectOption("NO_MATCH");
  await expect(send).toBeEnabled();
});

const assistanceId = "00000000-0000-4000-8000-000000000001";
const applicationId = "00000000-0000-4000-8000-000000000002";
const olderAssistanceId = "00000000-0000-4000-8000-000000000003";
const completed = {
  assistance_id: assistanceId, request_version: 1, lifecycle: "CLOSED", scope: { application_id: applicationId },
  created_at: "2026-01-10T12:00:00Z",
};

test("the agent can operate product disclosures by keyboard and keep the recommended choice visible", async ({ page }, testInfo) => {
  await workspace(page);
  const card = page.getByRole("heading", { name: "Подготовить рекомендацию" }).locator("..").locator("details").first();
  const summary = card.locator("summary");
  await summary.focus();
  await page.keyboard.press("Enter");
  await card.getByRole("checkbox").check();
  const radio = card.getByRole("radio", { name: "Рекомендую этот продукт" });
  await expect(radio).toBeChecked();
  for (const width of [375, 768, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    const layout = await radio.evaluate(input => {
      const control = input.getBoundingClientRect();
      const label = input.closest("label")!;
      const range = document.createRange();
      range.selectNodeContents(label.lastChild!);
      const text = range.getBoundingClientRect();
      return {
        diameter: control.width, gap: text.left - control.right,
        inside: text.right <= label.closest("details")!.getBoundingClientRect().right,
        overflow: document.documentElement.scrollWidth > window.innerWidth,
      };
    });
    expect(layout.diameter).toBeLessThanOrEqual(20);
    expect(layout.gap).toBeGreaterThanOrEqual(4);
    expect(layout.gap).toBeLessThanOrEqual(16);
    expect(layout.inside).toBe(true);
    expect(layout.overflow).toBe(false);
    if (width !== 768) await card.screenshot({ path: testInfo.outputPath("recommended-" + width + ".png") });
  }
  await summary.focus();
  await page.keyboard.press("Space");
  await expect(radio).toBeHidden();
  await expect(summary).toContainText("Рекомендован");
  await page.keyboard.press("Enter");
  await expect(radio).toBeChecked();
});

test("the agent portfolio identifies active clients, cases and next steps within the current grant", async ({ page }) => {
  await session(page, "AGENT");
  await page.clock.install();
  const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, "0")}`;
  const cases = [
    { company: "ООО Мастерская", org: 1, stage: "Черновик", status: "DRAFT" },
    { company: "ООО Мастерская", org: 1, stage: "Запрошены сведения", status: "NEEDS_INFO" },
    { company: "ИП Волкова", org: 2, stage: "На рассмотрении", status: "UNDER_REVIEW" },
  ];
  const assignments = cases.map((item, n) => ({
    assignment_id: id(30 + n), assignment_version: 2, assistance_id: id(40 + n), org_id: id(item.org),
    scope: { application_id: id(50 + n), need_id: id(60 + n) }, status: "ACTIVE",
    offered_at: "2026-01-10T12:00:00Z", expires_at: "2099-01-10T12:00:00Z", grant_id: id(70 + n), grant_version: 1,
  }));
  const offered = { ...assignments[0], assignment_id: id(90), scope: { need_id: id(91) }, status: "OFFERED" };
  let denied = false;
  let mismatchedScope = false;
  const opened = new Set<string>();
  await page.route("**/api/agent/coins?*", route => route.fulfill({ json: { balance: 0, items: [] } }));
  await page.route("**/api/agent/assignments?*", route => route.fulfill({ json: { items: [...assignments, offered] } }));
  await page.route("**/api/agent/assignments/*/workspace", route => {
    const assignmentId = new URL(route.request().url()).pathname.split("/").at(-2)!;
    opened.add(assignmentId);
    const n = assignments.findIndex(assignment => assignment.assignment_id === assignmentId);
    if (n === -1 || (n === 2 && denied)) return route.fulfill({ status: 403, json: {} });
    const assignment = assignments[n], item = cases[n];
    return route.fulfill({ json: {
      assistance: { ...assignment, lifecycle: "OPEN", scope: mismatchedScope && n === 0 ? assignments[1].scope : assignment.scope }, profile: { name: item.company },
      application: { id: assignment.scope.application_id, status: item.status, stage_label: item.stage, next_action: "Ожидайте решения банка" },
    } });
  });
  await page.goto("/agent");
  const first = page.getByRole("article", { name: /00000050/ });
  const second = page.getByRole("article", { name: /00000051/ });
  const third = page.getByRole("article", { name: /00000052/ });
  await expect(first).toContainText("ООО Мастерская");
  await expect(first).toContainText("Подготовьте пакет заявки");
  await expect(second).toContainText("ООО Мастерская");
  await expect(second).toContainText("Подготовьте ответ на запрос банка");
  await expect(third).toContainText("ИП Волкова");
  await expect(third).toContainText("Ожидайте решения банка");
  await expect(third.getByRole("link", { name: /ИП Волкова/ })).toHaveAttribute("href", `/agent/assignments/${id(32)}/workspace`);
  await expect(page.getByRole("article", { name: /00000091/ })).toContainText("Принять назначение");
  expect(opened).toEqual(new Set(assignments.map(row => row.assignment_id)));

  denied = true;
  mismatchedScope = true;
  await page.getByRole("button", { name: "Обновить", exact: true }).click();
  await expect(first).toContainText("Доступ к делу изменился");
  await expect(first).not.toContainText("ООО Мастерская");
  await expect(second).toContainText("ООО Мастерская");
  await expect(third).toContainText("Доступ к делу изменился");
  await expect(third).not.toContainText("ИП Волкова");
  await expect(third.getByRole("link")).toHaveCount(0);
});

test("assignment status filters server pages and survives reload", async ({ page }) => {
  await session(page, "AGENT");
  const assignment = { assignment_version: 1, scope: {}, offered_at: "2026-01-10T12:00:00Z" };
  const active = { ...assignment, assignment_id: assistanceId, status: "ACTIVE" };
  const expired = { ...assignment, assignment_id: olderAssistanceId, status: "EXPIRED" };
  const queries: string[] = [];
  await page.route("**/api/agent/coins?*", route => route.fulfill({ json: { balance: 0, items: [] } }));
  await page.route(`**/api/agent/assignments/${assistanceId}/workspace`, route => route.fulfill({ status: 503, json: {} }));
  await page.route("**/api/agent/assignments?*", route => {
    const query = new URL(route.request().url()).searchParams;
    expect(query.get("skip_revoked")).toBe("true");
    const filter = query.get("status");
    const cursor = query.get("cursor");
    queries.push([filter, cursor].join("/"));
    const results = !filter ? { items: [active, expired] }
      : filter !== "EXPIRED" ? { items: [] }
      : cursor ? { items: [{ ...expired, assignment_id: applicationId }] }
      : { items: [expired], next_cursor: "older" };
    return route.fulfill({ json: results });
  });
  await page.goto("/agent");
  const status = page.getByRole("combobox", { name: "Статус сопровождения" });
  await expect(page.getByRole("link", { name: "Открыть сопровождение" })).toBeVisible();
  await expect(page.locator("article:visible")).toHaveCount(1);
  await status.selectOption("EXPIRED");
  await expect(page.locator("article:visible")).toHaveCount(1);
  await expect(page.locator("article:visible")).toContainText("Срок истёк");
  await page.getByRole("button", { name: "Показать ещё" }).click();
  await expect(page.locator("article:visible")).toHaveCount(2);
  expect(queries).toContain("EXPIRED/older");
  await page.reload();
  await expect(status).toHaveValue("EXPIRED");
  await status.selectOption("CLOSED");
  await expect(page.getByText("Сопровождений с таким статусом нет.")).toBeVisible();
  await status.selectOption("");
  await expect(page.getByRole("link", { name: "Открыть сопровождение" })).toBeVisible();
});

test("a fresh client can page through server requests, open a closed case and return to the list", async ({ page }) => {
  await session(page, "CLIENT");
  let nextAttempts = 0;
  await page.route("**/api/client/assistances?*", (route) => {
    if (!new URL(route.request().url()).searchParams.has("cursor")) {
      return route.fulfill({ json: { items: [completed], next_cursor: "older" } });
    }
    if (++nextAttempts === 1) return route.fulfill({ status: 503, json: {} });
    return route.fulfill({ json: { items: [{ ...completed, assistance_id: olderAssistanceId, scope: {}, lifecycle: "OPEN" }] } });
  });
  await page.route(`**/api/client/assistances/${assistanceId}`, (route) => route.fulfill({ json: completed }));
  await page.goto("/cabinet/assistance");
  const request = page.getByRole("link", { name: "Помощь с заявкой" });
  await expect(request).toBeHidden();
  await page.getByText("Архив сопровождений", { exact: true }).click();
  await expect(request).toBeVisible();
  await page.getByRole("button", { name: "Ещё сопровождения" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(request).toBeVisible();
  await page.getByRole("button", { name: "Повторить" }).click();
  await expect(page.getByText("Ищем агента", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Ещё сопровождения" })).toHaveCount(0);
  await request.click();
  await expect(page.getByRole("heading", { name: "Помощь завершена" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Открыть заявку" })).toHaveAttribute("href", `/cabinet/applications/${applicationId}`);
  await page.getByRole("link", { name: "К своим сопровождениям" }).click();
  await page.getByText("Архив сопровождений", { exact: true }).click();
  await expect(request).toBeVisible();
});

test("a client with no requests can start a new assistance from their list", async ({ page }) => {
  await session(page, "CLIENT");
  await page.route("**/api/client/assistances?*", (route) => route.fulfill({ json: { items: [] } }));
  await page.route("**/api/client/products**", (route) => route.fulfill({ json: { items: [] } }));
  await page.goto("/cabinet/assistance");
  await expect(page.getByRole("heading", { name: "Мои сопровождения" })).toBeVisible();
  await expect(page.getByText(/Сопровождений пока нет/)).toBeVisible();
  await page.getByRole("link", { name: "Запросить помощь" }).click();
  await expect(page.locator("#help-amount")).toBeVisible();
  await expect(page.getByRole("button", { name: "Запросить помощь" })).toBeDisabled();
});

test("a draft resolves its saved assistance from the server on a fresh device", async ({ page }) => {
  await session(page, "CLIENT");
  await page.route("**/api/client/assistances?*", (route) => {
    const query = new URL(route.request().url()).searchParams;
    return route.fulfill({ json: { items: query.get("application_id") === applicationId ? [completed] : [] } });
  });
  await page.route(`**/api/client/assistances/${assistanceId}`, (route) => route.fulfill({ json: completed }));
  await page.goto(`/cabinet/assistance?draft=${applicationId}`);
  await expect(page).toHaveURL(new RegExp("id=" + assistanceId));
  await expect(page.getByRole("heading", { name: "Помощь завершена" })).toBeVisible();
});

test("an agent sees the server balance, award reasons and older entries even with no current assignments", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/assignments?*", (route) => route.fulfill({ json: { items: [] } }));
  await page.route("**/api/agent/coins?*", (route) => {
    const older = new URL(route.request().url()).searchParams.has("cursor");
    const common = { assistance_id: assistanceId, application_id: applicationId, rule_version: 1, occurred_at: "2026-01-10T12:00:00Z" };
    return route.fulfill({ json: {
      balance: 100,
      items: [older
        ? { ...common, id: "a", stage: "SUBMISSION", reason: "PREPARED_APPLICATION_SUBMITTED", amount: 60 }
        : { ...common, id: "b", stage: "TERMINAL", reason: "APPLICATION_REJECTED", amount: 40 }],
      next_cursor: older ? undefined : "older",
    } });
  });
  await page.goto("/agent");
  await expect(page.getByText("Назначений пока нет.")).toBeVisible();
  await expect(page.getByRole("banner").getByRole("link", { name: "Кошелёк · ₽" })).toBeVisible();
  await page.goto("/agent/coins");
  await expect(page.getByRole("heading", { name: "Монеты прежней программы", exact: true })).toBeVisible();
  await expect(page.getByText(/Они не переводятся в рубли/)).toBeVisible();
  const coins = page.getByRole("button", { name: /^Исторические монеты/ });
  const history = page.getByRole("dialog", { name: "Исторические начисления монет" });
  await expect(coins).toHaveText("100");
  await expect(history).toBeHidden();
  await coins.press("Enter");
  await expect(history.getByText("Банк отказал по заявке")).toBeVisible();
  await expect(history.getByText("+40", { exact: true })).toBeVisible();
  await history.getByRole("button", { name: "Ещё начисления" }).click();
  await expect(history.getByText("Подготовленная заявка отправлена в банк")).toBeVisible();
  await expect(history.getByText("+60", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(history).toBeHidden();
  await expect(coins).toBeFocused();
  await expect(coins).toHaveText("100");
});

test("the ledger distinguishes a temporary error from an empty balance", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/assignments?*", (route) => route.fulfill({ json: { items: [] } }));
  let recovered = false;
  await page.route("**/api/agent/coins?*", (route) => recovered
    ? route.fulfill({ json: { items: [], balance: 0 } })
    : route.fulfill({ status: 503, json: {} }));
  await page.goto("/agent/coins");
  const coins = page.getByRole("button", { name: /^Исторические монеты/ });
  const history = page.getByRole("dialog", { name: "Исторические начисления монет" });
  await coins.click();
  await expect(history.getByRole("alert")).toBeVisible();
  await expect(history.getByText("Начислений пока нет.")).toHaveCount(0);
  recovered = true;
  await history.getByRole("button", { name: "Повторить" }).click();
  await expect(history.getByText("Начислений пока нет.")).toBeVisible();
  await history.getByRole("button", { name: "Закрыть" }).click();
  await expect(coins).toHaveText("0");
});

test("a client sees only changed draft fields and can save without sending or return them to the agent", async ({ page }, testInfo) => {
  await session(page, "CLIENT");
  const item = { ...completed, lifecycle: "OPEN", assignment: { status: "ACTIVE" } };
  const application = { id: applicationId, version: 3, stage_label: "Черновик", status: "DRAFT", product_id: product.id, company: profile, draft_fields: form, documents: [] };
  const patch = { ...form, amount: { ...form.amount, amount_kopecks: form.amount.amount_kopecks + 12500000 }, company: profile };
  const change = {
    id: "package", version: 1, status: "AWAITING_CLIENT", created_at: item.created_at, input: { context: "SUBMISSION", patch },
    before: application, documents: [],
  };
  const url = `**/api/client/assistances/${assistanceId}`;
  await page.route(url, route => route.fulfill({ json: item }));
  await page.route(url + "/workspace", route => route.fulfill({ json: {
    assistance: item, application, change_set: change, profile, need: { need_version: 1 },
    products: [product], prepared_documents: [],
  } }));
  const actions: string[] = [];
  await page.route(url + "/workspace/package-review", route => {
    actions.push(route.request().postDataJSON().action);
    return route.fulfill({ json: {} });
  });

  await page.goto(`/cabinet/assistance?id=${assistanceId}`);
  const review = page.getByRole("heading", { name: "Что предложил агент" }).locator("../..");
  const table = review.getByRole("table", { name: "Изменения в заявке" });
  await expect(table.getByRole("row")).toHaveCount(2);
  await expect(table.getByRole("rowheader")).toHaveText("Сумма кредита");
  await expect(table.getByRole("cell")).toHaveText(["1 000 000 ₽", "1 125 000 ₽"]);
  for (const width of [375, 768, 1440]) {
    await page.setViewportSize({ width, height: 850 });
    await expect(review.getByRole("button", { name: "Сохранить без отправки" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    if (width !== 768) await review.screenshot({ path: testInfo.outputPath(`agent-package-${width}.png`) });
  }
  await review.getByRole("button", { name: "Сохранить без отправки" }).click();
  await expect.poll(() => actions).toEqual(["APPLY"]);
  await expect(review.getByRole("textbox")).toHaveCount(0);
  await review.getByRole("button", { name: "Вернуть агенту" }).click();
  await expect(review.getByRole("textbox")).toBeFocused();
  await review.getByRole("textbox").fill("Проверьте сумму");
  await review.getByRole("button", { name: "Отправить на доработку" }).click();
  await expect.poll(() => actions).toEqual(["APPLY", "REJECT"]);
});

test("agent publication respects server catalog checks for incomplete needs, incompatible products and no-match", async ({ page }) => {
  const { data } = await workspace(page);
  const check = {
    missing_fields: ["requested_term_months"],
    products: [{ product_id: product.id, product_name: product.name, limitations: [{ code: "TERM_ABOVE_MAX", limit: 24 }] }],
  };
  Object.assign(data, { recommendation_check: check });
  await page.clock.fastForward(5500);
  await expect(page.getByText("Клиенту нужно уточнить потребность: срок.")).toBeVisible();
  const editor = page.getByRole("heading", { name: "Подготовить рекомендацию" }).locator("..");
  await editor.locator("summary").click();
  await expect(editor.getByText(/длиннее максимального.*24/)).toBeVisible();
  await expect(editor.getByLabel("Добавить в сравнение")).toBeDisabled();
  await page.locator("#recommendation-kind").selectOption("NO_MATCH");
  await page.locator("#recommendation-reason").fill("Банк предлагает более короткий срок");
  const send = editor.getByRole("button", { name: "Передать клиенту" });
  await expect(send).toBeDisabled();
  check.missing_fields.length = 0;
  await page.clock.fastForward(5500);
  await expect(send).toBeEnabled();
  check.products[0].limitations.length = 0;
  await page.clock.fastForward(5500);
  await expect(send).toBeDisabled();
  await expect(editor.getByText(/В каталоге есть подходящие продукты/)).toBeVisible();
});

const uploadTest = test.extend<{ uploadServer: Server }>({
  uploadServer: async ({}, use) => {
    const server = createServer();
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    try { await use(server); }
    finally { await new Promise<void>(resolve => server.close(() => resolve())); }
  },
});

uploadTest("an agent stages a v2 document and includes financing, an existing guarantee and the bank request in a package", async ({ page, uploadServer }) => {
  const { data } = await workspace(page);
  const req = { id: "income-ledger", kind: "DOCUMENT", label: "Книга учёта доходов", accepted_document_types: ["INCOME_LEDGER"], period: { from: "2026-01-01", to: "2026-03-31" } };
  const existing = { id: "existing-guarantee", document_type: "GUARANTEE_AGREEMENT", file_name: "Договор.txt" };
  data.products[0] = { ...product, security_kinds: ["GUARANTEE"], financing_modes: ["SINGLE", "NON_REVOLVING_LINE"] };
  Object.assign(data.application, { status: "NEEDS_INFO", version: 2, documents: [existing],
    info_request: { id: "bank-request", message: "Просим приложить книгу", requirements: [req], required_fields: [], required_document_types: [] } });
  await page.clock.fastForward(5500);
  await expect(page.locator("#agent-document-requirement")).toHaveValue(req.id);
  await expect(page.locator("#agent-document-type")).toHaveValue("INCOME_LEDGER");
  await expect(page.locator("#agent-document-from")).toHaveValue("");
  await page.locator("#agent-document-from").fill(req.period.from);
  await page.locator("#agent-document-to").fill(req.period.to);
  const staged = { id: "staged-ledger", document_type: "INCOME_LEDGER", file_name: "Книга.txt", requirement_id: req.id };
  let multipart: FormData | undefined;
  // Read the actual upload: WebKit's intercepted request omits file bytes.
  uploadServer.on("request", async (req, res) => {
    res.setHeader("Access-Control-Allow-Origin", new URL(page.url()).origin);
    if (req.method === "OPTIONS") {
      res.setHeader("Access-Control-Allow-Headers", req.headers["access-control-request-headers"] ?? "");
      res.setHeader("Access-Control-Allow-Methods", "POST");
      res.writeHead(204).end();
      return;
    }
    multipart = await new Response(await buffer(req), { headers: { "Content-Type": req.headers["content-type"]! } }).formData();
    Object.assign(data, { prepared_documents: [staged] });
    res.writeHead(201, { "Content-Type": "application/json" }).end(JSON.stringify(staged));
  });
  const uploadURL = `http://127.0.0.1:${(uploadServer.address() as AddressInfo).port}/upload`;
  await page.route("**/api/agent/assignments/test/workspace/documents", route =>
    route.continue({ url: uploadURL }));
  const fileInput = page.getByLabel("Файл документа", { exact: true });
  const fileField = page.locator(".field").filter({ has: fileInput });
  await expect(fileField.getByText("Выбрать файл")).toBeVisible();
  await expect(fileField.getByText("Файл не выбран")).toBeVisible();
  const chooser = page.waitForEvent("filechooser");
  await fileInput.press("Enter");
  await (await chooser).setFiles({ name: "Книга.txt", mimeType: "text/plain", buffer: Buffer.from("Записи книги") });
  await expect(fileField.getByText("Книга.txt")).toBeVisible();
  await expect(fileField.getByText("Заменить файл")).toBeVisible();
  await page.getByRole("button", { name: "Загрузить для подтверждения клиентом" }).click();
  await page.getByRole("group", { name: "Документы для пакета" }).getByLabel(/Книга.txt/).check();
  await expect(fileField.getByText("Файл не выбран")).toBeVisible();
  expect(multipart?.get("document_type")).toBe("INCOME_LEDGER");
  expect(multipart?.get("requirement_id")).toBe(req.id);
  expect(multipart?.get("coverage_to")).toBe(req.period.to);
  expect(await (multipart?.get("file") as File).text()).toBe("Записи книги");
  await page.getByLabel("Режим", { exact: true }).selectOption("NON_REVOLVING_LINE");
  await page.getByRole("button", { name: "Добавить: Поручительство" }).click();
  await page.getByLabel("Обеспечивающая сторона").fill("Поручитель");
  await page.getByLabel("Описание обеспечения").fill("Гарантия на срок кредита");
  await page.getByRole("group", { name: "Документы обеспечения" }).getByLabel("Договор.txt").check();
  const sent = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/workspace/packages"));
  await page.getByRole("button", { name: "Передать пакет клиенту" }).click();
  const request = await sent;
  expect(request.headers()["if-match"]).toBe('"2"');
  expect(request.postDataJSON()).toMatchObject({ context: "INFO_RESPONSE", request_id: "bank-request", document_ids: [staged.id, existing.id],
    patch: { credit_request: { financing_mode: "NON_REVOLVING_LINE", securities: [{ kind: "GUARANTEE", document_ids: [existing.id] }] } } });
  await expect(page.getByRole("button", { name: "Отправить ответ в банк" })).toHaveCount(0);
});

test("confirming the same product with a newer version requires explicit draft transfer", async ({ page }) => {
  await session(page, "CLIENT");
  const item = { ...completed, lifecycle: "OPEN", assignment: { status: "ACTIVE" } };
  const url = `**/api/client/assistances/${assistanceId}`;
  await page.route(url, route => route.fulfill({ json: item }));
  await page.route(url + "/workspace", route => route.fulfill({ json: {
    assistance: item, profile, need: { need_version: 2 }, prepared_documents: [], products: [product],
    application: { id: applicationId, product_id: product.id, product_version: product.version - 1, status: "DRAFT", documents: [] },
    recommendation: { id: "recommendation", version: 1, status: "AWAITING_CLIENT", created_at: completed.created_at, input: {
      kind: "PRODUCTS", reason: "Подходит для закупки", selected_product_id: product.id, options: [{ product_id: product.id, product_version: product.version }],
    } },
  } }));
  await page.route(url + "/workspace/recommendation-review", route => route.fulfill({ json: {} }));
  await page.goto(`/cabinet/assistance?id=${assistanceId}`);
  const confirm = page.getByRole("button", { name: "Подтвердить выбор продукта" });
  await expect(confirm).toBeDisabled();
  await page.getByLabel(/Создать новый черновик и перенести сопровождение/).check();
  const request = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/recommendation-review"));
  await confirm.click();
  expect((await request).postDataJSON()).toMatchObject({ product_id: product.id, recommendation_version: 1, need_version: 2, move_assistance: true });
});

test("client sees no-match reasons, then can read closed history without opening documents or mutating the workspace", async ({ page }) => {
  await session(page, "CLIENT");
  const item = { ...completed, lifecycle: "OPEN", scope: {}, assignment: { status: "ACTIVE" } };
  const url = `**/api/client/assistances/${assistanceId}`;
  await page.route(url, route => route.fulfill({ json: item }));
  await page.route(url + "/workspace", route => route.fulfill({ json: {
    assistance: item, profile, need: { need_version: 2 }, prepared_documents: [], products: [product],
    recommendation: { id: "no-match", version: 1, status: "AWAITING_CLIENT", created_at: completed.created_at,
      input: { kind: "NO_MATCH", reason: "Подходящих условий нет", options: [] },
      no_match_products: [{ product_id: product.id, product_name: "Архивный продукт", limitations: [{ code: "AMOUNT_BELOW_MIN", limit: 1200000 }] }] },
    history: [{ stage: "PACKAGE_APPLIED", resource_id: "package", occurred_at: completed.created_at }],
  } }));
  await page.goto(`/cabinet/assistance?id=${assistanceId}`);
  await expect(page.getByText("Архивный продукт")).toBeVisible();
  await expect(page.getByText(/меньше минимума продукта/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Подтвердить выбор продукта" })).toHaveCount(0);
  item.lifecycle = "CLOSED";
  await page.reload();
  await page.getByText("История сопровождения", { exact: true }).click();
  await expect(page.getByRole("heading", { name: "История работы" })).toBeVisible();
  await expect(page.getByText(/Архивный продукт/)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Вернуть агенту" })).toHaveCount(0);
});
