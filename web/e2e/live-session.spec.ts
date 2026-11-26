import { expect, test } from "@playwright/test";

test("a temporary session outage can be retried from the original protected URL", async ({ page }) => {
  let available = false;
  await page.route("**/api/auth/refresh", route => route.fulfill({ status: available ? 401 : 503, json: {} }));
  await page.goto("/cabinet/company?from=profile");
  await expect(page.getByRole("alert")).toContainText("сессию");
  await expect(page.getByRole("heading", { name: "Сведения о бизнесе" })).toHaveCount(0);
  await expect(page).toHaveURL(/\/cabinet\/company\?from=profile$/);
  available = true;
  await page.getByRole("button", { name: "Повторить" }).click();
  await expect(page).toHaveURL(/\/login$/);
});

test("invalid email has a field error and makes no login request", async ({ page }) => {
  let logins = 0;
  await page.route("**/api/auth/**", route => {
    if (route.request().url().endsWith("/login")) logins++;
    return route.fulfill({ status: 401, json: {} });
  });
  await page.goto("/login");
  const email = page.getByLabel("Электронная почта");
  await email.fill("abc");
  await page.getByLabel("Пароль", { exact: true }).fill("example");
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  await expect(email).toHaveAttribute("aria-invalid", "true");
  await expect(email).toBeFocused();
  expect(logins).toBe(0);
});
