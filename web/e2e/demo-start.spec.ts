import { fileURLToPath } from "node:url";
import { expect, test, type Page } from "@playwright/test";
import { scenarios, isPartnerScenario } from "../src/demo/scenarios";
import { DEMO, loginAs } from "./support";

async function start(page: Page, id: string) {
  const scenario = scenarios.find(s => s.id === id)!;
  await page.goto("/login");
  await page.getByText(isPartnerScenario(scenario) ? "Кредит через агентство" : "Клиент и банк", { exact: true }).click();
  await page.getByRole("link", { name: new RegExp("^" + scenario.title) }).click();
  await expect(page.getByRole("complementary", { name: "Учебный сценарий" })).toBeVisible();
}
const participant = (page: Page, name: string) =>
  page.getByRole("navigation", { name: "Участники сценария" }).getByRole("link", { name, exact: true }).click();

async function sign(page: Page) {
  await page.getByRole("button", { name: "Принять предложение" }).click({ timeout: 30000 });
  await page.getByLabel("Подтверждаю выбранные условия кредита").check();
  await page.getByRole("button", { name: "Подписать договор" }).click();
  await page.getByRole("link", { name: "Перейти к обслуживанию кредита" }).click({ timeout: 20000 });
  await expect(page.getByRole("heading", { name: "Проводки" })).toBeVisible();
  await expect(page.getByRole("cell", { name: "Выдача", exact: true })).toBeVisible();
}

test("контрпредложение можно подписать и запустить заново", async ({ page }) => {
  await start(page, "counter");
  await expect(page.getByText("Банк предлагает другие условия.")).toBeVisible();
  await sign(page);
  await expect(page.getByRole("heading", { level: 1 })).toContainText(/4\s000\s000/);
  await start(page, "counter");
  await expect(page.getByRole("button", { name: "Принять предложение" })).toBeVisible();
});

test("из портфеля можно открыть готовое встречное предложение", async ({ page }) => {
  await loginAs(page, DEMO.agent);
  await expect(page.getByLabel("ИНН компании")).toHaveCount(0);
  await page.getByRole("button", { name: "Новое дело" }).click();
  await expect(page.getByLabel("ИНН компании")).toBeFocused();
  await page.getByRole("button", { name: "Новое дело" }).click();
  await page.getByRole("link", { name: "Открыть пример" }).click();
  const review = page.getByRole("region", { name: "Встречное предложение банка" });
  await expect(review.getByRole("row", { name: /Сумма/ })).toContainText(/800\s000/);
  await expect(review.getByRole("button", { name: "Согласовать условия" })).toBeEnabled();
});

test("поля папки выровнены, а неверный период блокирует загрузку PDF", async ({ page }) => {
  await start(page, "dossier");
  const dossier = page.getByRole("region", { name: "Папка для банка" });
  const from = dossier.getByLabel("Период с");
  const to = dossier.getByLabel("Период по");
  const documentType = dossier.getByLabel("Тип документа");
  const upload = dossier.getByRole("button", { name: "Приложить документ" });
  for (const [left, right] of [[dossier.getByLabel("Кредитный продукт"), documentType], [from, to]]) {
    expect((await left.boundingBox())!.y).toBeCloseTo((await right.boundingBox())!.y, 0);
  }
  await page.setViewportSize({ width: 390, height: 844 });
  expect((await documentType.boundingBox())!.y).toBeLessThan((await from.boundingBox())!.y);
  expect((await from.boundingBox())!.y).toBeLessThan((await to.boundingBox())!.y);
  await dossier.getByLabel("Файл PDF").setInputFiles(fileURLToPath(new URL("../public/demo-statement.pdf", import.meta.url)));
  await expect(upload).toBeEnabled();
  await from.fill("2025-10-15");
  await expect(upload).toBeDisabled();
  await to.fill("2025-10-14");
  await expect(dossier.getByText("Дата окончания должна быть позже даты начала.")).toBeVisible();
  await to.fill("2025-10-15");
  await expect(upload).toBeDisabled();
  await to.fill("2099-01-01");
  await expect(to).toHaveAttribute("aria-invalid", "true");
  await expect(upload).toBeDisabled();
  await from.fill("1899-12-31");
  await expect(dossier.getByText("Дата не может быть раньше 1900 года.")).toBeVisible();
  await from.fill("2025-10-15");
  await to.fill("2025-10-16");
  await expect(upload).toBeEnabled();
  await upload.click();
  await expect(dossier.getByRole("button", { name: "demo-statement.pdf", exact: true })).toBeVisible();
});

test("агент возвращает условия, банк меняет версию, клиент подписывает итоговую оферту", async ({ page }) => {
  await start(page, "agent-counteroffer");
  await page.getByRole("radio", { name: /Другие условия/ }).check();
  await page.getByRole("radio", { name: /800\s000/ }).check();
  await page.getByLabel("Пояснение к встречному предложению").fill("Первая версия на девять месяцев.");
  await page.getByLabel("Внутренний комментарий").fill("Заметка только для банка.");
  await page.getByRole("button", { name: "Зафиксировать решение" }).click();
  const bank = page.getByRole("region", { name: "Согласование с агентом" });
  await expect(bank.getByText("Дождитесь решения агента.")).toBeVisible();

  await participant(page, "Клиент");
  await expect(page.getByRole("heading", { name: "Условия согласовываются" })).toBeVisible();
  await expect(page.getByText("Первая версия на девять месяцев.")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Принять предложение" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Подписать договор" })).toHaveCount(0);

  await page.setViewportSize({ width: 390, height: 844 });
  await participant(page, "Агент");
  const agent = page.getByRole("region", { name: "Встречное предложение банка" });
  await expect(agent.getByRole("columnheader", { name: "Запрос клиента" })).toBeVisible();
  const mobileWidth = await agent.boundingBox();
  expect(mobileWidth!.x + mobileWidth!.width).toBeLessThanOrEqual(390);
  await expect(agent.getByRole("row", { name: /Сумма/ })).toContainText(/800\s000/);
  await expect(agent.getByText("Заметка только для банка.")).toHaveCount(0);
  await agent.getByRole("button", { name: "Вернуть на доработку" }).click();
  const sendBack = agent.getByRole("button", { name: "Отправить на доработку" });
  await expect(sendBack).toBeDisabled();
  await agent.getByLabel("Что изменить в условиях").fill("Просим срок 12 месяцев.");
  await sendBack.click();
  await expect(agent.getByText(/Банк обрабатывает решение/)).toBeVisible();
  await expect(agent.getByText("Банк получил ваши замечания. Дождитесь новой версии.")).toBeVisible();

  await page.setViewportSize({ width: 1440, height: 900 });
  await participant(page, "Аналитик");
  await expect(bank.getByText("Просим срок 12 месяцев.", { exact: true }).first()).toBeVisible();
  await bank.getByRole("button", { name: "Подготовить новую версию" }).click();
  await bank.getByLabel("Расчётный вариант").selectOption("demo-variant-2");
  await bank.getByLabel("Пояснение для агента").fill("Увеличили срок до 12 месяцев.");
  await bank.getByRole("button", { name: "Отправить новую версию агенту" }).click();
  await expect(bank.getByText(/Версия 2, действует до/)).toBeVisible();
  await bank.getByText("История согласования", { exact: true }).click();
  await expect(bank.getByText(/Версия 1 от/)).toBeVisible();

  await participant(page, "Агент");
  await expect(agent.getByRole("row", { name: /Сумма/ })).toContainText(/900\s000/);
  await agent.getByRole("button", { name: "Согласовать условия" }).click();
  await expect(agent.getByText("Банк направил итоговую оферту клиенту.")).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await participant(page, "Клиент");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText(/900\s000\s₽/);
  await expect(page.getByText(/Вы запрашивали 1\s000\s000\s₽/)).toBeVisible();
  const schedule = page.getByRole("region", { name: "Таблица графика платежей" });
  await expect(schedule).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  expect(await schedule.evaluate(element => element.scrollWidth)).toBeGreaterThan(await schedule.evaluate(element => element.clientWidth));
  await expect(page.getByRole("button", { name: "Принять предложение" })).toBeVisible();
  await sign(page);
  await expect(page.getByRole("heading", { level: 1 })).toContainText(/900\s000/);
});

test("передача папки, подтверждение директора, выдача и комиссия агентства", async ({ page }) => {
  test.setTimeout(90000);
  await start(page, "handoff");
  await page.getByText("Назначить сотрудника", { exact: true }).click();
  await page.getByLabel("Ответственный сотрудник").selectOption({ label: "Иван Агент" });
  await page.getByRole("button", { name: "Передать дело" }).click();
  await expect(page.getByLabel("Ответственный сотрудник").getByRole("option", { name: "Елена Агент" })).toBeAttached();
  await participant(page, "Коллега агента");
  await page.getByRole("button", { name: "Создать приглашение директору" }).click();
  await expect(page.getByLabel("Ссылка для директора")).toBeVisible();
  await participant(page, "Клиент");
  await page.getByRole("button", { name: "Подтвердить и передать папку банку" }).click();
  await page.getByRole("link", { name: "Открыть заявку и запросы банка" }).click();
  await page.getByRole("button", { name: "Отправить заявку" }).click();
  await sign(page);
  await participant(page, "Агент");
  await page.getByRole("link", { name: "Вознаграждение по делу" }).click();
  await expect(page.getByText(/10\s000/).first()).toBeVisible();
});

for (const id of ["private", "delegated"]) {
  test(id + " — запрос выписки и выдача", async ({ page }) => {
    test.setTimeout(90000);
    await start(page, id);
    const answer = page.getByRole("article").filter({ hasText: "Требуется ответ" });
    await answer.getByLabel("Файл PDF").setInputFiles(fileURLToPath(new URL("../public/demo-statement.pdf", import.meta.url)));
    await answer.getByRole("button", { name: "Отправить банку" }).click();
    await expect(page.getByText(/Ответ получен/).first()).toBeVisible();
    if (id === "private") {
      await participant(page, "Аналитик");
      await page.getByRole("button", { name: "demo-statement.pdf", exact: true }).click();
      await expect(page.getByRole("dialog", { name: "Просмотр demo-statement.pdf" })).toBeVisible();
      await page.getByRole("button", { name: "Закрыть просмотр" }).click();
      await participant(page, "Агент");
      await expect(page.getByText("Сбор завершён")).toBeVisible();
      await expect(page.getByText("demo-statement.pdf")).toHaveCount(0);
    }
    await participant(page, "Клиент");
    await page.getByRole("button", { name: "Отправить заявку" }).click();
    await sign(page);
  });
}

test("клиент заполняет и отправляет черновик вплоть до выдачи", async ({ page }) => {
  await start(page, "apply");
  await page.locator("#amount").fill("800000");
  await page.locator("#term").fill("12");
  await page.locator("#draft-purpose").selectOption("WORKING_CAPITAL");
  await page.getByRole("button", { name: "Отправить заявку" }).click();
  await sign(page);
  await expect(page.getByRole("heading", { level: 1 })).toContainText(/800\s000/);
});

test("после подачи крупной заявки банк присылает контрпредложение", async ({ page }) => {
  await start(page, "counter-apply");
  await page.getByRole("button", { name: "Отправить заявку" }).click();
  await expect(page.getByText("Банк предлагает другие условия.")).toBeVisible({ timeout: 30000 });
  await sign(page);
});

test("все точки входа открывают рабочий кабинет и переживают обновление", async ({ page }) => {
  test.setTimeout(120000);
  for (const scenario of scenarios) {
    await start(page, scenario.id);
    const url = page.url();
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await page.reload();
    await expect(page).toHaveURL(url);
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(page.getByRole("alert")).toHaveCount(0);
  }
});
