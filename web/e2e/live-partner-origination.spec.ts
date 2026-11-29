import { expect, test, type Page } from "@playwright/test";
import companies from "../../pkg/demodata/companies.json" with { type: "json" };

test.use({ screenshot: "off", trace: "off", video: "off" });
test.skip(process.env.E2E_PARTNER_LIVE !== "1", "Writes only to an explicitly selected disposable stack; seed documentary authorities first.");

async function signIn(page: Page, role: "AGENT" | "CLIENT" | "ANALYST", home: string, account?: string) {
  const password = process.env["AUTH_DEV_" + role + "_PASSWORD"];
  if (!password) throw new Error("Missing AUTH_DEV_" + role + "_PASSWORD");
  const email = account ?? process.env["E2E_PARTNER_" + role + "_EMAIL"] ?? role.toLowerCase() + "@smart-credit.test";
  await page.goto("/login");
  await page.getByLabel("Электронная почта").fill(email);
  await page.getByLabel("Пароль", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Войти", exact: true }).click();
  await expect(page).toHaveURL(url => url.pathname === home);
}

// Small, distinct one-page PDFs. The xref offsets are byte offsets in ASCII.
function pdf(title: string) {
  const stream = "BT /F1 12 Tf 50 750 Td (" + title + ") Tj ET";
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
    "<< /Length " + stream.length + " >>\nstream\n" + stream + "\nendstream",
  ];
  let data = "%PDF-1.4\n";
  const offsets: number[] = [];
  objects.forEach((object, i) => {
    offsets.push(data.length);
    data += (i + 1) + " 0 obj\n" + object + "\nendobj\n";
  });
  const startxref = data.length;
  data += "xref\n0 6\n0000000000 65535 f \n" + offsets.map(o => String(o).padStart(10, "0") + " 00000 n \n").join("");
  return Buffer.from(data + "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n" + startxref + "\n%%EOF\n", "ascii");
}

test("agent submits without a client session, then the director supplies a private statement to the bank", async ({ browser, baseURL }) => {
  test.setTimeout(180_000);
  const contexts = await Promise.all(Array.from({ length: 3 }, () => browser.newContext({ baseURL })));
  try {
    const [agent, director, analyst] = await Promise.all(contexts.map(c => c.newPage()));
    await Promise.all([
      signIn(agent, "AGENT", "/agent/portfolio"),
      signIn(analyst, "ANALYST", "/bank"),
    ]);

    await expect(agent.getByRole("heading", { name: "Дела агентства" })).toBeVisible();
    await agent.getByRole("button", { name: "Новое дело" }).click();
    const inn = process.env.E2E_PARTNER_INN ?? "7707083893";
    const search = agent.waitForResponse(r => r.url().includes("/api/agent/prospects?search=") && r.ok());
    await agent.getByLabel("ИНН компании").fill(inn);
    const prospects = await (await search).json();
    if (!prospects.items.some((p: {details: {inn: string}}) => p.details.inn === inn)) {
      const company = companies.find(c => c.inn === inn);
      await agent.getByLabel("Название компании").fill(company?.name ?? "Демо-компания браузерной проверки");
    }
    await agent.getByRole("button", { name: "Создать дело" }).click();
    await agent.getByRole("button", { name: "Взять в работу" }).click();
    const caseId = new URL(agent.url()).pathname.split("/").pop()!;
    const product = agent.getByLabel("Кредитный продукт");
    await expect.poll(() => product.locator("option").count()).toBeGreaterThan(1);
    await product.selectOption(process.env.E2E_PARTNER_PRODUCT_ID ?? "11111111-1111-4111-8111-111111111111");
    await agent.getByText("Заполнить известные условия заявки", { exact: true }).click();
    await agent.getByLabel("Сумма, ₽", { exact: true }).fill("1000000");
    await agent.getByLabel("Срок, месяцев", { exact: true }).fill("12");
    await agent.getByLabel("Цель", { exact: true }).selectOption("WORKING_CAPITAL");
    await agent.getByRole("button", { name: "Сохранить условия заявки", exact: true }).click();

    const plan = { name: "business-plan.pdf", mimeType: "application/pdf", buffer: pdf("Synthetic business plan") };
    const statement = { name: "private-statement.pdf", mimeType: "application/pdf", buffer: pdf("Synthetic private statement for the bank") };
    await agent.getByLabel("Файл PDF").setInputFiles(plan);
    await agent.getByRole("button", { name: "Приложить документ" }).click();
    await expect(agent.getByRole("button", { name: "Открыть " + plan.name, exact: true })).toBeVisible();
    // The ordinary WORKING product requires a statement at submission. The
    // initial shared copy satisfies that rule; the bank later requests a new,
    // private copy, which the client sends directly without agent approval.
    const sharedStatement = { name: "shared-statement.pdf", mimeType: "application/pdf", buffer: pdf("Synthetic shared statement") };
    await agent.getByLabel("Тип документа", { exact: true }).selectOption("BANK_STATEMENT");
    await agent.getByLabel("Файл PDF", { exact: true }).setInputFiles(sharedStatement);
    await agent.getByRole("button", { name: "Приложить документ", exact: true }).click();
    await expect(agent.getByRole("button", { name: "Открыть " + sharedStatement.name, exact: true })).toBeVisible();
    const requestStatement = agent.getByRole("checkbox", { name: "Банковская выписка" });
    await requestStatement.click();
    await expect(requestStatement).toBeChecked();
    const caseURL = "/api/agent/partner-cases/" + caseId;
    const linkedResponse = agent.waitForResponse(async r => {
      if (new URL(r.url()).pathname !== caseURL || !r.ok()) return false;
      return !!(await r.json()).link?.application_id;
    }, { timeout: 45_000 });
    const [submitted] = await Promise.all([
      agent.waitForResponse(r => new URL(r.url()).pathname === caseURL + "/submit" && r.request().method() === "POST"),
      agent.getByRole("button", { name: "Отправить заявку в банк", exact: true }).click(),
    ]);
    expect(submitted.ok()).toBe(true);
    const linked = await linkedResponse;
    const link = (await linked.json()).link;
    const applicationId = link.application_id;
    expect(applicationId).toMatch(/^[0-9a-f-]{36}$/i);
    // The client has not signed in or sent any submission/approval command.
    await expect(director).toHaveURL("about:blank");
    await expect(agent.getByRole("heading", { name: /^(Заявка в банке|Оценка банка)$/ })).toBeVisible();
    await expect(agent.getByRole("button", { name: "Отправить заявку в банк", exact: true })).toHaveCount(0);
    const bankFolder = analyst.locator("section").filter({ has: analyst.getByRole("heading", { name: /Папка заёмщика/ }) });
    await expect(async () => {
      await analyst.goto("/bank/cases/" + applicationId);
      await expect(bankFolder).toBeVisible({ timeout: 5_000 });
    }).toPass({ timeout: 45_000 });
    await bankFolder.getByRole("button", { name: "Открыть " + plan.name, exact: true }).click();
    const preview = analyst.getByRole("dialog", { name: "Просмотр " + plan.name });
    await expect(preview).toBeVisible();
    await preview.getByRole("button", { name: "Закрыть просмотр" }).click();
    const [requested] = await Promise.all([
      analyst.waitForResponse(r => new URL(r.url()).pathname.endsWith("/partner-collection/requests") && r.request().method() === "POST"),
      bankFolder.getByRole("button", { name: "Запросить у директора" }).click(),
    ]);
    expect(requested.ok()).toBe(true);

    await signIn(director, "CLIENT", "/cabinet");
    await director.goto("/cabinet/applications/" + applicationId);
    await expect(director.getByRole("button", { name: "Подтвердить и передать папку банку", exact: true })).toHaveCount(0);
    const task = director.getByRole("article").filter({ has: director.getByRole("heading", { name: /выписка/i }) });
    await task.getByLabel("Файл PDF").setInputFiles(statement, { timeout: 45_000 });
    await task.getByRole("button", { name: "Отправить банку" }).click();
    await expect(task).toContainText("Ответ получен");
    const downloadButton = bankFolder.getByRole("button", { name: "Скачать " + statement.name, exact: true });
    await expect(downloadButton).toBeVisible({ timeout: 45_000 });
    const [download, fileResponse] = await Promise.all([
      analyst.waitForEvent("download"),
      analyst.waitForResponse(r => r.url().includes("/documents/") && r.url().includes("/content") && r.ok()),
      downloadButton.click(),
    ]);
    const stream = await download.createReadStream();
    if (!stream) throw new Error("Browser download has no contents");
    const bytes: Buffer[] = [];
    for await (const chunk of stream) bytes.push(Buffer.from(chunk));
    expect(Buffer.concat(bytes)).toEqual(statement.buffer);
    const privateId = new URL(fileResponse.url()).pathname.split("/").at(-2)!;

    const collection = agent.locator("section").filter({ has: agent.getByRole("heading", { name: "Ответы банку" }) });
    const openAnswers = collection.getByRole("article").filter({ hasText: "Требуется ответ" });
    // A newly registered borrower has no financials yet. The assigned agent can
    // supply these separate bank requests without seeing the private statement.
    await expect(collection.getByText("Сбор завершён").or(openAnswers.first())).toBeVisible({ timeout: 45_000 });
    const expectedBankMoney: Record<string, { currency: string; amount_kopecks: number }> = {};
    for (const [key, label, rubles, kopecks] of [
      ["obligations", "Текущие кредиты и займы", "1 000 000", 100_000_000],
      ["profit_12m", "Прибыль за 12 месяцев", "2 400 000,50", 240_000_050],
      ["revenue_12m", "Выручка за 12 месяцев", "24 000 000", 2_400_000_000],
    ] as const) {
      const field = openAnswers.filter({ has: agent.getByRole("heading", { name: label, exact: true }) });
      if (!(await field.count())) continue;
      await field.getByLabel(label + ", ₽", { exact: true }).fill(rubles);
      const [answer] = await Promise.all([
        agent.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/answer")),
        field.getByRole("button", { name: "Отправить банку" }).click(),
      ]);
      expect(answer.ok()).toBe(true);
      expectedBankMoney[key] = { amount_kopecks: kopecks, currency: "RUB" };
    }
    await expect(collection).toContainText("Сбор завершён", { timeout: 45_000 });
    await expect(collection.getByRole("heading", { name: /выписка/i })).toHaveCount(0);
    if (Object.keys(expectedBankMoney).length) {
      await expect.poll(async () => {
        const next = analyst.waitForResponse(r => new URL(r.url()).pathname === "/api/backoffice/applications/" + applicationId && r.ok());
        await analyst.reload();
        return (await (await next).json()).company;
      }, { timeout: 45_000 }).toMatchObject(expectedBankMoney);
    }
    await expect(agent.getByText(statement.name, { exact: true })).toHaveCount(0);

    // Use the same agent identity as a normal authenticated read of this case.
    const record = await agent.waitForResponse(r => new URL(r.url()).pathname === caseURL && r.ok());
    const assignment = (await record.json()).link.assignment_id;
    const authorization = await record.request().headerValue("authorization");
    if (!authorization) throw new Error("Agent case read had no access token");
    for (const path of [
      caseURL + "/dossier/documents/" + privateId,
      "/api/agent/assignments/" + assignment + "/workspace/documents/" + privateId,
    ]) {
      const denial = await agent.evaluate(async ({ path, authorization }) => {
        const response = await fetch(path, { headers: { authorization }, cache: "no-store" });
        return { status: response.status, type: response.headers.get("Content-Type") };
      }, { path, authorization });
      expect(denial.status).toBe(404);
      expect(denial.type).not.toContain("application/pdf");
    }
    await agent.getByRole("link", { name: "Вознаграждение по делу" }).click();
    await expect(agent).toHaveURL(url => url.pathname === "/agent/wallet/cases/" + caseId);
    await expect(agent.getByRole("heading", { name: /^Тариф v/ })).toBeVisible();
    await agent.getByText("Детали сделки", { exact: true }).click();
    await expect(agent.getByText(applicationId, { exact: true })).toBeVisible();
  } finally {
    // Playwright can include the last accessibility tree in its failure report.
    await Promise.allSettled(contexts.flatMap(c => c.pages().map(page => page.goto("about:blank"))));
    await Promise.all(contexts.map(c => c.close()));
  }
});

test("director sees the signed loan, its schedule and a posted payment in their cabinet", async ({ page }) => {
  const loanId = process.env.PARTNER_SIGNED_LOAN_ID;
  test.skip(!loanId, "Set PARTNER_SIGNED_LOAN_ID to a completed SINGLE loan from partner_loan_journey.py.");
  const inn = process.env.E2E_PARTNER_INN ?? "7707083893";
  const owner = companies.find(company => company.inn === inn);
  if (!owner) throw new Error("Signed loan owner is missing from demo fixtures");
  await signIn(page, "CLIENT", "/cabinet", owner.email);
  await page.getByRole("link", { name: "Мои кредиты" }).click();
  const entry = page.locator('a[href="/cabinet/loans/' + loanId + '"]');
  await expect(page.getByRole("heading", { name: "Мои кредиты" })).toBeVisible();
  const more = page.getByRole("button", { name: "Ещё кредиты" });
  await expect(entry.or(more).first()).toBeVisible();
  while (!(await entry.count()) && await more.isVisible()) {
    const next = page.waitForResponse(r => new URL(r.url()).pathname === "/api/client/loans" && r.ok());
    await more.click();
    await next;
  }
  await entry.click();
  await page.getByText("Условия и обеспечение", { exact: true }).click();
  const schedule = page.getByRole("region", { name: "Таблица графика платежей" });
  await expect(schedule.locator("tbody tr")).toHaveCount(12);
  const repayments = page.getByRole("region", { name: "События по кредиту" });
  await expect(repayments.locator("summary").filter({ hasText: /100\s?000.*Проведён/ })).toBeVisible();
  const principal = page.locator("dt").filter({ hasText: "Остаток основного долга" });
  await expect(principal.locator("+ dd")).toContainText(/900\s?000/);
  const form = page.getByRole("region", { name: "Погашение кредита" });
  await form.getByLabel("Сумма", { exact: true }).fill("1000");
  await expect(form.getByRole("button", { name: "Отправить запрос в банк" })).toBeEnabled();
});

test("agent accepts the prepared offer, then the director follows the document link and signs", async ({ page, browser, baseURL }) => {
  const appId = process.env.PARTNER_OFFER_APPLICATION_ID;
  test.skip(!appId, "Set PARTNER_OFFER_APPLICATION_ID to the prepared offer on the local demo stand.");
  test.setTimeout(120_000);
  if (!/^[0-9a-f-]{36}$/i.test(appId!)) throw new Error("Expected a demo application UUID");
  const path = "/cabinet/applications/" + appId;
  const agentContext = await browser.newContext({ baseURL });
  try {
    const agent = await agentContext.newPage();
    const initialCases = agent.waitForResponse(r => new URL(r.url()).pathname === "/api/agent/partner-cases" && r.ok());
    await signIn(agent, "AGENT", "/agent/portfolio");
    const initial = await initialCases;
    const authorization = await initial.request().headerValue("authorization");
    if (!authorization) throw new Error("Agent case list had no authenticated identity");
    let cases = await initial.json();
    let linkedCase = cases.items.find((item: { link?: { application_id: string } }) => item.link?.application_id === appId);
    while (!linkedCase && cases.next_cursor) {
      cases = await agent.evaluate(async ({ authorization, cursor }) => {
        const response = await fetch("/api/agent/partner-cases?limit=30&cursor=" + encodeURIComponent(cursor),
          { headers: { authorization }, cache: "no-store" });
        if (!response.ok) throw new Error("Cannot read the assigned agency case page");
        return response.json();
      }, { authorization, cursor: cases.next_cursor });
      linkedCase = cases.items.find((item: { link?: { application_id: string } }) => item.link?.application_id === appId);
    }
    if (!linkedCase) throw new Error("Prepared application is not in the signed-in agent's portfolio");
    await agent.goto("/agent/portfolio/" + linkedCase.id);
    const bankApplication = agent.locator("section").filter({ has: agent.getByRole("heading", { name: "Заявка в банке", exact: true }) });
    await expect(bankApplication).toContainText(/1\s?000\s?000.*₽/);
    await expect(bankApplication).toContainText(/12 мес/);
    const [accepted] = await Promise.all([
      agent.waitForResponse(r => new URL(r.url()).pathname === "/api/agent/partner-cases/" + linkedCase.id + "/application" && r.request().method() === "POST"),
      bankApplication.getByRole("button", { name: "Принять предложение", exact: true }).click(),
    ]);
    expect(accepted.ok()).toBe(true);
    const documents = bankApplication.getByRole("link", { name: /#documents$/ });
    await expect(documents).toBeVisible({ timeout: 45_000 });
    const documentsURL = new URL(await documents.innerText());
    await expect(documents).toHaveAttribute("href", documentsURL.href);
    expect(documentsURL.origin).toBe(new URL(agent.url()).origin);
    expect(documentsURL.pathname).toBe(path);
    expect(documentsURL.hash).toBe("#documents");
    // Opening the ordinary protected link must preserve this exact destination
    // through login; the client never accepts the offer or resubmits the case.
    await page.goto(documentsURL.href);
    await expect(page).toHaveURL(url => url.pathname === "/login");
    const password = process.env.AUTH_DEV_CLIENT_PASSWORD;
    if (!password) throw new Error("Missing AUTH_DEV_CLIENT_PASSWORD");
    await page.getByLabel("Электронная почта").fill(process.env.E2E_PARTNER_CLIENT_EMAIL ?? "client@smart-credit.test");
    await page.getByLabel("Пароль", { exact: true }).fill(password);
    await page.getByRole("button", { name: "Войти", exact: true }).click();
    await expect(page).toHaveURL(url => url.pathname === path && url.hash === "#documents");
  } finally {
    await agentContext.close();
  }

  const offer = page.locator("#offer");
  const sign = offer.getByRole("button", { name: "Подписать договор" });
  const servicing = page.getByRole("link", { name: "Перейти к обслуживанию кредита" });
  await expect(offer.getByRole("button", { name: "Принять предложение", exact: true })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Отправить заявку", exact: true })).toHaveCount(0);
  await expect(offer).toContainText("Дифференцированные платежи");
  await expect(sign.or(servicing).first()).toBeVisible({ timeout: 45_000 });
  if (await sign.isVisible()) {
    await expect(offer.locator(".offer-main")).toContainText(/1\s?000\s?000.*₽/);
    await expect(sign).toBeDisabled();
    await offer.getByRole("checkbox", { name: "Подтверждаю выбранные условия кредита" }).check();
    const [response] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === "/api/client/applications/" + appId + "/sign" && r.request().method() === "POST"),
      sign.click(),
    ]);
    expect(response.status()).toBe(202);
  }
  await expect(servicing).toBeVisible({ timeout: 45_000 });
  await servicing.click();
  await expect(page.getByRole("link", { name: "Открыть заявку" })).toHaveAttribute("href", path);
  await page.getByText("Условия и обеспечение", { exact: true }).click();
  const schedule = page.getByRole("region", { name: "Таблица графика платежей" });
  await expect(schedule.locator("tbody tr")).toHaveCount(12);
  const payment = page.getByRole("region", { name: "Погашение кредита" });
  await payment.getByLabel("Сумма", { exact: true }).fill("1000");
  await expect(payment.getByRole("button", { name: "Отправить запрос в банк" })).toBeEnabled();
});
