import { expect, test } from "@playwright/test";
import { DEMO, loginAs } from "./support";
const loanId = "01010101-0000-4000-8000-000000000001";

test("demo loan links explain availability without a transport error", async ({ page }) => {
  await loginAs(page, DEMO.client);
  for (const path of ["/cabinet/loans", "/cabinet/loans/" + loanId]) {
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(page.getByText(/Обслуживание кредитов доступно при подключении к банку/)).toBeVisible();
    await expect(page.getByRole("alert")).toHaveCount(0);
  }
});
