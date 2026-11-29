import { expect, test } from "@playwright/test";
import { sendDossier, acceptForClient, signDocuments, participant } from "./demo-journey";

test("с обычного входа демо работает автономно и сохраняет кэш рабочей сессии", async ({ page }) => {
  const calls: string[] = [];
  await page.route(url => url.pathname.startsWith("/api/"), route => {
    calls.push(new URL(route.request().url()).pathname);
    return route.fulfill({ status: 401, json: {} });
  });
  await page.goto("/login");
  await page.getByText("Кредит через агентство", { exact: true }).click();
  await page.evaluate(() => sessionStorage.setItem("smart-credit:draft-v2:live", "keep"));
  calls.length = 0;
  await page.getByRole("link", { name: /^Агентство · Вознаграждение и документ/ }).click();
  await sendDossier(page);
  await acceptForClient(page);
  await signDocuments(page);
  await participant(page, "Агент");
  await page.getByRole("link", { name: "Вознаграждение по делу" }).click();
  await expect(page.getByText(/10\s000/).first()).toBeVisible();
  expect(calls).toEqual([]);
  expect(await page.evaluate(() => sessionStorage.getItem("smart-credit:draft-v2:live"))).toBe("keep");
});
