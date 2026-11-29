import { fileURLToPath } from "node:url";
import { expect, test, type Page } from "@playwright/test";
import { scenarios, isPartnerScenario } from "../src/demo/scenarios";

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
      await page.getByRole("button", { name: "Открыть demo-statement.pdf", exact: true }).click();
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
