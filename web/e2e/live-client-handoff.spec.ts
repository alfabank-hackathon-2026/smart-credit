import { expect, test, type BrowserContext } from "@playwright/test";
import { readFileSync } from "node:fs";

const secret = "handoff_secret_" + "a".repeat(43);
const fixture = (name: string) => JSON.parse(readFileSync(new URL(`../../seed/profile-requirements/${name}.json`, import.meta.url), "utf8"));
const product = fixture("product-v2");
const app = fixture("application-needs-info");
app.status = "FORMALIZING";
app.stage_label = "Оформление";
app.allowed_actions = ["SIGN"];
delete app.info_request;
app.offer = { id: "40000000-0000-4000-8000-000000000021", kind: "OFFER", product_id: app.product_id,
  product_version: 1, product_name: product.name, amount: app.form.amount, term_months: 12,
  rate_bps: 1800, expires_at: "2030-12-01T00:00:00Z", explanation: "Условия согласованы агентом" };
const target = `/cabinet/applications/${app.id}#documents`;
const agent = { id: "agent", full_name: "Тестовый агент", email: "agent@example.test", role: "AGENT", can_submit: false };
const client = { id: "client", full_name: "Директор клиента", email: "client@example.test", role: "CLIENT", can_submit: true,
  organization: { id: "client-org", name: app.company.name, inn: app.company.inn } };

async function serve(context: BrowserContext, status = 200, redirect = target) {
  let principal = "agent";
  let exchanges = 0;
  let applicationReads = 0;
  const writes: string[] = [];
  await context.route(url => url.pathname.startsWith("/api/"), async route => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    if (path === "/api/auth/client-handoff") {
      exchanges++;
      expect(request.postDataJSON()).toEqual({ token: secret });
      expect(request.headers().authorization).toBeUndefined();
      if (status !== 200) return route.fulfill({ status, json: { status, title: "Invalid link" } });
      principal = "client";
      return route.fulfill({ json: { access_token: "client-token", token_type: "Bearer", expires_in: 900, redirect_path: redirect } });
    }
    if (path === "/api/auth/refresh") return route.fulfill({ json: { access_token: principal + "-token", token_type: "Bearer", expires_in: 900 } });
    if (path === "/api/auth/me") {
      expect(request.headers().authorization).toBe("Bearer " + principal + "-token");
      return route.fulfill({ json: principal === "client" ? client : agent });
    }
    if (request.method() !== "GET") writes.push(path);
    if (path === `/api/client/applications/${app.id}`) {
      applicationReads++;
      expect(request.headers().authorization).toBe("Bearer client-token");
      return route.fulfill({ json: app });
    }
    if (path === "/api/client/products") return route.fulfill({ json: { items: [product] } });
    if (path.endsWith("/assessment")) return route.fulfill({ json: { freshness: "PENDING", assessment: null } });
    if (path.endsWith("/partner-collection")) return route.fulfill({ status: 404, json: { status: 404 } });
    return route.fulfill({ json: { items: [] } });
  });
  return { exchanges: () => exchanges, applicationReads: () => applicationReads, writes };
}

for (const newTab of [false, true]) {
  test(`a copied client link switches the agent session in ${newTab ? "a new" : "the same"} tab and survives reload`, async ({ page, context }) => {
    const requests = await serve(context);
    await page.goto("/agent/portfolio");
    await expect(page.getByRole("heading", { name: "Дела агентства" })).toBeVisible();
    const director = newTab ? await context.newPage() : page;
    await director.goto("/client-access#" + secret);
    await expect(director).toHaveURL(new RegExp(target + "$"));
    await expect(director.getByRole("banner")).toContainText(client.full_name);
    await expect(director.locator("#documents").getByRole("heading", { name: "Подписание договора" })).toBeVisible();
    await expect(director.getByRole("button", { name: "Подписать договор", exact: true })).toBeDisabled();
    expect(requests.exchanges()).toBe(1);
    expect(requests.writes).toEqual([]);
    await director.reload();
    await expect(director).toHaveURL(new RegExp(target + "$"));
    await expect(director.locator("#documents")).toBeVisible();
    expect(requests.exchanges()).toBe(1);
    await director.goto("/client-access#" + secret);
    await expect(director).toHaveURL(new RegExp(target + "$"));
    expect(requests.exchanges()).toBe(2);
    expect(requests.writes).toEqual([]);
    if (newTab) {
      await expect(page).toHaveURL(/\/cabinet$/);
      await expect(page.getByRole("banner")).toContainText(client.full_name);
    }
  });
}

for (const status of [401, 403, 404, 410]) {
  test(`invalid client link (${status}) shows an error without falling back to agent`, async ({ page, context }) => {
    const requests = await serve(context, status);
    await page.goto("/client-access#" + secret);
    await expect(page.getByRole("alert")).toContainText("Ссылка недействительна");
    await expect(page).toHaveURL(/\/client-access#/);
    await expect(page.getByRole("heading", { name: "Дела агентства" })).toHaveCount(0);
    expect(requests.exchanges()).toBe(1);
    expect(requests.applicationReads()).toBe(0);
    expect(requests.writes).toEqual([]);
  });
}

test("a client link refuses a redirect to another site", async ({ page, context }) => {
  const requests = await serve(context, 200, "https://outside.example/cabinet/applications/" + app.id + "#documents");
  await page.goto("/client-access#" + secret);
  await expect(page.getByRole("alert")).toContainText("Не удалось открыть кабинет клиента");
  await expect(page).toHaveURL(/\/client-access#/);
  expect(requests.applicationReads()).toBe(0);
});
