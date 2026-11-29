import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

test.describe("запрос сопровождения", () => {
  test("клиент отправляет запрос", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.clientWarehouse);
    await page.getByRole("navigation", { name: "Разделы" }).getByRole("link", { name: "Помощь агента" }).click();
    await page.locator("#help-purpose").selectOption("EQUIPMENT");
    await page.locator("#help-amount").fill("2500000");
    await page.locator("#help-term").fill("24");
    await page.locator("#help-description").fill("Покупка печи для производства");
    await expect(page.getByRole("button", { name: "Запросить помощь" })).toBeDisabled();
    await page.getByLabel("Разрешаю агенту работать с этим запросом").check();
    await page.getByRole("button", { name: "Запросить помощь" }).click();
    await expect(page.getByText("Ждём ответа агента")).toBeVisible();

    expect(problems, problems.join("\n")).toEqual([]);
  });
});
