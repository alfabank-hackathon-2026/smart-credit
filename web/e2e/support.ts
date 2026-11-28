import { expect, type Locator, type Page } from "@playwright/test";

// Demo accounts exposed on the login screen, keyed by the visible name.
export const DEMO = {
  client: "Северная пекарня",
  clientWarehouse: "Балтийский склад",
  viewer: "Мария Бухгалтер",
  analyst: "Анна Аналитик",
  agent: "Елена Агент",
  agent2: "Иван Агент",
} as const;

export type Problems = string[];

/**
 * Collects anything a real user would call a bug: console errors, uncaught
 * exceptions and failed network responses.
 */
export function trackProblems(page: Page): Problems {
  const problems: Problems = [];
  page.on("console", (message) => {
    if (message.type() === "error") problems.push(`console: ${message.text().slice(0, 300)}`);
  });
  page.on("pageerror", (error) => problems.push(`pageerror: ${String(error).slice(0, 300)}`));
  page.on("response", (response) => {
    if (response.status() >= 400) {
      const url = new URL(response.url());
      problems.push(`${response.status()} ${response.request().method()} ${url.pathname}${url.search}`);
    }
  });
  return problems;
}

export async function loginAs(page: Page, who: string): Promise<void> {
  await page.goto("/login");
  await page.getByRole("button", { name: new RegExp(who) }).first().click();
  await expect(page).not.toHaveURL(/\/login/, { timeout: 15_000 });
}

/** Exact code-point length of an input value, as the contracts count characters. */
export function codePoints(text: string): number {
  return [...text].length;
}


export async function askAssistant(chat: Page | Locator, question: string) {
  await chat.getByRole("textbox", { name: "Свой вопрос" }).fill(question);
  await chat.getByRole("button", { name: "Отправить", exact: true }).click();
}
