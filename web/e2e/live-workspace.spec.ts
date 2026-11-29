import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";

const cases = JSON.parse(readFileSync(new URL("../../pkg/requirements/testdata/cases.json", import.meta.url), "utf8")).cases;
const { profile } = cases.find((value: { scenario_id: string }) => value.scenario_id === "regime_changed");

async function session(page: Page, role: "AGENT" | "CLIENT" | "ANALYST") {
  await page.route("**/api/auth/refresh", (route) => route.fulfill({ json: { access_token: "test" } }));
  await page.route("**/api/auth/me", (route) => route.fulfill({ json: {
    id: "test", email: "test@example.test", full_name: "Тест", role, can_submit: true,
    ...(role === "CLIENT" && { organization: { id: "org", name: profile.name, inn: profile.inn } }),
  } }));
}
test("client and agent share the scenario catalog and selection opens the assigned agent case", async ({ page }) => {
  const companies: { number: number; inn: string; title: string; email: string }[] =
    JSON.parse(readFileSync(new URL("../../pkg/demodata/companies.json", import.meta.url), "utf8"));
  await page.route("**/api/auth/refresh", route => route.fulfill({ status: 401, json: {} }));
  await page.route("**/api/auth/login", route => route.fulfill({ json: { access_token: "test" } }));
  await page.route("**/api/auth/me", route => route.fulfill({ json: {
    id: "agent", email: "agent@smart-credit.test", full_name: "Агент", role: "AGENT", can_submit: false,
  } }));
  await page.route("**/api/agent/partner**", route => route.fulfill({ status: 404, json: {} }));
  await page.goto("/login");
  const catalog = page.getByRole("region", { name: "Попробовать сценарий" });
  const roles = catalog.getByRole("group", { name: "Роль в сценарии" });
  for (const role of ["Клиент", "Агент"]) {
    await roles.getByRole("button", { name: role, exact: true }).click();
    await expect(catalog.locator("li strong")).toHaveText([...companies.map(company => company.title), ...(role === "Агент" ? ["Результат оценки банка"] : [])]);
    for (const company of companies) {
      await catalog.getByRole("button", { name: company.title, exact: false }).click();
      await expect(page.getByLabel("Электронная почта")).toHaveValue(role === "Клиент" ? company.email : "agent@smart-credit.test");
    }
  }
  await page.locator("#password").fill("test");
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  const last = companies[companies.length - 1];
  await expect(page).toHaveURL(new RegExp("/agent/portfolio/00000000-0000-4000-8000-" + String(last.number).padStart(12, "0") + "$"));
});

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
test("old agent bookmarks open the agency portfolio", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/partner-cases?*", route => route.fulfill({ json: { items: [] } }));
  const assignmentRequests: string[] = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname.startsWith("/api/agent/assignments")) assignmentRequests.push(request.url());
  });
  for (const path of ["/", "/agent", "/agent/coins", "/agent/assignments?status=ACTIVE", `/agent/assignments/${assistanceId}/workspace`]) {
    await page.goto(path);
    await expect(page).toHaveURL(/\/agent\/portfolio$/);
    await expect(page.getByRole("heading", { name: "Дела агентства" })).toBeVisible();
    await expect(page.getByRole("navigation").getByRole("link", { name: "Дела агентства" })).toHaveAttribute("aria-current", "page");
    await expect(page.getByRole("link", { name: /сопровожден/i })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Новое дело" })).toBeVisible();
  }
  expect(assignmentRequests).toEqual([]);
});

test("portfolio status survives pagination and reload and resets to all cases", async ({ page }) => {
  await session(page, "AGENT");
  await page.route("**/api/agent/partner-cases?*", route => {
    const query = new URL(route.request().url()).searchParams;
    const status = query.get("status");
    const older = query.has("cursor");
    const items = status === "CLOSED" ? [] : [{
      id: "case", company_name: older ? "Вторая компания" : status ? "Первая компания" : "Все компании",
      status: status ?? "AVAILABLE", updated_at: "2026-11-29T10:00:00Z",
    }];
    return route.fulfill({ json: { items, next_cursor: status === "LINKED" && !older ? "next" : undefined } });
  });
  await page.goto("/agent/portfolio");
  const filter = page.getByRole("combobox", { name: "Статус" });
  await expect(filter.locator("option")).toHaveCount(7);
  await filter.selectOption("LINKED");
  await expect(page.getByRole("link", { name: "Первая компания" })).toBeVisible();
  await page.getByRole("button", { name: "Следующая страница" }).click();
  await expect(page.getByRole("link", { name: "Вторая компания" })).toBeVisible();
  await page.reload();
  await expect(filter).toHaveValue("LINKED");
  await expect(page.getByRole("link", { name: "Вторая компания" })).toBeVisible();
  await filter.selectOption("CLOSED");
  await expect(page).toHaveURL(/portfolio\?status=CLOSED$/);
  await expect(page.getByRole("heading", { name: "Дел с таким статусом нет" })).toBeVisible();
  await page.getByRole("button", { name: "Сбросить фильтры" }).click();
  await expect(filter).toHaveValue("");
  await expect(page.getByRole("link", { name: "Все компании" })).toBeVisible();
  await page.goBack();
  await expect(filter).toHaveValue("CLOSED");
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

test("the linked agent case spaces bank actions and shows the client signing link", async ({ page, baseURL }) => {
  await session(page, "AGENT");
  const item = {
    id: "case", company_name: profile.name, status: "LINKED", assigned_agent_id: "test",
    updated_at: "2026-01-10T12:00:00Z", link: { application_id: applicationId, assignment_id: assistanceId },
  };
  const path = "**/api/agent/partner-cases/case";
  const documents = `/cabinet/applications/${applicationId}#documents`;
  await page.route("**/api/agent/partner-cases?*", route => route.fulfill({ json: { items: [item] } }));
  await page.route("**/api/agent/partner", route => route.fulfill({ json: { membership: { agent_id: "test", active: true } } }));
  await page.route(path, route => route.fulfill({ json: item }));
  let status = "DRAFT";
  await page.route(path + "/application", route => route.fulfill({ json: {
    application_id: applicationId, status, documents_url: "/client-access#legacy-link", ...(status === "OFFER_AVAILABLE" && {
      offer: { amount: { currency: "RUB", amount_kopecks: 100000000 }, term_months: 12, rate_bps: 1450 },
    }),
  } }));
  await page.route(path + "/collection", route => route.fulfill({ json: { bank_status: "COMPLETE", tasks: [] } }));
  await page.route(path + "/counteroffer-review", route => route.fulfill({ status: 404, json: {} }));
  await page.goto("/agent/portfolio");
  await page.getByRole("link", { name: profile.name }).click();
  const application = page.locator("section").filter({ has: page.getByRole("heading", { name: "Заявка в банке" }) });
  const answers = page.locator("section").filter({ has: page.getByRole("heading", { name: "Ответы банку" }) });
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    status = "DRAFT";
    await page.reload();
    const submit = application.getByRole("button", { name: "Отправить заявку в банк" });
    await expect(submit).toBeVisible();
    const title = await application.getByRole("heading").boundingBox();
    const statusLine = await application.locator("p").first().boundingBox();
    expect(statusLine!.y - title!.y - title!.height).toBeGreaterThanOrEqual(10);
    await expect(answers.getByRole("status")).toHaveText("Сбор завершён");
    const submitBox = await submit.boundingBox();
    expect(submitBox!.y - statusLine!.y - statusLine!.height).toBeGreaterThanOrEqual(10);
    status = "OFFER_AVAILABLE";
    await page.reload();
    const accept = application.getByRole("button", { name: "Принять предложение" });
    await expect(accept).toBeVisible();
    const first = await accept.boundingBox();
    const second = await application.getByRole("button", { name: "Отклонить предложение" }).boundingBox();
    const gap = width === 390 ? second!.y - first!.y - first!.height : second!.x - first!.x - first!.width;
    expect(gap).toBeGreaterThanOrEqual(8);
  }
  status = "FORMALIZING";
  await page.reload();
  const signingLink = page.getByRole("link", { name: new URL(documents, baseURL).href });
  await expect(signingLink).toHaveAttribute("href", new URL(documents, baseURL).href);
  await expect(signingLink).toHaveAttribute("target", "_blank");
  await page.goto(documents);
  await expect(page.getByRole("button", { name: "Войти как клиент" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Подписать договор" })).toHaveCount(0);
  await expect(page.getByRole("link", { name: /сопровожден/i })).toHaveCount(0);
});

test("agent draft updates borrower hints before saving without sending preview financials", async ({ page }) => {
  await session(page, "AGENT");
  const path = "**/api/agent/partner-cases/draft";
  const product = { id: "product", version: 1, name: "Кредит", min_amount: { amount_kopecks: 10000 } };
  const draft = { product_id: product.id, product_version: 1, fields: {term_months: 12} };
  await page.route("**/api/agent/partner", route => route.fulfill({ json: { membership: { agent_id: "test" } } }));
  await page.route(path, route => route.fulfill({ json: { id: "draft", status: "IN_PROGRESS", assigned_agent_id: "test" } }));
  await page.route("**/api/agent/partner-products", route => route.fulfill({ json: { items: [product] } }));
  await page.route(path + "/dossier", route => route.fulfill({ json: { draft, version: 1, documents: [] } }));
  await page.goto("/agent/portfolio/draft");
  await page.getByText("Заполнить известные условия заявки", { exact: true }).click();
  await page.getByLabel("Сумма, ₽", { exact: true }).fill("1000000");
  await page.getByText("Указать известные показатели для подсказок", { exact: true }).click();
  await page.getByLabel("Выручка за отчётный период, ₽").fill("1500000");
  await page.getByText("Подсказки по заявке", { exact: true }).click();
  const warning = page.getByText("Сумма — больше половины годовой выручки", { exact: true });
  await expect(warning).toBeVisible();
  await page.getByLabel("Сумма, ₽", { exact: true }).fill("600000");
  await expect(warning).toHaveCount(0);
  const request = page.waitForRequest(r => r.method() === "PUT" && r.url().endsWith("/dossier"));
  await page.getByRole("button", { name: "Сохранить условия заявки" }).click();
  expect((await request).postDataJSON().fields).toEqual({ amount: { currency: "RUB", amount_kopecks: 60000000 }, term_months: 12 });
});

test("the agent assessment scenario shows only current terms and clears them on access loss", async ({ page }) => {
  const caseId = "00000000-0000-4000-8000-000000000001";
  const path = "**/api/agent/partner-cases/" + caseId;
  await page.route("**/api/auth/refresh", route => route.fulfill({ status: 401, json: {} }));
  await page.route("**/api/auth/login", route => route.fulfill({ json: { access_token: "test" } }));
  await page.route("**/api/auth/me", route => route.fulfill({ json: {
    id: "agent", email: "agent@smart-credit.test", full_name: "Агент", role: "AGENT", can_submit: false,
  } }));
  await page.route("**/api/agent/partner", route => route.fulfill({ json: { membership: { agent_id: "agent", active: true } } }));
  await page.route(path, route => route.fulfill({ json: { id: caseId, status: "LINKED", company_name: "Пекарня",
    assigned_agent_id: "agent", link: { application_id: applicationId, assignment_id: assistanceId } } }));
  await page.route(path + "/collection", route => route.fulfill({ json: { bank_status: "COMPLETE", tasks: [] } }));
  await page.route(path + "/counteroffer-review", route => route.fulfill({ status: 404, json: {} }));
  const validUntil = new Date(Date.now() + 60_000).toISOString();
  await page.route("**/api/agent/partner-cases/*/application", route => route.fulfill({ status: 404, json: {} }));
  let ready = false;
  let freshness = "CURRENT", status = "UNDER_REVIEW", denied = false;
  await page.route(path + "/application", route => denied ? route.fulfill({ status: 403, json: {} }) : route.fulfill({ json: {
    status: ready ? status : "NEEDS_INFO",
    assessment_summary: { freshness, status: ready ? "READY_FOR_CONFIRMATION" : "NEEDS_INFO", valid_until: validUntil, options: ready ? [12, 18, 24].map(term => ({
      product_name: "Оборотный кредит", amount_kopecks: 100_000_000, term_months: term, rate_bps: 1800,
      payment_kopecks: 9_840_057, valid_until: validUntil,
    })) : [] },
  } }));
  await page.goto("/login");
  const catalog = page.getByRole("region", { name: "Попробовать сценарий" });
  await catalog.getByRole("button", { name: "Агент", exact: true }).click();
  await catalog.getByRole("button", { name: /Результат оценки банка/ }).click();
  await page.locator("#password").fill("test");
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  await expect(page.getByText(/пока нет заявки с действующими предварительными условиями/)).toBeVisible();
  await expect(page).toHaveURL(/\/login$/);
  ready = true;
  await page.getByRole("button", { name: "Повторить подготовку" }).click();
  await expect(page).toHaveURL(new RegExp(caseId + "#agent-assessment$"));
  const card = page.getByRole("region", { name: "Оценка банка" });
  await expect(card).toContainText("Банк рассчитал доступные условия");
  const options = card.getByRole("article");
  await expect(options).toHaveCount(3);
  await expect(options.first()).toContainText(/98\s?400,57/);
  await expect(card.getByText(/Предварительные условия до/)).toHaveCount(1);
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const boxes = await options.evaluateAll(cards => cards.map(c => c.getBoundingClientRect().toJSON()));
    expect(boxes.every(box => box.x >= 0 && box.right <= width)).toBe(true);
    if (width === 1440) expect(boxes[2].y).toBe(boxes[0].y);
    else expect(boxes[1].y).toBeGreaterThan(boxes[0].bottom);
  }
  freshness = "STALE";
  await expect(card).toContainText("Расчёт устарел");
  await expect(card).not.toContainText("Оборотный кредит");
  status = "TERMS_NEGOTIATION";
  await expect(card).toHaveCount(0);
  status = "UNDER_REVIEW"; freshness = "CURRENT";
  await expect(card).toContainText("Оборотный кредит");
  denied = true;
  await expect(card).toHaveCount(0);
});

test("the agent case progress follows the dossier and bank statuses", async ({ page }) => {
  await page.clock.install();
  await session(page, "AGENT");
  const path = "**/api/agent/partner-cases/case";
  const item = { id: "case", company_name: profile.name, version: 1 };
  let caseStatus = "AVAILABLE";
  let bankStatus = "NEEDS_INFO";
  const caseResponse = () => ({
    ...item, status: caseStatus, assigned_agent_id: caseStatus === "AVAILABLE" ? undefined : "test",
    link: caseStatus === "LINKED" ? { application_id: applicationId, assignment_id: assistanceId } : undefined,
  });
  await page.route("**/api/agent/partner", route => route.fulfill({ json: { membership: { agent_id: "test", active: true } } }));
  await page.route("**/api/agent/partner-products", route => route.fulfill({ json: { items: [] } }));
  await page.route(path, route => route.fulfill({ json: caseResponse() }));
  await page.route(path + "/claim", route => {
    caseStatus = "IN_PROGRESS";
    return route.fulfill({ json: caseResponse() });
  });
  await page.route(path + "/dossier", route => route.fulfill({ json: { draft: {}, version: 1 } }));
  await page.route(path + "/application", route => route.fulfill({ json: { status: bankStatus } }));
  await page.route(path + "/collection", route => route.fulfill({ json: { bank_status: "COMPLETE", tasks: [] } }));
  await page.route(path + "/counteroffer-review", route => route.fulfill({ status: 404, json: {} }));
  await page.goto("/agent/portfolio/case");
  const progress = page.getByRole("list", { name: "Этапы дела" });
  const current = progress.locator('[aria-current="step"] .station-label');
  await expect(progress.getByRole("listitem")).toHaveCount(7);
  await expect(current).toHaveText("Новое дело");
  await page.getByRole("button", { name: "Взять в работу" }).click();
  await expect(current).toHaveText("Подготовка заявки");

  caseStatus = "LINKED";
  await page.clock.fastForward(5000);
  await expect(current).toHaveText("Банк запросил данные");
  await expect(progress.locator(".station-done")).toHaveCount(3);
  await expect(progress).toHaveCSS("flex-direction", "row");
  await page.setViewportSize({ width: 320, height: 800 });
  await expect(progress).toHaveCSS("flex-direction", "column");
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);

  bankStatus = "REJECTED";
  await page.clock.fastForward(5000);
  await expect(current).toHaveText("Банк отказал");
  await expect(progress.locator(".station-skipped")).toHaveCount(2);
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

for (const role of ["AGENT", "ANALYST"] as const) {
  test(role + " collection separates the document, status and action at both widths", async ({ page }, testInfo) => {
    await session(page, role);
    const item = { kind: "DOCUMENT", requirement_id: "statement", document_type: "BANK_STATEMENT",
      period: { from: "2026-10-01", to: "2026-10-31" } };
    const task = { item, recipient: "ASSIGNED_AGENT", version: 1, status: "OPEN" };
    const bank = role === "ANALYST";
    const base = bank ? `**/api/backoffice/applications/${applicationId}/partner-collection` : "**/api/agent/partner-cases/case/collection";
    await page.route(base, route => route.fulfill({ json: { tasks: [task], bank_status: "COLLECTING",
      supplied_documents: [], request_from_client: [], collection_options: [item] } }));
    if (!bank) {
      await page.route("**/api/agent/partner", route => route.fulfill({ json: { membership: { agent_id: "test", active: true } } }));
      await page.route("**/api/agent/partner-cases/case", route => route.fulfill({ json: { id: "case", company_name: profile.name,
        status: "LINKED", assigned_agent_id: "test", link: { application_id: applicationId, assignment_id: assistanceId } } }));
      await page.route("**/api/agent/partner-cases/case/application", route => route.fulfill({ json: { status: "SUBMITTED" } }));
      await page.route("**/counteroffer-review", route => route.fulfill({ status: 404, json: {} }));
    }
    await page.goto(bank ? "/bank/intakes/" + applicationId : "/agent/portfolio/case");
    const card = page.locator("section").filter({ has: page.getByRole("heading", { name: bank ? "Папка заёмщика" : "Ответы банку", exact: true }) });
    const form = card.locator("form");
    const submit = form.getByRole("button", { name: bank ? "Запросить позицию" : "Отправить банку" });
    const control = bank ? form.getByRole("combobox") : form.getByLabel("Файл PDF");
    if (!bank) {
      await expect(submit).toBeDisabled();
      await control.setInputFiles({ name: "Выписка-по-расчётному-счёту-за-октябрь.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-test") });
      await expect(form.getByText("Заменить файл")).toBeVisible();
    }
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 960 });
      await expect(submit).toBeEnabled();
      const selection = (await (bank ? control : form.locator(".file-picker")).boundingBox())!;
      expect((await submit.boundingBox())!.y - selection.y - selection.height).toBeGreaterThanOrEqual(10);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      await card.screenshot({ path: testInfo.outputPath(`collection-${role}-${width}.png`) });
    }
    const suffix = bank ? "/requests" : "/statement/answer";
    await page.route(base + suffix, route => {
      if (bank) expect(route.request().postDataJSON()).toEqual(item);
      else expect(route.request().postDataBuffer()?.toString()).toContain("%PDF-test");
      task.status = "ANSWERED";
      return route.fulfill({ status: 204 });
    });
    await submit.click();
    await expect(card.getByText("Ответ получен", { exact: true })).toBeVisible();
  });
}

test("agent submission explains missing authority for this case and permits a retry", async ({ page }) => {
  await session(page, "AGENT");
  const base = "**/api/agent/partner-cases/case";
  const record = { id: "case", company_name: profile.name, assigned_agent_id: "test", status: "IN_PROGRESS" };
  const message = "Для этого дела нет действующего подтверждения полномочий агентства.";
  await page.route("**/api/agent/partner", route => route.fulfill({ json: { membership: { agent_id: "test", active: true } } }));
  await page.route(base, route => route.fulfill({ json: record }));
  await page.route(base + "/dossier", route => route.fulfill({ json: { version: 3, draft: { product_id: "product", product_version: 1 }, documents: [] } }));
  await page.route("**/api/agent/partner-products", route => route.fulfill({ json: { items: [] } }));
  let authorized = false;
  await page.route(base + "/submit", route => {
    if (!authorized) return route.fulfill({ status: 403, json: { status: 403, title: "DOCUMENTED_AUTHORITY_REQUIRED", code: "DOCUMENTED_AUTHORITY_REQUIRED" } });
    record.status = "LINKING";
    return route.fulfill({ status: 202, json: {} });
  });
  await page.goto("/agent/portfolio/case");
  const send = page.getByRole("button", { name: "Отправить заявку в банк" });
  await send.click();
  await expect(page.getByRole("alert")).toContainText(message, { timeout: 3000 });
  await expect(page.getByRole("alert")).toContainText("аналитика");
  authorized = true;
  await send.click();
  await expect(send).toHaveCount(0);
  await expect(page.getByText(message, { exact: false })).toHaveCount(0);
});
