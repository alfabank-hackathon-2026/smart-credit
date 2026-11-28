import { expect, test } from "@playwright/test";
import { askAssistant } from "./support";

for (const audience of ["client", "analyst"]) {
  test(audience + " reads only the selected original and keeps the document for a typed follow-up", async ({ page }) => {
    const reads: string[] = [];
    const questions: string[] = [];
    const prefix = audience === "client" ? "/api/client/" : "/api/backoffice/";
    await page.route(url => url.pathname.startsWith("/api/"), async route => {
      const path = new URL(route.request().url()).pathname;
      expect(path.startsWith(prefix)).toBeTruthy();
      if (path.endsWith("/help")) {
        if (route.request().method() === "GET") return route.fulfill({ json: { context_id: "ctx", source_revision: "rev", catalog_version: "smart-credit-help-v1" } });
        questions.push(route.request().postDataJSON().question);
        return route.fulfill({ json: { blocks: [{ items: [{ text: "Ответ на отдельный вопрос заявки." }] }] } });
      }
      const [, id, operation] = path.match(/\/documents\/([^/]+)\/(analysis|content)$/u) ?? [];
      expect(id).toBeTruthy();
      const name = id.endsWith("1") ? "south" : "north";
      reads.push(name + "/" + operation);
      if (operation === "analysis") return route.fulfill({ status: 404, json: { code: "DOCUMENT_ANALYSIS_DISABLED" } });
      const period = name === "south" ? "2026-10-01 — 2026-10-31" : "2026-09-01 — 2026-09-30";
      return route.fulfill({ contentType: "text/plain; charset=utf-8", body: "Тип документа: BANK_STATEMENT\nВалюта: RUB\nПериод: " + period });
    });
    await page.goto("/e2e/fixtures/help-panel.html?view=documents&audience=" + audience);
    const log = page.getByRole("log");
    await askAssistant(page, "Проверь только выписку");
    await expect(log).toContainText("Какой файл проверить?");
    expect(reads).toEqual([]);

    await askAssistant(page, "2");
    await expect(log.getByText("Данные из Юг.txt", { exact: true })).toBeVisible();
    expect(reads).toEqual(["south/analysis", "south/content"]);

    await askAssistant(page, "А за какой период?");
    await expect(log).toContainText("В документе указан период 2026-10-01 — 2026-10-31");
    expect(reads).toEqual(["south/analysis", "south/content", "south/analysis", "south/content"]);
    expect(questions).toEqual([]);

    await askAssistant(page, "Какую ставку предложил банк?");
    await expect(log.locator(".helper-bubble").last()).toContainText("Ответ на отдельный вопрос заявки.");
    await askAssistant(page, "Вернёмся к выписке, которую я просил проверить. За какой она период?");
    await expect(log.locator(".helper-bubble").last()).toContainText("В документе указан период 2026-10-01 — 2026-10-31");
    expect(reads.slice(4)).toEqual(["south/analysis", "south/content"]);
    expect(questions).toEqual(["Какую ставку предложил банк?"]);
    const beforeSwitch = reads.length;

    const receipt = "Банк уже получил выписку и успел её проверить или файл пока просто лежит в заявке?";
    await askAssistant(page, receipt);
    await expect(log.locator(".helper-bubble").last()).toContainText("Ответ на отдельный вопрос заявки.");
    expect(questions.at(-1)).toBe(receipt);
    expect(reads.length).toBe(beforeSwitch);

    await askAssistant(page, "Проверь только выписку за сентябрь 2026 года и посчитай покрытие");
    await expect(log.getByText("Данные из Север.txt", { exact: true })).toBeVisible();
    if (process.env.VITE_ASSISTANT_ADVISOR_ENABLED !== "false") {
      await expect(log).toContainText("Ответ на отдельный вопрос заявки.");
      expect(questions.at(-1)).toBe("посчитай покрытие");
    }
    expect(reads.slice(beforeSwitch)).toEqual(["north/analysis", "north/content"]);
    const numberOfReads = reads.length;
    await askAssistant(page, "Не открывай ее");
    if (process.env.VITE_ASSISTANT_ADVISOR_ENABLED !== "false") await expect(log).toContainText("Проверка файлов пропущена");
    expect(reads.length).toBe(numberOfReads);

    await page.getByRole("button", { name: "Обновить версию" }).click();
    await expect(log).not.toContainText("Юг.txt");
    await askAssistant(page, "А за какой период?");
    await expect(log).toContainText("Ответ на отдельный вопрос заявки.");
    expect(questions.at(-1)).toBe("А за какой период?");
    expect(reads.length).toBe(numberOfReads);
    await askAssistant(page, "Проверь файл Север.txt");
    await expect(log.getByText("Данные из Север.txt", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Сменить сессию" }).click();
    await expect(log).not.toContainText("Север.txt");
    await askAssistant(page, "А за какой период?");
    await expect(log).toContainText("Ответ на отдельный вопрос заявки.");
    expect(reads.length).toBe(numberOfReads + 2);
  });
}

for (const agreements of [1, 2]) {
  test("compares a statement with the selected agreement among " + agreements + " matching uploads", async ({ page }) => {
    const reads: string[] = [];
    const questions: string[] = [];
    await page.route(url => url.pathname.startsWith("/api/"), async route => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith("/help")) {
        if (route.request().method() === "GET") return route.fulfill({ json: { context_id: "ctx", source_revision: "rev", catalog_version: "smart-credit-help-v1" } });
        questions.push(route.request().postDataJSON().question);
        return route.fulfill({ json: { blocks: [{ items: [{ text: "Предложение банка из расчёта." }] }] } });
      }
      const [, id, operation] = path.match(/\/documents\/([^/]+)\/(analysis|content)$/u) ?? [];
      expect(id).toBeTruthy();
      const index = Number(id.slice(-1));
      reads.push(index + "/" + operation);
      if (operation === "analysis") return route.fulfill({ status: 404, json: { code: "DOCUMENT_ANALYSIS_DISABLED" } });
      const text = index === 1 ? "Период: 2026-10-01 — 2026-10-31\nВсего поступлений: 75\nВсего списаний: 25" : "Сумма кредита: " + (index * 100);
      return route.fulfill({ contentType: "text/plain; charset=utf-8", body: "Валюта: RUB\n" + text });
    });
    await page.goto("/e2e/fixtures/help-panel.html?view=documents&agreements=" + agreements);
    const log = page.getByRole("log");
    const latest = () => log.locator(".helper-bubble").last();
    await askAssistant(page, "Сравни выписку за октябрь 2026 с договором Гарантия.txt");
    if (agreements === 2) {
      await expect(latest()).toContainText("Какой файл проверить?");
      await expect(latest()).toContainText("2026-11-02");
      expect(reads).toEqual([]);
      await askAssistant(page, "2");
    }
    const selected = agreements + 1;
    await expect(latest()).toContainText("Сопоставление выбранных файлов");
    await expect(latest()).toContainText("Сумма кредита — " + (selected * 100) + " ₽");
    await expect(latest()).toContainText("Поступления — 75 ₽");
    await expect(latest()).not.toContainText("Север.txt");
    expect([...reads].sort()).toEqual(["1/analysis", "1/content", selected + "/analysis", selected + "/content"].sort());
    await askAssistant(page, "Проверь Юг.txt");
    await expect(latest()).toContainText("Данные из Юг.txt");
    await askAssistant(page, "а сумма?");
    await expect(latest()).toContainText("В документе несколько денежных показателей");
    await askAssistant(page, "поступления");
    await expect(latest()).toContainText("Поступления — 75 ₽");
    await askAssistant(page, "за какой месяц?");
    await expect(latest()).toContainText("В документе указан период 2026-10-01 — 2026-10-31");
    const beforeOffer = reads.length;
    await askAssistant(page, "А сумма предложения банка?");
    await expect(latest()).toContainText("Предложение банка из расчёта.");
    expect(questions).toEqual(["А сумма предложения банка?"]);
    expect(reads.length).toBe(beforeOffer);
    if (process.env.VITE_ASSISTANT_ADVISOR_ENABLED !== "false") {
      await askAssistant(page, "Проверь выписку и скажи, сколько банк предложил");
      await expect(latest()).toContainText("Какой файл проверить?");
      await expect(latest()).toContainText("Предложение банка из расчёта.");
      expect(questions.at(-1)).toBe("сколько банк предложил");
      expect(reads.length).toBe(beforeOffer);
    }
  });
}
