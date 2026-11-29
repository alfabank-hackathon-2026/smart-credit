import { expect, type Page } from "@playwright/test";
import { scenarios, isPartnerScenario } from "../src/demo/scenarios";

export async function start(page: Page, id: string) {
  const scenario = scenarios.find(s => s.id === id)!;
  await page.goto("/login");
  await page.getByText(isPartnerScenario(scenario) ? "Кредит через агентство" : "Клиент и банк", { exact: true }).click();
  await page.getByRole("link", { name: new RegExp("^" + scenario.title) }).click();
  await expect(page.getByRole("contentinfo").getByRole("navigation", { name: "Участники сценария" })).toBeVisible();
}
export async function participant(page: Page, name: string) {
  const roles = page.getByRole("navigation", { name: "Участники сценария" });
  // A pending mock write can defer the role change until after the click returns.
  await Promise.all([
    page.waitForEvent("domcontentloaded"),
    roles.getByRole("link", { name, exact: true }).click(),
  ]);
  await expect(roles).toBeVisible();
}

export async function sign(page: Page) {
  await page.getByRole("button", { name: "Принять предложение" }).click({ timeout: 30000 });
  await signDocuments(page);
}

export async function signDocuments(page: Page) {
  await page.getByLabel("Подтверждаю выбранные условия кредита").check();
  await page.getByRole("button", { name: "Подписать договор" }).click();
  await page.getByRole("link", { name: "Перейти к обслуживанию кредита" }).click({ timeout: 20000 });
  await expect(page.getByRole("heading", { name: "Проводки" })).toBeVisible();
  await expect(page.getByRole("cell", { name: "Выдача", exact: true })).toBeVisible();
}

export async function submit(page: Page) {
  await page.getByRole("button", { name: "Отправить заявку", exact: true }).click();
  await expect(page.getByRole("heading", { name: /^(Отправлена|На рассмотрении)$/ })).toBeVisible();
}

export async function sendDossier(page: Page) {
  await page.getByRole("button", { name: "Отправить заявку в банк", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Заявка в банке", exact: true })).toBeVisible();
}

export async function acceptForClient(page: Page) {
  await page.getByRole("button", { name: "Принять предложение", exact: true }).click({ timeout: 30000 });
  const documents = page.getByLabel("Ссылка клиенту на документы");
  await expect(documents).toBeVisible({ timeout: 30000 });
  const url = new URL(await documents.inputValue());
  expect(url.origin).toBe(new URL(page.url()).origin);
  expect(url.pathname).toMatch(/^\/demo\/[^/]+\/cabinet\/applications\/[0-9a-f-]{36}$/);
  expect(url.hash).toBe("#documents");
  await page.goto(url.href);
  await expect(page.getByRole("button", { name: "Подписать договор", exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Принять предложение", exact: true })).toHaveCount(0);
}
