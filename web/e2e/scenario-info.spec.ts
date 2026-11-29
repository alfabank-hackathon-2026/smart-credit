import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

/**
 * Запрос данных: аналитик просит уточнение, клиент отвечает,
 * заявка возвращается в ручной разбор.
 */
test.describe("сценарий банк ↔ клиент: запрос данных", () => {
  test("аналитик запрашивает данные, клиент отвечает", async ({ page }) => {
    test.setTimeout(120_000);
    const problems = trackProblems(page);

    await loginAs(page, DEMO.analyst);
    await page.getByRole("link", { name: /Балтийский склад/ }).first().click();
    await page.getByRole("button", { name: "Взять в работу" }).click();
    await page.getByRole("radio", { name: /Запросить данные/ }).check();
    await page.locator("#d-msg").fill("Пришлите выписку за последние 3 месяца.");
    await page.locator("#d-requirements input[type=checkbox]").first().check();
    await page.locator("#d-comment").fill("Проверяю полноту данных.");
    await page.getByRole("button", { name: "Зафиксировать решение" }).click();
    await expect(page.getByRole("heading", { name: "Решение" })).toBeHidden({ timeout: 15_000 });

    // Клиент видит запрос и отвечает.
    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.clientWarehouse);
    const needsInfo = page.getByRole("link", { name: /Экспресс-оборотный.*Нужны данные/ });
    await expect(needsInfo).toBeVisible();
    await needsInfo.click();
    await expect(page.getByText("Пришлите выписку за последние 3 месяца.").first()).toBeVisible();
    await page.locator("#info-COMPANY_REVENUE_12M").fill("20000000");
    await page.getByRole("button", { name: "Отправить ответ банку" }).click();
    await expect(page.locator("#info-COMPANY_REVENUE_12M")).toBeHidden({ timeout: 15_000 });
    await expect(page.getByRole("heading", { name: "На рассмотрении" })).toBeVisible();

    await page.getByText("Данные заявки", { exact: true }).click();
    const companyCards = page.locator(".summary .company-snapshot-cards");
    await expect(companyCards.getByText("Компания", { exact: true })).toBeVisible();
    await expect(companyCards.getByText("Выручка за 12 мес.", { exact: true })).toBeVisible();

    // Заявка вернулась аналитику на ручной разбор.
    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.analyst);
    await page.getByRole("link", { name: /Балтийский склад/ }).first().click();
    // Ответ клиента возвращает дело тому же аналитику: карточка опрашивает
    // конвейер и сама открывает форму решения, брать дело заново не нужно.
    await expect(page.getByRole("heading", { name: "Решение" })).toBeVisible({ timeout: 40_000 });
    await expect(page.getByRole("button", { name: "Взять в работу" })).toHaveCount(0);
    await expect(page.getByText("Сумма к выручке", { exact: true }).locator("..").getByText("9,0%", { exact: true })).toBeVisible();

    expect(problems, problems.join("\n")).toEqual([]);
  });
});
