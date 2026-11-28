import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

/**
 * Сквозной сценарий сопровождения: клиент просит помочь с подбором,
 * агент принимает назначение, получает доступ и передаёт рекомендацию,
 * клиент подтверждает выбор и получает черновик заявки.
 */
test.describe("сценарий трёх ролей: сопровождение", () => {
  test("клиент → агент → клиент", async ({ page }) => {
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

    // Агент принимает назначение и ждёт открытия доступа.
    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.agent);
    const incoming = page.getByRole("region", { name: "Входящие назначения" });
    await expect(incoming.getByRole("link", { name: DEMO.client })).toHaveCount(0);
    await incoming.getByRole("link", { name: "Запрос на сопровождение", exact: true }).click();
    await page.getByRole("button", { name: "Принять назначение" }).click();

    // Доступ открывается не сразу — кабинет опрашивает статус.
    const fitting = page.getByRole("checkbox").filter({ hasNotText: "не финансирует" }).last();
    await expect(fitting).toBeVisible({ timeout: 40_000 });
    await expect(page.getByRole("heading", { level: 1, name: /Северная пекарня/ })).toBeVisible();
    await fitting.check();
    await page.locator("#agent-rec-reason").fill("Подходит по сумме, сроку и цели, ставка ниже.");
    await page.getByRole("button", { name: "Передать рекомендацию клиенту" }).click();
    await expect(page.getByText("Ждёт клиента")).toBeVisible();

    // Клиент видит рекомендацию и подтверждает выбор.
    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/assistance");
    await page.locator("a").filter({ hasText: "Подбор кредита" }).last().click();
    await expect(page.getByText("Варианты от агента")).toBeVisible();
    await page.getByRole("button", { name: "Подтвердить выбор" }).click();
    await page.getByRole("link", { name: "Перейти к заявке" }).click();
    await expect(page).toHaveURL(/\/cabinet\/applications\//);
    await expect(page.getByText("Условия кредита")).toBeVisible();
    await expect(page.locator("#amount")).toHaveValue(/2\s?500\s?000/);

    // Черновик из рекомендации можно довести до отправки: прикладываем документы,
    // которые требует план, и отправляем заявку в банк.
    const files = page.locator('input[type="file"]');
    const slots = await files.count();
    expect(slots).toBeGreaterThan(0);
    for (let i = 0; i < slots; i++) {
      await files.nth(i).setInputFiles({
        name: `document-${i + 1}.txt`,
        mimeType: "text/plain",
        buffer: Buffer.from(`Документ ${i + 1} для заявки.\nОборот и прибыль подтверждены.`),
      });
    }
    await expect(page.getByText(/Приложите:/)).toBeHidden();
    await page.getByRole("button", { name: "Отправить заявку" }).click();
    await expect(page.getByText(/Отправлена|На рассмотрении/).first()).toBeVisible();

    // Заявка появилась в очереди банка.
    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.analyst);
    await expect(page.getByRole("link", { name: /Северная пекарня/ }).first()).toBeVisible();

    expect(problems, problems.join("\n")).toEqual([]);
  });
});
