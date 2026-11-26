import { expect, test } from "@playwright/test";
import { DEMO, codePoints, loginAs, trackProblems } from "./support";

test.describe("сквозной сценарий банк ↔ клиент", () => {
  test("аналитик отказывает по делу, клиент видит отказ и причину", async ({ page }) => {
    const problems = trackProblems(page);

    await loginAs(page, DEMO.analyst);
    await page.getByRole("link", { name: /Балтийский склад/ }).first().click();
    await expect(page).toHaveURL(/\/bank\/cases\//);
    await page.getByRole("button", { name: "Взять в работу" }).click();

    await expect(page.getByRole("heading", { name: "Решение" })).toBeVisible();
    await page.getByRole("radio", { name: /Отказать/ }).check();

    // Контракт: причина для клиента — 500 символов, внутренний комментарий — 2000.
    const reason = page.locator("#d-public");
    await reason.fill("П".repeat(600));
    expect(codePoints(await reason.inputValue())).toBe(500);
    const comment = page.locator("#d-comment");
    await comment.fill("К".repeat(2200));
    expect(codePoints(await comment.inputValue())).toBe(2000);

    await reason.fill("Не хватает данных о текущей долговой нагрузке.");
    await comment.fill("Отказ по правилам риска в ручном разборе.");
    await page.getByRole("button", { name: "Зафиксировать решение" }).click();

    await expect(page.getByText("Отказ", { exact: false }).first()).toBeVisible();
    await expect(page.getByRole("heading", { name: "Решение" })).toBeHidden();

    // Клиент той же компании видит отказ без перезагрузки стенда.
    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.clientWarehouse);
    await page.goto("/cabinet");
    const rejected = page.locator(".archive").getByRole("link", { name: /Экспресс-оборотный.*Отказ/ });
    await expect(rejected).toBeHidden();
    await page.getByText("Архив заявок", { exact: true }).click();
    await expect(rejected).toBeVisible();
    await rejected.click();
    await expect(page.getByText("Не хватает данных о текущей долговой нагрузке.").first()).toBeVisible();

    expect(problems, problems.join("\n")).toEqual([]);
  });
});
