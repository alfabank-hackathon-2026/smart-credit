import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";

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
  const request = page.getByRole("link", { name: "Помощь с заявкой №00000002" });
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
  await page.locator("summary").filter({ hasText: "Условные монеты" }).click();
  await expect(page.locator("summary")).toContainText("100");
  await expect(page.getByText("Банк отказал по заявке")).toBeVisible();
  await expect(page.getByText("+40", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Ещё начисления" }).click();
  await expect(page.getByText("Подготовленная заявка отправлена в банк")).toBeVisible();
  await expect(page.getByText("+60", { exact: true })).toBeVisible();
  await expect(page.locator("summary")).toContainText("100");
});

test("the ledger distinguishes a temporary error from an empty balance", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/assignments?*", (route) => route.fulfill({ json: { items: [] } }));
  let recovered = false;
  await page.route("**/api/agent/coins?*", (route) => recovered
    ? route.fulfill({ json: { items: [], balance: 0 } })
    : route.fulfill({ status: 503, json: {} }));
  await page.goto("/agent");
  await page.locator("summary").filter({ hasText: "Условные монеты" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(page.getByText("Начислений пока нет.")).toHaveCount(0);
  recovered = true;
  await page.getByRole("button", { name: "Повторить" }).click();
  await expect(page.getByText("Начислений пока нет.")).toBeVisible();
  await expect(page.locator("summary")).toContainText("0");
});
