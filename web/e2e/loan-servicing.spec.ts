import { expect, test } from "@playwright/test";
import { DEMO, loginAs } from "./support";
const loanId = "01010101-0000-4000-8000-000000000001";

test("demo loans show the account registry and handle a missing loan", async ({ page }) => {
  await loginAs(page, DEMO.client);
  await page.goto("/cabinet/loans");
  await expect(page.getByText(/Кредитов пока нет/)).toBeVisible();
  await page.goto("/cabinet/loans/" + loanId);
  await expect(page.getByRole("alert")).toBeVisible();
});
