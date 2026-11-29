import { expect, test } from "@playwright/test";
import { DEMO, loginAs } from "./support";

test("the compact header follows its visual tab order", async ({ page, browserName }) => {
  await page.setViewportSize({ width: 375, height: 900 });
  await loginAs(page, DEMO.clientWarehouse);
  await page.goto("/cabinet/products");
  const nav = page.getByRole("navigation", { name: "Разделы" });
  const lastLink = nav.getByRole("link").last();
  const logout = page.getByRole("button", { name: "Выйти" });
  await lastLink.focus();
  // macOS WebKit uses Option-Tab to include all interactive controls.
  await lastLink.press(browserName === "webkit" && process.platform === "darwin" ? "Alt+Tab" : "Tab");
  await expect(logout).toBeFocused();
  const last = await lastLink.boundingBox();
  const end = await logout.boundingBox();
  expect(end!.y + end!.height).toBeGreaterThanOrEqual(last!.y + last!.height / 2);
  const loans = nav.getByRole("link", { name: "Мои кредиты", exact: true });
  await expect(loans).toBeVisible();
  await expect(loans).toHaveAttribute("href", "/cabinet/loans");
});

test("queue metrics leave filters in place and each case fits the mobile viewport", async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 900 });
  await loginAs(page, DEMO.analyst);
  await expect(page.getByText("Новых папок нет.", { exact: true })).toBeVisible();
  const status = page.getByRole("combobox", { name: /Статус/ });
  const summary = page.locator("summary").filter({ hasText: "Сводка очереди" });
  const before = await status.boundingBox();
  await summary.click();
  await expect(page.getByRole("button", { name: /Ждут больше суток/ })).toBeVisible();
  const after = await status.boundingBox();
  expect(Math.abs(after!.y - before!.y)).toBeLessThanOrEqual(1);
  await summary.click();
  for (const width of [375, 430, 768, 1024, 1440, 1920]) {
    await page.setViewportSize({ width, height: 900 });
    const row = page.getByRole("row").filter({ has: page.getByRole("link", { name: /Балтийский склад/ }) });
    await expect(row).toBeVisible();
    const left = await row.getByRole("cell").first().boundingBox();
    const right = await row.getByRole("cell").last().boundingBox();
    expect(left!.x).toBeGreaterThanOrEqual(0);
    expect(right!.x + right!.width, String(width)).toBeLessThanOrEqual(width);
  }
});

test("queue filter chips remove individual constraints and reset to working cases", async ({ page }) => {
  await loginAs(page, DEMO.analyst);
  await page.goto("/bank?status=MANUAL_REVIEW&assignee=unassigned&waiting=day&source=demo");
  const filters = page.getByRole("group", { name: "Выбранные фильтры" });
  const status = page.getByRole("combobox", { name: "Статус" });
  await filters.getByRole("button", { name: /Снять фильтр «Ожидание/ }).press("Enter");
  await expect(status).toBeFocused();
  await expect(status).toHaveValue("MANUAL_REVIEW");
  await expect(page).not.toHaveURL(/waiting=/);
  await page.getByRole("button", { name: /Снять фильтр «Исполнитель/ }).click();
  await expect(page.getByRole("combobox", { name: "Исполнитель" })).toBeFocused();
  await status.selectOption("all");
  await expect(filters.getByRole("button", { name: "Снять фильтр «Статус — Все»" })).toBeVisible();
  await filters.getByRole("button", { name: "Сбросить фильтры" }).click();
  await expect(status).toBeFocused();
  await expect(status).toHaveValue("");
  await expect(page).toHaveURL(/\/bank\?source=demo$/);
  await expect(filters).toHaveCount(0);
});

test("returning from a case restores queue filters after a reload", async ({ page }) => {
  await loginAs(page, DEMO.analyst);
  await page.goto("/bank?status=MANUAL_REVIEW&waiting=day");
  const waitingFilter = page.getByText(/Показаны дела на ручном разборе, которые ждут больше суток/);
  await expect(waitingFilter).toBeVisible();
  const assignee = page.getByRole("combobox", { name: "Исполнитель" });
  await assignee.selectOption("unassigned");
  const filteredUrl = /\/bank\?status=MANUAL_REVIEW&waiting=day&assignee=unassigned$/;
  await expect(page).toHaveURL(filteredUrl);
  await page.getByRole("link", { name: /Балтийский склад/ }).click();
  await page.getByRole("heading", { name: /Балтийский склад/ }).waitFor();
  await page.reload();
  await page.getByRole("link", { name: /Очередь$/ }).click();
  await expect(page).toHaveURL(filteredUrl);
  await expect(assignee).toHaveValue("unassigned");
  await expect(waitingFilter).toBeVisible();
});
