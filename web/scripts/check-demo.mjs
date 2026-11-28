import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";
import { chromium, expect } from "@playwright/test";

process.loadEnvFile(new URL("../../.env", import.meta.url));
const baseURL = "http://localhost:" + (process.env.WEB_PORT || "3000");
const browser = await chromium.launch({ channel: "chrome" });

async function checkRole(email, password, home, check) {
  const context = await browser.newContext({ baseURL });
  try {
    const page = await context.newPage();
    const errors = [];
    page.on("pageerror", error => errors.push(error.message));
    await page.goto("/login");
    await page.getByLabel("Электронная почта").fill(email);
    await page.getByLabel("Пароль", { exact: true }).fill(password);
    async function signIn() {
      const [response] = await Promise.all([
        page.waitForResponse(r => new URL(r.url()).pathname === "/api/auth/login" && r.request().method() === "POST"),
        page.getByRole("button", { name: "Войти", exact: true }).click(),
      ]);
      return response;
    }
    let login = await signIn();
    if (login.status() === 429) {
      const seconds = Number(login.headers()["retry-after"] ?? 60);
      if (Number.isFinite(seconds) && seconds >= 0 && seconds <= 60) {
        await delay((seconds + 1) * 1000);
        login = await signIn();
      }
    }
    assert.ok(login.ok(), email + " login returned " + login.status());
    await page.waitForURL(url => url.pathname === home);
    await check(page);
    assert.deepEqual(errors, []);
    console.log(email + " OK");
  } finally {
    await context.close();
  }
}

async function visit(page, route, heading, ...paths) {
  const responses = Promise.all(paths.map(path => page.waitForResponse(response =>
    new URL(response.url()).pathname === "/api" + path && response.request().method() === "GET")));
  const [results] = await Promise.all([responses, page.goto(route)]);
  const bodies = [];
  for (const response of results) {
    assert.equal(response.status(), 200, new URL(response.url()).pathname);
    bodies.push(await response.json());
  }
  await expect(page.getByRole("heading", { level: 1, name: heading, exact: true })).toBeVisible();
  return bodies;
}

try {
  await checkRole("client@smart-credit.test", process.env.AUTH_DEV_CLIENT_PASSWORD, "/cabinet", async page => {
    const [applications] = await visit(page, "/cabinet", "Мои заявки", "/client/applications");
    if (applications.items.length) {
      const path = "/applications/" + applications.items[0].id;
      await visit(page, "/cabinet" + path, undefined, "/client" + path);
    }
    const [catalog] = await visit(page, "/cabinet/products", "Подобрать кредит", "/client/products");
    assert.ok(catalog.items.length, "The demo catalogue contains products");
    await expect(page.getByRole("button", { name: "Оформить заявку" }).first()).toBeVisible();
    await visit(page, "/cabinet/company", "Сведения о бизнесе", "/client/company");
    await visit(page, "/cabinet/assistance", "Мои сопровождения", "/client/assistances");
    await visit(page, "/cabinet/loans", "Мои кредиты", "/client/loans");
  });
  for (const [email, password] of [
    ["analyst@smart-credit.test", process.env.AUTH_DEV_ANALYST_PASSWORD],
    ["admin@smart-credit.test", process.env.AUTH_DEV_ADMIN_PASSWORD],
  ]) {
    await checkRole(email, password, "/bank", async page => {
      const [queue] = await visit(page, "/bank", "Очередь дел", "/backoffice/applications", "/backoffice/products");
      if (queue.items.length) {
        const id = queue.items[0].id;
        await visit(page, "/bank/cases/" + id, undefined, "/backoffice/applications/" + id);
      }
      await visit(page, "/bank/loans", "Кредиты", "/backoffice/loans");
    });
  }
  const agentPassword = process.env.AUTH_DEV_AGENT_PASSWORD ||
    readFileSync(new URL("../../.data/demo-agent-identity/password", import.meta.url), "utf8").trim();
  await checkRole("agent@smart-credit.test", agentPassword, "/agent", async page => {
    await visit(page, "/agent", "Кабинет агента", "/agent/assignments", "/agent/coins");
    await page.getByRole("banner").getByRole("button", { name: /^Условные монеты/ }).click();
    await expect(page.getByRole("button", { name: "Обновить журнал" })).toBeVisible();
  });
} finally {
  await browser.close();
}
