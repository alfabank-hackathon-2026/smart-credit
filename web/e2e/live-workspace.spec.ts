import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";

const cases = JSON.parse(readFileSync(new URL("../../pkg/requirements/testdata/cases.json", import.meta.url), "utf8")).cases;
const { profile, product, form } = cases.find((value: { scenario_id: string }) => value.scenario_id === "regime_changed");

async function session(page: Page, role: "AGENT" | "CLIENT") {
  await page.route("**/api/auth/refresh", (route) => route.fulfill({ json: { access_token: "test" } }));
  await page.route("**/api/auth/me", (route) => route.fulfill({ json: {
    id: "test", email: "test@example.test", full_name: "Тест", role, can_submit: true,
    ...(role === "CLIENT" && { organization: { id: "org", name: profile.name, inn: profile.inn } }),
  } }));
}
test("editing a company name preserves every tax period in the submitted profile", async ({ page }) => {
  await session(page, "CLIENT");
  await page.route("**/api/client/company", (route) => route.fulfill({ json: { profile, version: 1 } }));
  await page.goto("/cabinet/company");
  await page.locator("#name").fill("ИП Новое имя");
  const saved = page.waitForRequest((r) => r.method() === "PUT" && r.url().endsWith("/api/client/company"));
  await page.getByRole("button", { name: "Сохранить", exact: true }).click();
  expect((await saved).postDataJSON().tax_periods).toEqual(profile.tax_periods);
});

const assistanceId = "00000000-0000-4000-8000-000000000001";
const applicationId = "00000000-0000-4000-8000-000000000002";
const completed = {
  assistance_id: assistanceId, request_version: 1, lifecycle: "CLOSED", scope: { application_id: applicationId },
  created_at: "2026-01-10T12:00:00Z",
};

test("old agent bookmarks open the agency portfolio", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/partner-cases?*", route => route.fulfill({ json: { items: [] } }));
  for (const path of ["/", "/agent"]) {
    await page.goto(path);
    await expect(page).toHaveURL(/\/agent\/portfolio$/);
    await expect(page.getByRole("heading", { name: "Дела агентства" })).toBeVisible();
    await expect(page.getByRole("navigation").getByRole("link", { name: "Дела агентства" })).toHaveAttribute("aria-current", "page");
    await expect(page.getByRole("navigation").getByRole("link", { name: "Сопровождения", exact: true })).toHaveAttribute("href", "/agent/assignments");
  }
});

test("retired client assistance links open applications without contacting the assistance service", async ({ page }) => {
  await session(page, "CLIENT");
  await page.route("**/api/client/applications?*", route => route.fulfill({ json: { items: [] } }));
  const requests: string[] = [];
  page.on("request", request => {
    if (/\/api\/client\/(assistances|assistance-requests|needs)\b/.test(request.url())) requests.push(request.url());
  });
  for (const query of ["", "?new=1", `?draft=${applicationId}`, `?id=${assistanceId}`]) {
    await page.goto("/cabinet/assistance" + query);
    await expect(page).toHaveURL(/\/cabinet$/);
    await expect(page.getByRole("heading", { name: "Мои заявки", exact: true })).toBeVisible();
    await expect(page.getByRole("link", { name: "Помощь агента" })).toHaveCount(0);
  }
  expect(requests).toEqual([]);
});

test("an agent sees the server balance, award reasons and older entries even with no current assignments", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/coins?*", (route) => {
    const older = new URL(route.request().url()).searchParams.has("cursor");
    const common = { assistance_id: assistanceId, application_id: applicationId, rule_version: 1, occurred_at: "2026-01-10T12:00:00Z" };
    return route.fulfill({ json: {
      balance: 100,
      items: [older
        ? { ...common, id: "a", stage: "SUBMISSION", reason: "PREPARED_APPLICATION_SUBMITTED", amount: 60 }
        : { ...common, id: "b", stage: "TERMINAL", reason: "APPLICATION_REJECTED", amount: 40 }],
      next_cursor: older ? undefined : "older",
    } });
  });
  await page.goto("/agent/coins");
  await expect(page.getByRole("banner").getByRole("link", { name: "Кошелёк · ₽" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Монеты прежней программы", exact: true })).toBeVisible();
  await expect(page.getByText(/Они не переводятся в рубли/)).toBeVisible();
  const coins = page.getByRole("button", { name: /^Исторические монеты/ });
  const history = page.getByRole("dialog", { name: "Исторические начисления монет" });
  await expect(coins).toHaveText("100");
  await expect(history).toBeHidden();
  await coins.press("Enter");
  await expect(history.getByText("Банк отказал по заявке")).toBeVisible();
  await expect(history.getByText("+40", { exact: true })).toBeVisible();
  await history.getByRole("button", { name: "Ещё начисления" }).click();
  await expect(history.getByText("Подготовленная заявка отправлена в банк")).toBeVisible();
  await expect(history.getByText("+60", { exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(history).toBeHidden();
  await expect(coins).toBeFocused();
  await expect(coins).toHaveText("100");
});

test("the ledger distinguishes a temporary error from an empty balance", async ({ page }) => {
  await session(page, "AGENT");
  let recovered = false;
  await page.route("**/api/agent/coins?*", (route) => recovered
    ? route.fulfill({ json: { items: [], balance: 0 } })
    : route.fulfill({ status: 503, json: {} }));
  await page.goto("/agent/coins");
  const coins = page.getByRole("button", { name: /^Исторические монеты/ });
  const history = page.getByRole("dialog", { name: "Исторические начисления монет" });
  await coins.click();
  await expect(history.getByRole("alert")).toBeVisible();
  await expect(history.getByText("Начислений пока нет.")).toHaveCount(0);
  recovered = true;
  await history.getByRole("button", { name: "Повторить" }).click();
  await expect(history.getByText("Начислений пока нет.")).toBeVisible();
  await history.getByRole("button", { name: "Закрыть" }).click();
  await expect(coins).toHaveText("0");
});

test("an assigned agent can save changed draft fields without submitting and return a package for revision", async ({ page }, testInfo) => {
  await session(page, "AGENT");
  const item = { ...completed, lifecycle: "OPEN", assignment: { status: "ACTIVE" } };
  const application = { id: applicationId, version: 3, stage_label: "Черновик", status: "DRAFT", product_id: product.id, company: profile, draft_fields: form, documents: [] };
  const patch = { ...form, amount: { ...form.amount, amount_kopecks: form.amount.amount_kopecks + 12500000 }, company: profile };
  const change = {
    id: "package", version: 1, status: "AWAITING_CLIENT", created_at: item.created_at, input: { context: "SUBMISSION", patch },
    before: application, documents: [],
  };
  const url = `**/api/agent/assignments/${assistanceId}`;
  await page.route(url + "/workspace/application", route => route.fulfill({ json: {
    application_id: applicationId, version: 3, status: "DRAFT", documents_url: `/cabinet/applications/${applicationId}#documents`,
  } }));
  await page.route(url + "/workspace/collection", route => route.fulfill({ json: { bank_status: "COMPLETE", tasks: [] } }));
  await page.route(url + "/workspace", route => route.fulfill({ json: {
    assistance: item, application, change_set: change, profile, need: { need_version: 1 },
    products: [product], prepared_documents: [],
  } }));
  const actions: string[] = [];
  await page.route(url + "/workspace/package-review", route => {
    actions.push(route.request().postDataJSON().action);
    return route.fulfill({ json: {} });
  });

  await page.goto(`/agent/assignments/${assistanceId}/workspace`);
  const review = page.getByRole("heading", { name: "Что предложил агент" }).locator("../..");
  const table = review.getByRole("table", { name: "Изменения в заявке" });
  await expect(table.getByRole("row")).toHaveCount(2);
  await expect(table.getByRole("rowheader")).toHaveText("Сумма кредита");
  await expect(table.getByRole("cell")).toHaveText(["1 000 000 ₽", "1 125 000 ₽"]);
  for (const width of [375, 768, 1440]) {
    await page.setViewportSize({ width, height: 850 });
    await expect(review.getByRole("button", { name: "Сохранить без отправки" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    if (width !== 768) await review.screenshot({ path: testInfo.outputPath(`agent-package-${width}.png`) });
  }
  await review.getByRole("button", { name: "Сохранить без отправки" }).click();
  await expect.poll(() => actions).toEqual(["APPLY"]);
  await expect(review.getByRole("textbox")).toHaveCount(0);
  await review.getByRole("button", { name: "Вернуть на доработку" }).click();
  await expect(review.getByRole("textbox")).toBeFocused();
  await review.getByRole("textbox").fill("Проверьте сумму");
  await review.getByRole("button", { name: "Отправить на доработку" }).click();
  await expect.poll(() => actions).toEqual(["APPLY", "REJECT"]);
});

test("an assigned agent explicitly transfers the draft when confirming a newer product version", async ({ page }) => {
  await session(page, "AGENT");
  const item = { ...completed, lifecycle: "OPEN", assignment: { status: "ACTIVE" } };
  const url = `**/api/agent/assignments/${assistanceId}`;
  await page.route(url + "/workspace/application", route => route.fulfill({ json: {
    application_id: applicationId, version: 3, status: "DRAFT", documents_url: `/cabinet/applications/${applicationId}#documents`,
  } }));
  await page.route(url + "/workspace/collection", route => route.fulfill({ json: { bank_status: "COMPLETE", tasks: [] } }));
  await page.route(url + "/workspace", route => route.fulfill({ json: {
    assistance: item, profile, need: { need_version: 2 }, prepared_documents: [], products: [product],
    application: { id: applicationId, version: 3, product_id: product.id, product_version: product.version - 1, status: "DRAFT", documents: [], company: profile, draft_fields: form },
    recommendation: { id: "recommendation", version: 1, status: "AWAITING_CLIENT", created_at: completed.created_at, input: {
      kind: "PRODUCTS", reason: "Подходит для закупки", selected_product_id: product.id, options: [{ product_id: product.id, product_version: product.version }],
    } },
  } }));
  await page.route(url + "/workspace/recommendation-review", route => route.fulfill({ json: {} }));
  await page.goto(`/agent/assignments/${assistanceId}/workspace`);
  const confirm = page.getByRole("button", { name: "Подтвердить выбор продукта" });
  await expect(confirm).toBeDisabled();
  await page.getByLabel(/Создать новый черновик и перенести сопровождение/).check();
  const request = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/recommendation-review"));
  await confirm.click();
  expect((await request).postDataJSON()).toMatchObject({ product_id: product.id, recommendation_version: 1, need_version: 2, move_assistance: true });
});

test("a client can still open a dossier using the invitation sent by an agent", async ({ page }) => {
  await session(page, "CLIENT");
  const review = {
    company_name: profile.name, inn: profile.inn, partner_name: "Агентство", originator_name: "Агент",
    invitation: { id: assistanceId, status: "PENDING", dossier_version: 1 },
    dossier: { draft: {}, documents: [] },
  };
  await page.route("**/api/client/partner-invitations/resolve", route => {
    expect(route.request().postDataJSON()).toEqual({ invitation_token: "invitation-from-agent" });
    return route.fulfill({ json: review });
  });
  await page.route(`**/api/client/partner-invitations/${assistanceId}`, route => route.fulfill({ json: review }));
  await page.goto("/cabinet/partner-invitation#invitation-from-agent");
  await page.getByRole("button", { name: "Проверить приглашение" }).click();
  await expect(page).toHaveURL(new RegExp(`/cabinet/partner-invitation/${assistanceId}$`));
  await expect(page.getByRole("heading", { name: `Папка для ${profile.name}` })).toBeVisible();
  await expect(page.getByText(/Заявку готовит и отправляет уполномоченный агент/)).toBeVisible();
});

test("an old workspace link lets the assigned agent choose a product without a client review", async ({ page }) => {
  await session(page, "AGENT");
  const other = { ...product, id: product.id + "_alternative", name: "Альтернативный продукт" };
  const url = `**/api/agent/assignments/${assistanceId}/workspace`;
  await page.route(url, route => route.fulfill({ json: {
    assistance: { ...completed, lifecycle: "OPEN" }, profile, need: { need_version: 2 },
    products: [product, other], prepared_documents: [], document_requests: [],
    recommendation: { id: "recommendation", version: 1, status: "AWAITING_CLIENT", created_at: completed.created_at, input: {
      kind: "PRODUCTS", reason: "Подходит для закупки", selected_product_id: product.id,
      options: [{ product_id: product.id, product_version: product.version }, { product_id: other.id, product_version: other.version }],
    } },
  } }));
  await page.route(url + "/recommendation-review", route => route.fulfill({ json: {} }));
  await page.goto(`/agent/assignments/${assistanceId}/workspace`);
  await expect(page).toHaveURL(new RegExp(`/agent/assignments/${assistanceId}/workspace$`));
  await page.getByRole("radio", { name: "Выбрать Альтернативный продукт" }).check();
  const request = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/recommendation-review"));
  await page.getByRole("button", { name: "Подтвердить выбор продукта" }).click();
  expect((await request).postDataJSON()).toMatchObject({ product_id: other.id, recommendation_version: 1, need_version: 2 });
});


test("an agent can prepare visible draft fields while a private explanation remains omitted", async ({ page }) => {
  await session(page, "AGENT");
  const url = `**/api/agent/assignments/${assistanceId}/workspace`;
  await page.route(url, route => route.fulfill({ json: {
    assistance: { ...completed, lifecycle: "OPEN" }, profile, need: { need_version: 2 },
    application: { id: applicationId, version: 3, product_id: product.id, status: "DRAFT", documents: [], company: profile,
      draft_fields: { amount: form.amount, term_months: form.term_months, purpose: "OTHER" } },
    products: [product], prepared_documents: [], document_requests: [],
  } }));
  await page.route(url + "/application", route => route.fulfill({ json: {
    application_id: applicationId, version: 3, status: "DRAFT", documents_url: `/cabinet/applications/${applicationId}#documents`,
  } }));
  await page.route(url + "/collection", route => route.fulfill({ json: { bank_status: "COMPLETE", tasks: [] } }));
  await page.route(url + "/packages", route => route.fulfill({ json: {} }));
  await page.goto(`/agent/assignments/${assistanceId}/workspace`);
  const save = page.getByRole("button", { name: "Сохранить подготовленный пакет" });
  await expect(save).toBeEnabled();
  const request = page.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/packages"));
  await save.click();
  const input = (await request).postDataJSON();
  expect(input.patch.amount).toEqual(form.amount);
  expect(input.patch.purpose).toEqual("OTHER");
  expect(input.patch).not.toHaveProperty("purpose_description");
});
