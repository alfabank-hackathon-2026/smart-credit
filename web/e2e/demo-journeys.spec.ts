import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { start, sign, submit, sendDossier, acceptForClient, signDocuments, participant } from "./demo-journey";

async function uploadStatement(page: Page) {
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Скачать учебную выписку (PDF)" }).click();
  const file = await download;
  await page.locator('input[type="file"]').first().setInputFiles({
    name: file.suggestedFilename(), mimeType: "application/pdf", buffer: await readFile((await file.path())!),
  });
  await expect(page.getByRole("button", { name: "Открыть demo-statement.pdf", exact: true }).first()).toBeVisible();
}

for (const id of ["info", "agent-info", "correct"]) {
  test(id + " — комплект документов приводит к одобрению", async ({ page }) => {
    await start(page, id);
    if (id === "correct") {
      await uploadStatement(page);
      await submit(page);
    } else {
      if (id === "agent-info") {
        await sendDossier(page);
        await participant(page, "Клиент");
      }
      else await submit(page);
      await page.locator("#info-COMPANY_OBLIGATIONS").fill("900000");
      await expect(page.getByRole("button", { name: "Отправить ответ банку" })).toBeDisabled();
      await uploadStatement(page);
      await page.getByRole("button", { name: "Отправить ответ банку" }).click();
      if (id === "agent-info") await participant(page, "Агент");
    }
    await expect(page.getByRole("button", { name: "Принять предложение" })).toBeVisible({ timeout: 30000 });
  });
}

for (const id of ["rejected", "agent-rejected"]) {
  test(id + " — отказ после проверки реестра", async ({ page }) => {
    await start(page, id);
    if (id === "rejected") await submit(page);
    else {
      await sendDossier(page);
      await participant(page, "Клиент");
    }
    await expect(page.getByText(/компания находится в процессе ликвидации/i).first()).toBeVisible({ timeout: 30000 });
    await expect(page.getByRole("button", { name: "Принять предложение" })).toHaveCount(0);
  });
}

test("истечение срока полученной оферты", async ({ page }) => {
  await start(page, "expired");
  await submit(page);
  await expect(page.getByRole("button", { name: "Принять предложение" })).toBeVisible({ timeout: 30000 });
  await page.getByRole("link", { name: "Перейти к окончанию срока оферты" }).click();
  await expect(page.getByText("Срок оферты истёк.", { exact: true }).first()).toBeVisible();
  await expect(page.getByRole("button", { name: "Принять предложение" })).toHaveCount(0);
});

test("отзыв поданной заявки", async ({ page }) => {
  await start(page, "cancelled");
  await submit(page);
  await page.getByRole("button", { name: "Отозвать заявку" }).click();
  await page.getByLabel("Почему отзываете?", { exact: false }).fill("Покупка отложена");
  await page.getByRole("button", { name: "Отозвать", exact: true }).click();
  await expect(page.getByText(/Заявка отозвана: Покупка отложена/).first()).toBeVisible();
});

test("ручное решение аналитика с возвратом к клиенту", async ({ page }) => {
  await start(page, "review");
  await submit(page);
  await participant(page, "Аналитик");
  await page.getByRole("button", { name: "Взять в работу" }).click();
  await page.getByRole("radio", { name: /Одобрить/ }).check();
  await page.locator("#d-rate").fill("19");
  await page.getByLabel("Внутренний комментарий").fill("Проверены история склада и текущий долг.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  await expect(page.getByRole("heading", { name: "Решение", exact: true })).toHaveCount(0);
  await participant(page, "Клиент");
  await expect(page.getByRole("button", { name: "Принять предложение" })).toBeVisible();
});

test("две заявки одной организации сохраняют разные решения", async ({ page }) => {
  await start(page, "multiple");
  const links = page.locator(".app-row");
  await expect(links).toHaveCount(2);
  const amount = await links.locator(".app-row-amount").allTextContents();
  const index = amount.findIndex(value => value.replace(/\s/g, "").startsWith("1"));
  expect(index).toBeGreaterThanOrEqual(0);
  await links.nth(index).click();
  const first = page.url();
  await submit(page);
  await page.getByRole("button", { name: "Принять предложение" }).click();
  await expect(page.getByRole("button", { name: "Подписать договор" })).toBeVisible();
  await participant(page, "Клиент");
  await links.filter({ hasText: "Черновик" }).click();
  await submit(page);
  await page.getByRole("button", { name: "Отказаться", exact: true }).click();
  await page.getByRole("button", { name: "Да, отказаться" }).click();
  await expect(page.getByText(/Вы отказались от предложения банка/).first()).toBeVisible();
  await page.goto(first);
  await expect(page.getByRole("button", { name: "Подписать договор" })).toBeVisible();
});

async function bankLoan(page: Page, line = false) {
  await participant(page, "Аналитик");
  await page.getByRole("link", { name: line ? "Перейти к траншам" : "Открыть кредит", exact: true }).click();
}

for (const id of ["apply", "dossier", "line"]) {
  test(id + " — выдача и досрочное погашение", async ({ page }) => {
    test.setTimeout(110000);
    await start(page, id);
    if (id === "dossier") await sendDossier(page);
    else await submit(page);
    if (id === "line") {
      await page.getByRole("button", { name: "Принять предложение" }).click();
      await page.getByLabel("Подтверждаю выбранные условия кредита").check();
      await page.getByRole("button", { name: "Подписать договор" }).click();
      await page.getByRole("link", { name: "Перейти к траншам", exact: true }).click();
    } else if (id === "dossier") {
      await acceptForClient(page);
      await signDocuments(page);
    } else await sign(page);
    const servicing = page.getByRole("link", { name: id === "line" ? "Перейти к траншам" : "Перейти к обслуживанию кредита", exact: true });
    if (id === "line") {
      for (const value of ["300000", "200000"]) {
        await page.getByLabel("Сумма транша, ₽").fill(value);
        await page.getByRole("button", { name: "Запросить транш" }).click();
        await expect(page.getByRole("heading", { name: /Ожидает решения банка/ })).toBeVisible();
        await bankLoan(page, true);
        await page.getByRole("button", { name: "Выдать транш" }).click();
        await expect(page.getByRole("heading", { name: /· Выдан$/ })).toHaveCount(value === "300000" ? 1 : 2);
        await participant(page, "Клиент");
        await servicing.click();
      }
      await expect(page.getByRole("cell", { name: "Выдача", exact: true })).toHaveCount(2);
    }
    for (const kind of id === "line" ? ["EARLY_FULL"] : ["EARLY_PARTIAL", "EARLY_FULL"]) {
      await page.getByLabel("Операция", { exact: true }).selectOption(kind);
      if (kind === "EARLY_PARTIAL") await page.locator("#loan-command-amount").fill("100000");
      else await expect(page.locator("#loan-command-amount")).toHaveValue(id === "line" ? /500\s?000/ : /900\s?000/);
      await page.getByRole("button", { name: "Отправить запрос в банк" }).click();
      await expect(page.getByText("Запрос принят.", { exact: false })).toBeVisible();
      await bankLoan(page, id === "line");
      await page.getByRole("button", { name: "Подтвердить платёж" }).click();
      await expect(page.getByRole("heading", { name: /· Проведён$/ })).toHaveCount(id === "line" || kind === "EARLY_PARTIAL" ? 1 : 2);
      await participant(page, "Клиент");
      await servicing.click();
    }
    await page.reload();
    await expect(page.getByRole("cell", { name: "Погашение", exact: true })).toHaveCount(id === "line" ? 1 : 2);
    await expect(page.locator(".loan-heading").getByText(id === "line" ? "Задолженность погашена" : "Закрыт", { exact: true })).toBeVisible();
    if (id !== "line") {
      await expect(page.getByRole("heading", { name: "Кредит закрыт" })).toBeVisible();
      await expect(page.getByRole("region", { name: "Погашение кредита" })).toHaveCount(0);
    }
  });
}

for (const id of ["commission", "commission-retry"]) {
  test(id + " — один документ по одной выплате", async ({ page }) => {
    test.setTimeout(105000);
    await start(page, id);
    await sendDossier(page);
    await acceptForClient(page);
    await signDocuments(page);
    await participant(page, "Администратор банка");
    await page.getByRole("button", { name: /^Закрыть 20/ }).click();
    await expect(page.getByText(/Ожидается согласование менеджером/)).toBeVisible();
    await participant(page, "Агент");
    await page.getByRole("button", { name: "Согласовать реестр" }).click();
    await expect(page.getByRole("heading", { name: "Согласован", exact: true })).toBeVisible();
    await participant(page, "Администратор банка");
    await page.getByRole("button", { name: "Начать банковскую выплату" }).click();
    await expect(page.getByText("Ожидаем подтверждение банка", { exact: true })).toBeVisible();
    await participant(page, "Агент");
    await page.getByText("История заявок на выплату вознаграждения", { exact: true }).click();
    let original = "";
    for (let n = 0; n < 2; n++) {
      const download = page.waitForEvent("download");
      await page.getByRole("button", { name: n === 0 && id === "commission-retry" ? "Повторить получение PDF" : "Скачать заявку (PDF)" }).click();
      const file = await download;
      const bytes = await readFile((await file.path())!);
      expect(bytes.subarray(0, 5).toString()).toBe("%PDF-");
      const digest = file.suggestedFilename() + createHash("sha256").update(bytes).digest("hex");
      if (!n) original = digest;
      else expect(digest).toBe(original);
      await expect(page.getByText(/Документ готов\./)).toBeVisible();
    }
    await expect(page.getByRole("heading", { name: "Заявка на выплату вознаграждения" })).toHaveCount(1);
  });
}
