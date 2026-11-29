import { expect, test, type Page } from "@playwright/test";
import companies from "../../pkg/demodata/companies.json" with { type: "json" };

test.use({ screenshot: "off", trace: "off", video: "off" });
test.skip(process.env.E2E_PARTNER_LIVE !== "1", "Creates a case on the configured live demo stand.");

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

test("agent hands the plan to the bank and the director supplies a private statement before submission", async ({ browser, baseURL }) => {
  test.setTimeout(180_000);
  const contexts = await Promise.all(Array.from({ length: 3 }, () => browser.newContext({ baseURL })));
  try {
    const [agent, director, analyst] = await Promise.all(contexts.map(c => c.newPage()));
    await Promise.all([
      signIn(agent, "AGENT", "/agent/portfolio"),
      signIn(director, "CLIENT", "/cabinet"),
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
    await product.selectOption({ index: 1 });

    const plan = { name: "business-plan.pdf", mimeType: "application/pdf", buffer: pdf("Synthetic business plan") };
    const statement = { name: "private-statement.pdf", mimeType: "application/pdf", buffer: pdf("Synthetic private statement for the bank") };
    await agent.getByLabel("Файл PDF").setInputFiles(plan);
    await agent.getByRole("button", { name: "Приложить документ" }).click();
    await expect(agent.getByRole("button", { name: plan.name, exact: true })).toBeVisible();
    const requestStatement = agent.getByRole("checkbox", { name: "Банковская выписка" });
    await requestStatement.click();
    await expect(requestStatement).toBeChecked();
    await agent.getByRole("button", { name: "Создать приглашение директору" }).click();
    const inviteField = agent.getByLabel("Ссылка для директора");
    await expect(inviteField).toBeVisible();
    const invitation = new URL(await inviteField.inputValue());
    expect(invitation.origin).toBe(new URL(agent.url()).origin);
    // Send the opaque fragment to the borrower's signed-in browser without putting it into test reports.
    await director.goto(invitation.pathname);
    await director.evaluate(hash => { location.hash = hash; location.reload(); }, invitation.hash);
    await director.getByRole("button", { name: "Проверить приглашение" }).click();
    await expect(director.getByRole("button", { name: plan.name, exact: true })).toBeVisible();
    await expect(director.getByRole("heading", { name: "Только для банка" })).toBeVisible();
    await director.getByRole("button", { name: "Подтвердить и передать папку банку" }).click();
    const openApplication = director.getByRole("link", { name: "Открыть заявку и запросы банка" });
    await expect(openApplication).toBeVisible({ timeout: 45_000 });
    await openApplication.click();
    const applicationId = new URL(director.url()).pathname.split("/").pop()!;

    await analyst.getByRole("link", { name: "Папка " + applicationId }).click({ timeout: 45_000 });
    await analyst.getByRole("button", { name: plan.name, exact: true }).click();
    const preview = analyst.getByRole("dialog", { name: "Просмотр " + plan.name });
    await expect(preview).toBeVisible();
    await preview.getByRole("button", { name: "Закрыть просмотр" }).click();
    const [requested] = await Promise.all([
      analyst.waitForResponse(r => new URL(r.url()).pathname.endsWith("/partner-collection/requests") && r.request().method() === "POST"),
      analyst.getByRole("button", { name: "Запросить у директора" }).click(),
    ]);
    expect(requested.ok()).toBe(true);

    const task = director.getByRole("article").filter({ has: director.getByRole("heading", { name: /выписка/i }) });
    await task.getByLabel("Файл PDF").setInputFiles(statement, { timeout: 45_000 });
    await task.getByRole("button", { name: "Отправить банку" }).click();
    await expect(task).toContainText("Ответ получен");
    const downloadButton = analyst.getByRole("button", { name: "Скачать " + statement.name });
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
    await expect(collection).toContainText("Сбор завершён", { timeout: 45_000 });
    await expect(collection.locator("article")).toHaveCount(0);
    await expect(agent.getByText(statement.name, { exact: true })).toHaveCount(0);

    // Use the same agent identity as a normal authenticated read of this case.
    const caseURL = "/api/agent/partner-cases/" + caseId;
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
    await expect(agent.getByText(applicationId, { exact: true })).toBeVisible();
    await expect(agent.getByText(/Зафиксированный тариф/)).toBeVisible();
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
  const schedule = page.locator("section").filter({ has: page.getByRole("heading", { name: "График платежей" }) });
  await expect(schedule.locator("tbody tr")).toHaveCount(12);
  const repayments = page.locator("section").filter({ has: page.getByRole("heading", { name: "Погашения", exact: true }) });
  await expect(repayments.getByRole("heading", { name: /100\s?000.*Проведён/ })).toBeVisible();
  const principal = page.locator("dt").filter({ hasText: "Основной долг, включая просроченную часть" });
  await expect(principal.locator("+ dd")).toContainText(/900\s?000/);
  const form = page.getByRole("region", { name: "Погашение кредита" });
  await form.getByLabel("Сумма", { exact: true }).fill("1000");
  await expect(form.getByRole("button", { name: "Отправить запрос в банк" })).toBeEnabled();
});

test("director accepts the prepared offer, signs the contract and opens its payment schedule", async ({ page }) => {
  const appId = process.env.PARTNER_OFFER_APPLICATION_ID;
  test.skip(!appId, "Set PARTNER_OFFER_APPLICATION_ID to the prepared offer on the local demo stand.");
  test.setTimeout(120_000);
  if (!/^[0-9a-f-]{36}$/i.test(appId!)) throw new Error("Expected a demo application UUID");
  const path = "/cabinet/applications/" + appId;
  await signIn(page, "CLIENT", "/cabinet");
  const application = page.locator('a[href="' + path + '"]');
  const more = page.getByRole("button", { name: "Показать ещё" });
  await expect.poll(async () => {
    if (await application.count()) return true;
    if (await more.isVisible()) await more.click();
    return false;
  }, { timeout: 30_000 }).toBe(true);
  if (!await application.isVisible()) await page.getByText("Архив заявок", { exact: true }).click();
  await application.click();

  const offer = page.locator("#offer");
  const accept = offer.getByRole("button", { name: "Принять предложение" });
  const sign = offer.getByRole("button", { name: "Подписать договор" });
  const servicing = page.getByRole("link", { name: "Перейти к обслуживанию кредита" });
  await expect(accept.or(sign).or(servicing).first()).toBeVisible({ timeout: 45_000 });
  if (await accept.isVisible()) {
    await expect(offer.locator(".offer-main")).toContainText(/1\s?000\s?000.*₽/);
    await expect(offer.locator(".offer-main")).toContainText(/12 мес/);
    await expect(offer).toContainText("Дифференцированные платежи");
    const [response] = await Promise.all([
      page.waitForResponse(r => new URL(r.url()).pathname === "/api/client/applications/" + appId + "/offer/accept" && r.request().method() === "POST"),
      accept.click(),
    ]);
    expect(response.status()).toBe(202);
  }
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
  const schedule = page.locator("section").filter({ has: page.getByRole("heading", { name: "График платежей" }) });
  await expect(schedule.locator("tbody tr")).toHaveCount(12);
  const payment = page.getByRole("region", { name: "Погашение кредита" });
  await payment.getByLabel("Сумма", { exact: true }).fill("1000");
  await expect(payment.getByRole("button", { name: "Отправить запрос в банк" })).toBeEnabled();
});
