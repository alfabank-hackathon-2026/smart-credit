import { askAssistant } from "./support";
import { expect, test } from "@playwright/test";
import { DEMO, loginAs, trackProblems } from "./support";

test.describe("кабинеты: страницы и изоляция ролей", () => {
  for (const user of [DEMO.client, DEMO.analyst, DEMO.agent]) {
    test(`кнопка чата закреплена справа снизу в кабинете ${user}`, async ({ page }) => {
      const launcher = page.getByRole("button", { name: "Помощник", exact: true });
      await loginAs(page, user);
      for (const width of [1280, 375]) {
        await page.setViewportSize({ width, height: 800 });
        await expect(launcher).toHaveCount(1);
        await expect(launcher).toHaveCSS("position", "fixed");
        const box = (await launcher.boundingBox())!;
        const inset = width > 720 ? 24 : 16;
        expect(width - box.x - box.width).toBeCloseTo(inset);
        expect(800 - box.y - box.height).toBeCloseTo(inset);
        await launcher.click();
        const dialog = page.getByRole("dialog", { name: "Помощник" });
        await expect(dialog).toBeInViewport({ ratio: 1 });
        await askAssistant(dialog, "Какая сегодня погода?");
        await expect(dialog.getByRole("log").getByText(/Я могу подсказать|Я помогаю/u).last()).toBeVisible();
        const shortcut = dialog.getByRole("group", { name: "Быстрые вопросы" }).getByRole("button").first();
        const prompt = await shortcut.innerText();
        const input = dialog.getByRole("textbox", { name: "Свой вопрос" });
        await input.fill("Мой черновик");
        await shortcut.press("Enter");
        await expect(dialog.locator(".helper-own").last()).toContainText(prompt);
        await expect(input).toHaveValue("Мой черновик");
        await expect(dialog.getByRole("log").getByRole("link").last()).toBeVisible();
        await page.keyboard.press("Escape");
        await expect(dialog).toBeHidden();
        await expect(launcher).toBeFocused();
      }
    });
  }

  test("чат различает открытие мышью и с клавиатуры", async ({ page }) => {
    await loginAs(page, DEMO.client);
    const launcher = page.getByRole("button", { name: "Помощник", exact: true });
    const close = page.getByRole("dialog", { name: "Помощник" }).getByRole("button", { name: "Закрыть", exact: true });
    await launcher.click();
    await expect(close).toBeFocused();
    await expect(close).toHaveCSS("outline-style", "none");
    await close.click();
    await expect(launcher).toBeFocused();
    await expect(launcher).toHaveCSS("outline-style", "none");

    await page.keyboard.press("Shift+Tab");
    await page.keyboard.press("Tab");
    await expect(launcher).toBeFocused();
    await expect(launcher).toHaveCSS("outline-style", "solid");
    await launcher.press("Enter");
    await expect(close).toBeFocused();
    await expect(close).toHaveCSS("outline-style", "solid");
    await page.keyboard.press("Escape");
    await expect(launcher).toBeFocused();
    await expect(launcher).toHaveCSS("outline-style", "solid");
  });

  for (const [user, sections] of [
    [DEMO.client, [
      ["/cabinet/company", "Где проверить реквизиты компании?", "Налоги"],
      ["/cabinet/products", "Как сравнить условия кредитов?", "Подробнее"],
      ["/cabinet/partner-invitation", "Как открыть приглашение?", "Проверить приглашение"],
      ["/cabinet/loans", "Где посмотреть выданный кредит?", "карточка обслуживания"],
    ]],
    [DEMO.agent, [
      ["/agent/wallet", "Как открыть квитанцию по сделке?", "идентификатор дела"],
      ["/agent/coins", "Можно ли перевести монеты в рубли?", "условные начисления"],
    ]],
    [DEMO.analyst, [["/bank/loans", "Где посмотреть выданный кредит?", "карточка обслуживания"]]],
  ] as const) {
    test(`вопросы помощника соответствуют открытому разделу: ${user}`, async ({ page }) => {
      await loginAs(page, user);
      for (const [path, question, answer] of sections) {
        await page.goto(path);
        await page.getByRole("button", { name: "Помощник", exact: true }).click();
        const dialog = page.getByRole("dialog", { name: "Помощник" });
        await dialog.getByRole("button", { name: question, exact: true }).click();
        await expect(dialog.getByRole("log")).toContainText(answer);
      }
    });
  }

  test("вход имеет основную область, а все разделы доступны на узком экране с клавиатуры", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 800 });
    await page.goto("/login");
    await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toBeVisible();
    await loginAs(page, DEMO.client);

    const nav = page.getByRole("navigation", { name: "Разделы" });
    expect(await nav.evaluate((element) => element.scrollWidth)).toBeLessThanOrEqual(await nav.evaluate((element) => element.clientWidth));
    const company = nav.getByRole("link", { name: "Компания" });
    await company.focus();
    await company.press("Enter");
    await expect(page.getByRole("heading", { level: 1, name: "Сведения о бизнесе" })).toBeVisible();
    await expect(page.getByRole("main")).toBeFocused();
    await expect(page.getByRole("main")).toHaveCSS("outline-style", "none");
    await page.keyboard.press("Tab");
    await expect(page.locator("main :focus-visible")).toHaveCSS("outline-style", "solid");
  });

  test("условия продукта можно раскрыть с клавиатуры отдельно от оформления заявки", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/products");
    const card = page.getByRole("article").first();
    const details = card.getByRole("button", { name: "Подробнее" });
    const documents = card.getByText("Документы", { exact: true });
    await expect(documents).toBeHidden();
    await details.focus();
    await details.press("Enter");
    const collapse = card.getByRole("button", { name: "Свернуть" });
    await expect(collapse).toHaveAttribute("aria-expanded", "true");
    await expect(documents).toBeVisible();
    await collapse.press("Space");
    await expect(documents).toBeHidden();
    await expect(page).toHaveURL(/\/cabinet\/products$/);
  });

  test("клиент открывает все разделы без ошибок консоли и сети", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.client);

    for (const [route, heading] of [
      ["/cabinet", "Мои заявки"],
      ["/cabinet/products", "Подобрать кредит"],
      ["/cabinet/company", "Сведения о бизнесе"],
      ["/cabinet/loans", "Мои кредиты"],
    ] as const) {
      await page.goto(route);
      await expect(page.getByRole("heading", { level: 1, name: heading })).toBeVisible();
    }

    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("помощь агента доступна отдельно от самостоятельной заявки", async ({ page }) => {
    await loginAs(page, DEMO.clientWarehouse);
    const nav = page.getByRole("navigation", { name: "Разделы" });
    await expect(nav.getByRole("link")).toHaveText(["Мои заявки", "Мои кредиты", "Подобрать кредит", "Помощь агента", "Компания"]);
    const main = page.getByRole("main");
    await nav.getByRole("link", { name: "Помощь агента", exact: true }).click();
    await expect(page).toHaveURL(/\/cabinet\/assistance$/);
    await expect(main.getByRole("heading", { level: 1, name: "Помогите подобрать кредит" })).toBeVisible();
    await expect(main.getByLabel("Разрешаю агенту работать с этим запросом")).not.toBeChecked();
    await expect(main.getByRole("button", { name: "Запросить помощь" })).toBeDisabled();
    await nav.getByRole("link", { name: "Мои заявки" }).click();
    await main.getByRole("link", { name: /На рассмотрении/ }).first().click();
    await expect(main.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(main.getByText(/сопровождени/iu)).toHaveCount(0);

    await nav.getByRole("link", { name: "Подобрать кредит" }).click();
    await expect(main.getByRole("link", { name: "Помогите подобрать кредит" })).toHaveCount(0);
    await main.getByRole("button", { name: "Оформить заявку" }).first().click();
    await expect(main.getByRole("heading", { name: "Заявка на кредит" })).toBeVisible();
    await expect(main.getByRole("button", { name: "Помогите подобрать кредит" })).toHaveCount(0);
  });

  test("аналитик видит очередь и открывает дело", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.analyst);
    await expect(page.getByRole("heading", { level: 1, name: "Очередь дел" })).toBeVisible();

    await page.getByRole("link", { name: /Балтийский склад/ }).first().click();
    await expect(page).toHaveURL(/\/bank\/cases\//);
    await page.getByRole("button", { name: "Помощник", exact: true }).click();
    const chat = page.getByRole("dialog", { name: "Помощник" });
    await askAssistant(chat, "Какой статус дела и какая сумма запрошена?");
    await expect(chat.getByRole("log")).toContainText("Статус дела");
    await expect(chat.getByRole("log")).toContainText("Запрошенная сумма");
    await askAssistant(chat, "Какая сейчас погода?");
    await expect(chat.getByRole("log")).toContainText("Я могу помочь с заявкой");

    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("агент видит свой кабинет", async ({ page }) => {
    const problems = trackProblems(page);
    await page.setViewportSize({ width: 320, height: 800 });
    await loginAs(page, DEMO.agent);
    await expect(page.getByRole("heading", { level: 1, name: "Дела агентства" })).toBeVisible();
    const wallet = page.getByRole("banner").getByRole("link", { name: "Кошелёк · ₽" });
    await expect(wallet).toBeVisible();
    const nav = page.getByRole("navigation", { name: "Разделы" });
    const walletBounds = (await wallet.boundingBox())!;
    const navBounds = (await nav.boundingBox())!;
    expect(walletBounds.y + walletBounds.height).toBeLessThanOrEqual(navBounds.y);
    await wallet.click();
    await expect(page.getByRole("heading", { name: "Рублёвый кошелёк" })).toBeVisible();
    await page.getByRole("link", { name: "Исторические монеты" }).click();
    await expect(page.getByRole("heading", { name: "Монеты прежней программы", exact: true })).toBeVisible();
    await expect(page.getByText(/Они не переводятся в рубли и не входят в рублёвый кошелёк/)).toBeVisible();
    const coins = page.getByRole("button", { name: /^Исторические монеты/ });
    await expect(coins).toHaveText("0");
    await coins.click();
    const history = page.getByRole("dialog", { name: "Исторические начисления монет" });
    await expect(history.getByText("Начислений пока нет.")).toBeVisible();
    await history.getByRole("button", { name: "Закрыть" }).click();
    await expect(history).toBeHidden();
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320);
    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("чужая роль не открывает раздел: клиента уводит из банка, агента — из кабинета клиента", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/bank");
    await expect(page).toHaveURL(/\/cabinet$/);

    await page.getByRole("button", { name: "Выйти" }).click();
    await expect(page).toHaveURL(/\/login/);
    await loginAs(page, DEMO.agent);
    await page.goto("/cabinet");
    await expect(page).toHaveURL(/\/agent\/portfolio$/);
    await page.goto("/bank");
    await expect(page).toHaveURL(/\/agent\/portfolio$/);
  });
});
