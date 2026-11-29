import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
const companies = JSON.parse(readFileSync(new URL("../../pkg/demodata/companies.json", import.meta.url), "utf8"));

const fixture = (name: string) => JSON.parse(readFileSync(new URL(`../../seed/profile-requirements/${name}.json`, import.meta.url), "utf8"));

async function ordinaryCabinet(page: Page, options: { lostCreate?: boolean; lostUpload?: boolean; wrongOwner?: boolean; ip?: boolean; companyIndex?: number } = {}) {
  const company = companies[options.companyIndex ?? (options.ip ? 1 : 0)];
  const profile = { ...fixture("company-llc-usn"), inn: company.inn, name: company.name };
  const user = { id: "borrower", full_name: "Клиент", email: company.email, role: "CLIENT", can_submit: true,
    organization: { id: "company", inn: options.wrongOwner ? "1111111117" : company.inn, name: company.name } };
  const product = { ...fixture("product-v2"), code: "SME_CASHFLOW_V2" };
  const base = "/api/client/applications/20000000-0000-4000-8000-000000000021";
  const draft = { ...fixture("application-needs-info"), company: profile, status: "DRAFT", stage_label: "Черновик",
    allowed_actions: ["EDIT_DRAFT", "DELETE_DRAFT", "UPLOAD_DOCUMENT", "SUBMIT"], info_request: undefined,
    version: 1, requirements_plan: { policy_version: "sme-profile-v1", reference_date: "2026-11-29", can_submit: true,
      route: "STANDARD", reason_codes: [], items: [
        { id: "cash_flow", code: "CASH_FLOW", label: "Выписка", reason: "Поток", kind: "DOCUMENT", required_at: "ASSESSMENT",
          accepted_document_types: ["BANK_STATEMENT"], period: { from: "2025-11-01", to: "2026-10-31" }, status: "MISSING", document_ids: [] },
        ...(options.ip ? [{ id: "patent", code: "PATENT_RIGHT", label: "Патент", reason: "Режим", kind: "DOCUMENT", required_at: "ASSESSMENT",
          accepted_document_types: ["PATENT"], period: { from: "2026-11-29", to: "2026-11-29" }, status: "MISSING", document_ids: [] }] : []),
      ] } };
  const writes: { path: string; method: string; body?: any; key?: string; file?: string }[] = [];
  let authenticated = false;
  let createLost = false;
  let uploadLost = false;
  let assessment = { schema_version: 1, preferences: {} };
  await page.route(url => url.pathname.startsWith("/api/"), async route => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const method = request.method();
    if (path === "/api/auth/refresh") return route.fulfill({ status: authenticated ? 200 : 401, json: { access_token: "test" } });
    if (path === "/api/auth/login") { authenticated = true; return route.fulfill({ json: { access_token: "test" } }); }
    if (path === "/api/auth/me") return route.fulfill({ json: user });
    if (path === "/api/client/company") {
      if (method !== "GET") writes.push({ path, method });
      return route.fulfill({ json: { profile, version: 1 } });
    }
    if (path === "/api/client/products") return route.fulfill({ json: { items: [product], catalog_version: 1 } });
    if (path.endsWith("/assessment-input")) {
      if (method === "PUT") {
        assessment = request.postDataJSON();
        writes.push({ path, method, body: assessment });
        expect(request.headers()["if-match"]).toBe(`"${draft.version}"`);
        draft.version++;
      }
      return route.fulfill({ json: { assessment_input: assessment, version: draft.version } });
    }
    if (path === "/api/client/applications" && method === "POST") {
      writes.push({ path, method, body: request.postDataJSON(), key: request.headers()["idempotency-key"] });
      if (options.lostCreate && !createLost) { createLost = true; return route.abort(); }
      return route.fulfill({ status: 201, json: draft });
    }
    if (path === base) {
      if (method === "PATCH") {
        const body = request.postDataJSON();
        writes.push({ path, method, body });
        expect(request.headers()["if-match"]).toBe(`"${draft.version}"`);
        draft.company = body.company;
        draft.form = { amount: body.amount, term_months: body.term_months, purpose: body.purpose, purpose_description: body.purpose_description };
        draft.purpose_description = body.purpose_description;
        draft.version++;
      }
      return route.fulfill({ json: draft });
    }
    if (path === base + "/documents" && method === "POST") {
      const data = await new Request("http://test/upload", { method: "POST", headers: { "Content-Type": request.headers()["content-type"] }, body: request.postDataBuffer()! }).formData();
      const file = data.get("file") as File;
      const body = Object.fromEntries([...data.entries()].filter(([key]) => key !== "file"));
      writes.push({ path, method, body, key: request.headers()["idempotency-key"], file: await file.text() });
      if (options.lostUpload && !uploadLost) { uploadLost = true; return route.abort(); }
      const doc = { id: "d0000000-0000-4000-8000-000000000001", document_type: data.get("document_type"), file_name: file.name,
        uploaded_at: "2026-11-29T12:00:00Z", sha256: "0".repeat(64), is_mock: true };
      draft.documents.push(doc);
      draft.requirements_plan.items[0].status = "PROVIDED";
      draft.requirements_plan.items[0].document_ids.push(doc.id);
      draft.version++;
      return route.fulfill({ status: 201, json: doc });
    }
    if (method !== "GET") writes.push({ path, method });
    if (path.endsWith("/products/" + product.id)) return route.fulfill({ json: product });
    if (path.endsWith("/timeline")) return route.fulfill({ json: { items: [] } });
    return route.fulfill({ status: 404, json: {} });
  });
  await page.goto("/login");
  await page.getByRole("button", { name: new RegExp(company.title) }).click();
  await page.getByLabel("Пароль", { exact: true }).fill("test-password");
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  return { writes, draft, base };
}

test("scenario creates only a draft through cabinet APIs with financial inputs and attached documents", async ({ page }) => {
  const { writes, draft } = await ordinaryCabinet(page);
  await expect(page).toHaveURL(new RegExp("/cabinet/applications/" + draft.id + "$"));
  expect(writes.map(write => write.method)).toEqual(["POST", "PATCH", "POST", "PUT"]);
  expect(writes[1].body.company.inn).toBe("7707083893");
  expect(writes[1].body.amount.amount_kopecks).toBe(100000000);
  expect(writes[2].body).toMatchObject({ document_type: "BANK_STATEMENT", requirement_id: "cash_flow", coverage_from: "2025-11-01", coverage_to: "2026-10-31" });
  expect(writes[2].file).toContain("Конец периода: 2026-10-31");
  expect(writes[3].body.financials.months).toHaveLength(12);
  await expect(page.getByRole("button", { name: "Отправить заявку", exact: true })).toBeVisible();
  await expect(page.getByRole("navigation", { name: "Участники сценария" })).toHaveCount(0);
  await page.reload();
  await expect(page).toHaveURL(new RegExp("/cabinet/applications/" + draft.id + "$"));
  expect(writes).toHaveLength(4);
});

test("preparation retries reuse the draft creation and document upload keys", async ({ page }) => {
  const { writes, draft } = await ordinaryCabinet(page, { lostCreate: true, lostUpload: true });
  const retry = page.getByRole("button", { name: "Повторить подготовку" });
  await retry.click();
  await retry.click();
  await expect(page).toHaveURL(new RegExp("/cabinet/applications/" + draft.id + "$"));
  const creations = writes.filter(write => write.path === "/api/client/applications");
  expect(creations).toHaveLength(2);
  expect(creations[1].key).toBe(creations[0].key);
  const uploads = writes.filter(write => write.file);
  expect(uploads).toHaveLength(2);
  expect(uploads[1].key).toBe(uploads[0].key);
  expect(uploads[1].file).toBe(uploads[0].file);
});

test("preparation refuses to write under a different company identity", async ({ page }) => {
  const { writes } = await ordinaryCabinet(page, { wrongOwner: true });
  await expect(page.getByRole("alert")).toContainText("учётную запись выбранной учебной компании");
  expect(writes).toEqual([]);
});

test("document request scenario leaves the patent for normal bank validation", async ({ page }) => {
  const { writes, draft } = await ordinaryCabinet(page, { ip: true });
  await expect(page).toHaveURL(new RegExp("/cabinet/applications/" + draft.id + "$"));
  expect(writes.filter(write => write.file).map(write => write.body.document_type)).toEqual(["BANK_STATEMENT"]);
  expect(writes[1].body.company.legal_form).toBe("IP");
});

for (const companyIndex of [2, 3, 4, 5, 6, 7, 8]) {
  test(`prepares ${companies[companyIndex].email} as an ordinary editable application`, async ({ page }) => {
    const { writes, draft } = await ordinaryCabinet(page, { companyIndex });
    await expect(page).toHaveURL(new RegExp("/cabinet/applications/" + draft.id + "$"));
    expect(writes[1].body.company.inn).toBe(companies[companyIndex].inn);
    expect(writes[1].body.amount.amount_kopecks).toBe(companies[companyIndex].suggested_amount_kopecks);
    expect(writes[2].file).toContain(companies[companyIndex].name);
    expect(writes[3].body.financials.largest_customer_share_bps).toBe(companies[companyIndex].largest_customer_share_bps);
    expect(draft.status).toBe("DRAFT");
    await expect(page.getByRole("button", { name: "Отправить заявку", exact: true })).toBeVisible();
  });
}

test("scenario selection stays on sign-in and uses ordinary authentication", async ({ page }) => {
  const logins: unknown[] = [];
  await page.route("**/api/auth/refresh", route => route.fulfill({ status: 401, json: {} }));
  await page.route("**/api/auth/login", route => {
    logins.push(route.request().postDataJSON());
    return route.fulfill({ status: 401, json: {} });
  });
  await page.goto("/login");
  await page.getByRole("button", { name: /Подтверждение условий/ }).click();
  await expect(page).toHaveURL(/\/login$/);
  await expect(page.getByLabel("Электронная почта")).toHaveValue("client@smart-credit.test");
  await expect(page.getByLabel("Пароль", { exact: true })).toBeFocused();
  await page.getByLabel("Пароль", { exact: true }).fill("test-password");
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Неверная почта или пароль");
  expect(logins).toEqual([{ email: "client@smart-credit.test", password: "test-password" }]);
  await expect(page.locator('a[href^="/demo/"]')).toHaveCount(0);
});

test("old demo URLs cannot switch the application to a mock session", async ({ page }) => {
  let refreshes = 0;
  await page.route("**/api/auth/refresh", route => {
    refreshes++;
    return route.fulfill({ status: 401, json: {} });
  });
  await page.goto("/demo/apply/start");
  await expect(page).toHaveURL(/\/login$/);
  await expect(page.getByRole("button", { name: "Войти", exact: true })).toBeVisible();
  expect(refreshes).toBeGreaterThan(0);
  await expect(page.getByRole("navigation", { name: "Участники сценария" })).toHaveCount(0);
});
