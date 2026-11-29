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
  await expect(nav.getByRole("link", { name: "Мои кредиты" })).toBeVisible();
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

test("agent folders identify the borrower and open the right dossier", async ({ page }, testInfo) => {
  await restoreRole(page, "ANALYST");
  const names = [
    ["ООО «Северная пекарня»", "7707083893", "Оборотный кредит"],
    ["ООО «Балтийский склад»", "7810755500", "Демо: профиль ИП и ООО"],
    ["ИП Демо Предприниматель", "990000000115", "Оборотный кредит"],
  ];
  const items = names.map(([company_name, company_inn, product_name], i) => ({
    application_id: `00000000-0000-4000-8000-00000000000${i}`, dossier_version: 2,
    received_at: `2026-11-29T07:1${i}:00Z`, company_name, company_inn, product_name,
  }));
  await page.route("**/api/backoffice/products*", route => route.fulfill({ json: { items: [] } }));
  await page.route("**/api/backoffice/applications?**", route => route.fulfill({ json: { items: [] } }));
  await page.route("**/api/backoffice/partner-intakes?**", route => route.fulfill({ json: { items } }));
  await page.goto("/bank?status=MANUAL_REVIEW");
  const list = page.getByRole("region", { name: "Папки от агентов" });
  const link = list.getByRole("link", { name: /Балтийский склад/ });
  await expect(link).toContainText("Кредит для ИП и ООО");
  await expect(link).toContainText("ИНН 7810755500");
  await expect(list).not.toContainText(/Версия|00000000-/);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await expect(link).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await page.screenshot({ path: testInfo.outputPath(`intakes-${width}.png`) });
  }
  await page.route("**/partner-collection", route => route.fulfill({ json: {
    ...items[1], supplied_documents: [], request_from_client: [], tasks: [],
    supplied_fields: { company: { name: items[1].company_name, inn: items[1].company_inn } },
  } }));
  await link.click();
  await expect(page).toHaveURL(`/bank/intakes/${items[1].application_id}?status=MANUAL_REVIEW`);
  await expect(page.getByText("ООО «Балтийский склад» · ИНН 7810755500")).toBeVisible();
  await page.getByRole("main").getByRole("link", { name: /Очередь$/ }).click();
  await expect(page).toHaveURL("/bank?status=MANUAL_REVIEW");
});
