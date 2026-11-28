import { expect, test } from "@playwright/test";
import { DEMO, loginAs } from "./support";

async function draft(page: import("@playwright/test").Page) {
  await loginAs(page, DEMO.clientWarehouse);
  await page.goto("/cabinet/products");
  await page.getByRole("button", { name: "Оформить заявку" }).first().click();
  await expect(page).toHaveURL(/\/cabinet\/applications\//);
  await expect(page.locator("#amount")).toBeVisible();
}

test("draft delete confirmation moves focus to safe action and restores it", async ({ page }) => {
  await draft(page);
  await expect(page.getByRole("button", { name: "Помогите подобрать кредит" })).toHaveCount(0);
  const trigger = page.getByRole("button", { name: "Удалить черновик" });
  await trigger.focus();
  await trigger.press("Enter");
  const cancel = page.getByRole("button", { name: "Отмена", exact: true });
  await expect(cancel).toBeFocused();
  await cancel.press("Enter");
  await expect(trigger).toBeFocused();
});

test("dirty form survives reload before debounce; conflicting version is never silently retried", async ({ page }) => {
  await draft(page);
  await page.clock.install();
  const amount = page.locator("#amount");
  await amount.fill("2000000");
  await expect(page.getByText("Есть несохранённые изменения", { exact: true })).toBeVisible();
  const id = new URL(page.url()).pathname.split("/").at(-1);
  const key = `smart-credit:draft-v2:${id}`;
  await expect.poll(() => page.evaluate(key => JSON.parse(sessionStorage.getItem(key) ?? "null")?.pendingPrefill?.amount?.amount_kopecks, key)).toBe(200_000_000);
  await page.reload();
  await expect(amount).toHaveValue(/2\s?000\s?000/);
  await expect(page.getByText(/Сохранено в/)).toBeVisible();
  await amount.fill("2100000");
  await page.evaluate(key => { const value = JSON.parse(sessionStorage.getItem(key)!); value.baseVersion++; sessionStorage.setItem(key, JSON.stringify(value)); }, key);
  await page.reload();
  await expect(amount).toHaveValue(/2\s?100\s?000/);
  await expect(page.getByText("Изменения не сохранились", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Загрузить серверную версию" })).toBeVisible();
  await expect(page.getByText(/автоматическая перезапись отключена/)).toBeVisible();
});

test("logout clears session data and old local assistance references", async ({ page }) => {
  await loginAs(page, DEMO.clientWarehouse);
  await page.evaluate(() => { sessionStorage.setItem("smart-credit:draft-v2:test", "draft"); localStorage.setItem("smart-credit-assistance-refs-v1:test", "refs"); });
  await page.getByRole("button", { name: "Выйти" }).click();
  await expect(page).toHaveURL(/\/login/);
  expect(await page.evaluate(() => [sessionStorage.getItem("smart-credit:draft-v2:test"), localStorage.getItem("smart-credit-assistance-refs-v1:test")])).toEqual([null, null]);
});

for (const width of [375, 430, 768, 1024, 1440, 1920]) {
  test(`client routes reflow at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await loginAs(page, DEMO.clientWarehouse);
    for (const route of ["/cabinet", "/cabinet/products", "/cabinet/company"]) {
      await page.goto(route);
      await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toBeVisible();
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth + 1), route).toBe(true);
    }
  });
}

test("logout also closes a company profile open in another tab", async ({ page, context }) => {
  await loginAs(page, DEMO.clientWarehouse);
  const profile = await context.newPage();
  await profile.goto("/cabinet/company");
  await expect(profile.locator("#inn")).toBeVisible();
  await profile.evaluate(() => sessionStorage.setItem("smart-credit:draft-v2:test", "draft"));
  await page.getByRole("button", { name: "Выйти" }).click();
  await expect(profile).toHaveURL(/\/login$/);
  await expect(profile.locator("#inn")).toHaveCount(0);
  expect(await profile.evaluate(() => sessionStorage.getItem("smart-credit:draft-v2:test"))).toBeNull();
});
