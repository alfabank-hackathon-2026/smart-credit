import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

test.describe("кабинеты: страницы и изоляция ролей", () => {
  test("вход имеет основную область, а все разделы доступны на узком экране с клавиатуры", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 800 });
    await page.goto("/login");
    await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toBeVisible();
    await loginAs(page, DEMO.client);

    const nav = page.getByRole("navigation", { name: "Разделы" });
    expect(await nav.evaluate((element) => element.scrollWidth)).toBeLessThanOrEqual(await nav.evaluate((element) => element.clientWidth));
    const company = nav.getByRole("link", { name: "Компания" });
    await company.focus();
    await company.press("Enter");
    await expect(page.getByRole("heading", { level: 1, name: "Сведения о бизнесе" })).toBeVisible();
    await expect(page.getByRole("main")).toBeFocused();
  });

  test("клиент открывает все разделы без ошибок консоли и сети", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.client);

    for (const [route, heading] of [
      ["/cabinet", "Мои заявки"],
      ["/cabinet/products", "Подобрать кредит"],
      ["/cabinet/company", "Сведения о бизнесе"],
      ["/cabinet/assistance", "Помогите подобрать кредит"],
    ] as const) {
      await page.goto(route);
      await expect(page.getByRole("heading", { level: 1, name: heading })).toBeVisible();
    }

    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("аналитик видит очередь и открывает дело", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.analyst);
    await expect(page.getByRole("heading", { level: 1, name: "Очередь дел" })).toBeVisible();

    await page.getByRole("link", { name: /Балтийский склад/ }).first().click();
    await expect(page).toHaveURL(/\/bank\/cases\//);
    await expect(page.getByRole("heading", { name: "Резюме дела" })).toBeVisible();

    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("агент видит свой кабинет", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.agent);
    await expect(page.getByRole("heading", { level: 1, name: "Кабинет агента" })).toBeVisible();
    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("чужая роль не открывает раздел: клиента уводит из банка, агента — из кабинета клиента", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/bank");
    await expect(page).toHaveURL(/\/cabinet$/);

    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.agent);
    await page.goto("/cabinet");
    await expect(page).toHaveURL(/\/agent$/);
    await page.goto("/bank");
    await expect(page).toHaveURL(/\/agent$/);
  });
});
