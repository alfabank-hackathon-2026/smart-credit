import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

test("черновик забирает сохранённые данные компании по явному действию", async ({ page }) => {
  const problems = trackProblems(page);
  await loginAs(page, DEMO.client);
  await page.goto("/cabinet/company");
  await page.locator("#inn").fill("7707083893");
  await page.locator("#name").fill("ООО «Северная пекарня»");
  await page.locator("#okved").fill("10.71");
  await page.locator("#registered_at").fill("2020-01-15");
  await page.locator("#revenue").fill("12000000");
  await page.locator("#profit").fill("1500000");
  await page.locator("#obligations").fill("0");
  await page.getByRole("button", { name: "Сохранить", exact: true }).click();
  await expect(page.getByText("Сохранено", { exact: true })).toBeVisible();

  await page.goto("/cabinet/products");
  await page.getByRole("button", { name: "Оформить заявку" }).first().click();
  await expect(page).toHaveURL(/\/cabinet\/applications\//);
  await page.locator("#amount").fill("2000000");
  await expect(page.getByText(/Сохранено/).first()).toBeVisible();
  const draft = page.url();

  await page.goto("/cabinet/company");
  await page.locator("#revenue").fill("18000000");
  await page.getByRole("button", { name: "Сохранить", exact: true }).click();
  await expect(page.getByText("Сохранено", { exact: true })).toBeVisible();

  await page.goto(draft);
  const company = page.locator("details").filter({ has: page.getByText("Данные компании", { exact: true }) });
  await company.locator("summary").click();
  await expect(company.getByText(/12\s000\s000/)).toBeVisible();
  await page.getByRole("button", { name: "Обновить данные из профиля" }).click();
  await expect(company.getByText(/18\s000\s000/)).toBeVisible();
  await expect(page.locator("#amount")).toHaveValue(/2\s000\s000/);

  await page.reload();
  await company.locator("summary").click();
  await expect(company.getByText(/18\s000\s000/)).toBeVisible();
  expect(problems, problems.join("\n")).toEqual([]);
});
