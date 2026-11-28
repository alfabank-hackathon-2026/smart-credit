import { expect, test, type Page } from "@playwright/test";

async function restoreRole(page: Page, role: "CLIENT" | "ANALYST") {
  await page.route("**/api/auth/refresh", route => route.fulfill({ json: { access_token: "test-session" } }));
  await page.route("**/api/auth/me", route => route.fulfill({ json: {
    id: "reflow-user", email: "reflow@example.test", full_name: "Ирина Тестовая", role, can_submit: true,
    organization: role === "CLIENT" ? { id: "org", name: "ООО «Северная пекарня»" } : null,
  } }));
}

test("the full client menu, including loans and sign-out, fits at each supported width", async ({ page }) => {
  await restoreRole(page, "CLIENT");
  await page.route("**/api/client/products*", route => route.fulfill({ json: { items: [] } }));
  await page.goto("/cabinet/products");
  const nav = page.getByRole("navigation", { name: "Разделы" });
  await expect(nav.getByRole("link")).toHaveText(["Мои заявки", "Мои кредиты", "Подобрать кредит", "Компания"]);
  await expect(page.getByRole("link", { name: "Помогите подобрать кредит" })).toHaveCount(0);
  for (const width of [375, 430, 768, 960, 961, 1024, 1060, 1440, 1920]) {
    await page.setViewportSize({ width, height: 900 });
    const bounds = await page.getByRole("button", { name: "Выйти" }).boundingBox();
    expect(bounds!.x + bounds!.width, String(width)).toBeLessThanOrEqual(width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth), String(width)).toBeLessThanOrEqual(width);
  }
});

test("waiting filter distinguishes an empty first page from the end of the queue", async ({ page }) => {
  await restoreRole(page, "ANALYST");
  await page.route("**/api/backoffice/products*", route => route.fulfill({ json: { items: [] } }));
  await page.route("**/api/backoffice/applications?**", route => {
    const params = new URL(route.request().url()).searchParams;
    const recent = { id: "55555555-5555-4555-8555-555555555555", status: "MANUAL_REVIEW", created_at: new Date().toISOString() };
    const lastPage = params.has("cursor");
    return route.fulfill({ json: { items: lastPage ? [] : [recent], next_cursor: lastPage ? null : "next" } });
  });
  await page.goto("/bank?status=MANUAL_REVIEW&waiting=day");
  await expect(page.getByRole("navigation").getByRole("link", { name: "Кредиты", exact: true })).toHaveAttribute("href", "/bank/loans");
  await expect(page.getByText(/Среди загруженных дел/)).toBeVisible();
  await page.getByRole("button", { name: "Показать ещё" }).click();
  await expect(page.getByText("Под эти фильтры дел нет.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Показать ещё" })).toHaveCount(0);
});
