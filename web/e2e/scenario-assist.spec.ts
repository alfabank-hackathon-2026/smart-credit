import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

// The old client assistance route is hidden from the client cabinet.
test.describe.skip("запрос сопровождения", () => {
  test("клиент отправляет запрос", async ({ page }) => {
    test.setTimeout(120_000);
    const problems = trackProblems(page);

    // Профиль компании нужен, чтобы подтвердить выбор продукта.
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/company");
    await page.locator("#inn").fill("7707083893");
    await page.locator("#name").fill("ООО «Северная пекарня»");
    await page.locator("#okved").fill("10.71");
    await page.locator("#registered_at").fill("2020-01-15");
    await page.locator("#revenue").fill("12000000");
    await page.locator("#profit").fill("1500000");
    await page.locator("#obligations").fill("0");
    await page.getByRole("button", { name: "Сохранить" }).click();
    await expect(page.getByText("Сохранено")).toBeVisible();

    // Клиент просит агента помочь с подбором.
    await page.goto("/cabinet/assistance");
    await page.locator("#help-purpose").selectOption("EQUIPMENT");
    await page.locator("#help-amount").fill("2500000");
    await page.locator("#help-term").fill("24");
    await page.locator("#help-description").fill("Покупка печи для производства");
    await page.getByRole("checkbox").check();
    await page.getByRole("button", { name: "Запросить помощь" }).click();
    await expect(page.getByText("Ждём ответа агента")).toBeVisible();

    expect(problems, problems.join("\n")).toEqual([]);
  });
});
