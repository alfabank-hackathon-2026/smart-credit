import { expect, test } from "@playwright/test";

test("a temporary session outage can be retried from the original protected URL", async ({ page }) => {
  let available = false;
  await page.route("**/api/auth/refresh", route => route.fulfill({ status: available ? 401 : 503, json: {} }));
  await page.goto("/cabinet/company?from=profile");
  await expect(page.getByRole("alert")).toContainText("сессию");
  await expect(page.getByRole("heading", { name: "Сведения о бизнесе" })).toHaveCount(0);
  await expect(page).toHaveURL(/\/cabinet\/company\?from=profile$/);
  await page.getByRole("button", { name: "Помощник", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Помощник" });
  await dialog.getByRole("button", { name: "Как восстановить соединение?" }).click();
  await expect(dialog.getByRole("log")).toContainText("Проверьте подключение");
  await dialog.getByRole("button", { name: "Закрыть" }).click();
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

for (const mode of ["visible", "hidden"] as const) {
  test(`sign-in preserves the password when submitted ${mode}`, async ({ page }) => {
    const credentials = { email: "test@example.test", password: "Example-42!" };
    const submissions: unknown[] = [];
    await page.route("**/api/auth/refresh", route => route.fulfill({ status: 401, json: {} }));
    await page.route("**/api/auth/login", route => {
      submissions.push(route.request().postDataJSON());
      return route.fulfill({ json: { access_token: "test" } });
    });
    await page.route("**/api/auth/me", route => route.fulfill({ json: {
      id: "test", full_name: "Тест", role: "CLIENT", email: credentials.email, can_submit: true,
      organization: { id: "test-org", name: "Тест", inn: "7707083893" },
    } }));
    await page.goto("/login");
    await page.getByLabel("Электронная почта").fill(credentials.email);
    const password = page.getByLabel("Пароль", { exact: true });
    await expect(password).toHaveAttribute("type", "password");
    await password.fill(credentials.password);
    await password.press("Tab");
    const reveal = page.getByRole("button", { name: "Показать пароль" });
    await expect(reveal).toBeFocused();
    await reveal.press("Space");
    await expect(password).toHaveAttribute("type", "text");
    if (mode === "hidden") {
      await page.getByRole("button", { name: "Скрыть пароль" }).click();
      await expect(password).toHaveAttribute("type", "password");
    }
    await expect(password).toHaveValue(credentials.password);
    expect(submissions).toHaveLength(0);
    await page.getByRole("button", { name: "Войти", exact: true }).click();
    await expect(page).toHaveURL(/\/cabinet(?:\/|$)/);
    expect(submissions).toEqual([credentials]);
  });
}

test("the sign-in page has no assistant on desktop or mobile", async ({ page }) => {
  let status = 401;
  await page.route("**/api/auth/refresh", route => route.fulfill({ status, json: {} }));
  for (const [path, width, refreshStatus] of [["/login", 1280, 401], ["/login/", 320, 503]] as const) {
    status = refreshStatus;
    await page.goto(path);
    await page.setViewportSize({ width, height: 800 });
    await expect(page.getByRole("button", { name: "Войти", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Помощник", exact: true })).toHaveCount(0);
    await expect(page.locator("#workspace-assistant")).toHaveCount(0);
  }
});
