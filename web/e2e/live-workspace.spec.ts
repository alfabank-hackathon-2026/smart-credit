import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";

const cases = JSON.parse(readFileSync(new URL("../../pkg/requirements/testdata/cases.json", import.meta.url), "utf8")).cases;
const { profile } = cases.find((value: { scenario_id: string }) => value.scenario_id === "regime_changed");

async function session(page: Page, role: "AGENT" | "CLIENT") {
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
  for (const path of ["/", "/agent", "/agent/assignments?status=ACTIVE", `/agent/assignments/${assistanceId}/workspace`]) {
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
    status, documents_url: documents, ...(status === "OFFER_AVAILABLE" && {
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
    for (const card of [application, answers]) {
      const title = await card.getByRole("heading").boundingBox();
      const line = await card.locator("p").first().boundingBox();
      expect(line!.y - title!.y - title!.height).toBeGreaterThanOrEqual(10);
    }
    const statusLine = await application.locator("p").first().boundingBox();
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
  await expect(page.getByLabel("Ссылка клиенту на документы")).toHaveValue(new URL(documents, baseURL).href);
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
  let freshness = "CURRENT", status = "UNDER_REVIEW", denied = false;
  await page.route(path + "/application", route => denied ? route.fulfill({ status: 403, json: {} }) : route.fulfill({ json: {
    status, assessment_summary: { freshness, status: "READY_FOR_CONFIRMATION", valid_until: validUntil, options: [{
      product_name: "Оборотный кредит", amount_kopecks: 100_000_000, term_months: 12, rate_bps: 1800,
      payment_kopecks: 9_840_057, valid_until: validUntil,
    }] },
  } }));
  await page.goto("/login");
  const catalog = page.getByRole("region", { name: "Попробовать сценарий" });
  await catalog.getByRole("button", { name: "Агент", exact: true }).click();
  await catalog.getByRole("button", { name: /Результат оценки банка/ }).click();
  await page.locator("#password").fill("test");
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  await expect(page).toHaveURL(new RegExp(caseId + "#agent-assessment$"));
  const card = page.getByRole("region", { name: "Оценка банка" });
  await expect(card).toContainText("Банк рассчитал доступные условия");
  await expect(card).toContainText(/98\s?400,57/);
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
