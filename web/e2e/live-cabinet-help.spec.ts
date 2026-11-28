import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { askAssistant } from "./support";

const fixture = (name: string) => JSON.parse(readFileSync(new URL("../../seed/profile-requirements/" + name + ".json", import.meta.url), "utf8"));
const app = fixture("application-needs-info");
const product = fixture("product-v2");
const prompt = "Зачем выписка и на каком этапе моя заявка?";
const general = "По выписке банк проверяет движение денег по счёту.";
const scoped = "На каком этапе моя заявка?";
const current = "Банк ожидает документы по заявке.";
type Role = "CLIENT" | "ANALYST" | "AGENT";

async function cabinet(page: Page, role: Role, two = false) {
  const calls: { path: string; body: unknown }[] = [];
  const prefix = role === "CLIENT" ? "client" : role === "AGENT" ? "agent" : "backoffice";
  const other = "22222222-2222-4222-8222-222222222222";
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    const row = { id: app.id, product_id: product.id, status: "NEEDS_INFO", created_at: "2026-11-21T12:00:00Z", next_action: "Добавьте выписку" };
    let json: unknown = { items: [] };
    if (path.includes("/help") && req.method() === "POST") calls.push({ path, body: req.postDataJSON() });
    if (path === "/api/auth/refresh") json = { access_token: "test" };
    if (path === "/api/auth/me") json = { id: "test", full_name: "Test", email: "test@example.test", role, can_submit: true };
    if (path.endsWith("/products")) json = { items: [product] };
    if (path === "/api/client/applications") json = { items: two ? [{ ...row, id: other }, row] : [row] };
    if (path === "/api/client/applications/" + app.id) json = app;
    if (path.endsWith("/assessment-input")) json = { version: app.version, assessment_input: { schema_version: 1, preferences: {} } };
    if (path.endsWith("/assessment")) json = { freshness: "PENDING", assessment: null };
    if (path === "/api/" + prefix + "/help") json = { parts: [
      { kind: "answer", question: "Зачем нужна выписка?", text: general },
      role === "CLIENT" ? { kind: "application", question: scoped, text: "" } : { kind: "missing", question: "Какова комиссия?", text: "Размер комиссии пока не указан." },
    ] };
    if (path.endsWith("/" + app.id + "/help")) json = req.method() === "GET" ?
      { context_id: "ctx", source_revision: "r1", catalog_version: "smart-credit-help-v1" } :
      { blocks: [{ items: [{ text: current }] }] };
    await route.fulfill({ json });
  });
  await page.goto(role === "CLIENT" ? "/cabinet" : role === "AGENT" ? "/agent" : "/bank");
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  return calls;
}

for (const many of [false, true]) {
  test("cabinet keeps both parts when opening " + (many ? "a chosen application" : "the sole application"), async ({ page }) => {
    const calls = await cabinet(page, "CLIENT", many);
    const chat = page.getByRole("dialog", { name: "Помощник" });
    await askAssistant(chat, prompt);
    if (many) {
      await expect(chat.getByText(general)).toBeVisible();
      await expect(page).toHaveURL(/\/cabinet$/u);
      expect(calls).toHaveLength(1);
      await chat.getByRole("combobox", { name: "По какой заявке посмотреть сведения?" }).selectOption(app.id);
    }
    await expect(page).toHaveURL("/cabinet/applications/" + app.id);
    await expect(chat.getByText(prompt, { exact: true })).toBeVisible();
    await expect(chat.getByText(general, { exact: true })).toBeVisible();
    await expect(chat.getByText(current, { exact: true })).toBeVisible();
    expect(calls).toHaveLength(2);
    expect(calls[0]).toEqual({ path: "/api/client/help", body: { question: prompt } });
    expect(calls[1].body).toMatchObject({ question: scoped, mode: "QUESTION" });
    if (many) {
      await page.route(url => url.pathname.endsWith("/" + app.id + "/help"), route => route.fulfill({ status: 403, json: {} }));
      await askAssistant(chat, "Какой статус заявки?");
      await expect(chat.getByText("Доступ к заявке изменился.")).toBeVisible();
      await expect(chat.getByText(current)).toHaveCount(0);
      await expect(chat.getByText(general)).toHaveCount(0);
    }
    await page.reload();
    await expect(chat).toBeHidden();
    expect(calls).toHaveLength(2);
  });
}

for (const role of ["ANALYST", "AGENT"] as const) {
  test(role + " cabinet uses its own endpoint and renders answered and missing clauses together", async ({ page }) => {
    const calls = await cabinet(page, role);
    const chat = page.getByRole("dialog", { name: "Помощник" });
    const question = "Зачем нужна выписка и какова комиссия?";
    await askAssistant(chat, question);
    await expect(chat.getByText(general)).toBeVisible();
    await expect(chat.getByText("Размер комиссии пока не указан.")).toBeVisible();
    expect(calls).toEqual([{ path: "/api/" + (role === "AGENT" ? "agent" : "backoffice") + "/help", body: { question } }]);
  });
}
