import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";

test("security edits respect identifier and Unicode limits before an autosave", async ({ page }) => {
  const cases = JSON.parse(readFileSync(new URL("../../pkg/requirements/testdata/cases.json", import.meta.url), "utf8")).cases;
  const { profile, product, form } = cases.find((entry: { scenario_id: string }) => entry.scenario_id === "regime_changed");
  const path = "/api/client/applications/draft";
  const money = { amount_kopecks: 100_000, currency: "RUB" };
  const app = { id: "draft", status: "DRAFT", version: 1, product_id: "product", company: profile, form, documents: [], allowed_actions: ["SUBMIT"] };
  let saves = 0;
  await page.clock.install();
  await page.route(/\/api\/(auth|client)\//, async route => {
    const { pathname } = new URL(route.request().url());
    if (pathname === `${path}/partner-collection`) return route.fulfill({ status: 404 });
    let response: unknown = {};
    if (pathname.endsWith("/refresh")) response = { access_token: "test" };
    if (pathname.endsWith("/me")) response = { id: "test", full_name: "Test", email: "test@example.test", role: "CLIENT", can_submit: true };
    if (pathname.endsWith("/products")) response = { items: [{ ...product, id: "product", min_amount: money, max_amount: money, purpose_tags: ["WORKING_CAPITAL"], required_document_types: [], security_kinds: ["GUARANTEE"] }] };
    if (pathname.endsWith("/assessment-input")) response = { assessment_input: {} };
    if (pathname === path + "/partner-collection") response = { items: [] };
    if (pathname === path) {
      if (route.request().method() === "PATCH") {
        if (route.request().postDataJSON().credit_request) saves++;
        app.version++;
      }
      response = app;
    }
    await route.fulfill({ json: response });
  });
  await page.goto("/cabinet/applications/draft");
  await page.getByRole("button", { name: /Добавить.*Поручительство/ }).click();
  await page.getByLabel("Обеспечивающая сторона").fill("Поручитель");
  const inn = page.getByLabel("ИНН, при наличии");
  await inn.fill("1234");
  const description = page.getByLabel("Описание обеспечения");
  await description.fill("😀".repeat(1000) + "а");
  await expect(inn).toHaveAttribute("aria-invalid", "true");
  await expect(description).toHaveValue("😀".repeat(1000));
  await page.clock.runFor(1000);
  expect(saves).toBe(0);
  await inn.fill("1234567890123");
  await expect(inn).toHaveValue("1234");
  await inn.fill("1234567890");
  await page.clock.runFor(1000);
  await expect.poll(() => saves).toBe(1);
});
