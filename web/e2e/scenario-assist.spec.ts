import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

test("старая ссылка на запрос помощи открывает заявки клиента", async ({ page }) => {
  const problems = trackProblems(page);
  await loginAs(page, DEMO.clientWarehouse);
  await page.goto("/cabinet/assistance?new=1");
  await expect(page).toHaveURL(/\/cabinet$/);
  await expect(page.getByRole("heading", { level: 1, name: "Мои заявки" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Помощь агента" })).toHaveCount(0);
  await expect(page.getByText("Запросить помощь", { exact: true })).toHaveCount(0);
  expect(problems).toEqual([]);
});
