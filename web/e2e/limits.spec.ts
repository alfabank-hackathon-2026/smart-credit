import { expect, test } from "@playwright/test";
import { DEMO, codePoints, loginAs, trackProblems } from "./support";

test("catalog filters can be removed individually or together while retaining other URL parameters", async ({ page }) => {
  await loginAs(page, DEMO.client);
  await page.goto("/cabinet/products?purpose=EQUIPMENT&term=12&amount=1600000&source=cabinet");
  const calculator = page.getByRole("region", { name: "Параметры кредита" });
  await expect(calculator.getByText("Подходит один продукт")).toBeVisible();
  await calculator.getByRole("button", { name: /Снять фильтр.*Цель кредита/i }).click();
  await expect(calculator.getByRole("combobox", { name: "Цель кредита" })).toBeFocused();
  await expect(calculator.getByText("Подходит 2 продукта")).toBeVisible();
  await expect(calculator.getByLabel("Срок, месяцев")).toHaveValue("12");
  await expect(calculator.getByRole("button", { name: /Снять фильтр.*Сумма/i })).toBeVisible();
  await calculator.getByRole("button", { name: "Сбросить фильтры" }).click();
  await expect(calculator.getByLabel("Сумма", { exact: true })).toHaveValue("");
  await expect(calculator.getByLabel("Срок, месяцев")).toHaveValue("");
  await expect(calculator.getByRole("button", { name: /Снять фильтр/i })).toHaveCount(0);
  await expect(page).toHaveURL(/\/cabinet\/products\?source=cabinet$/);
});

test.describe("лимиты полей", () => {
  test("название компании: 256 символов, эмодзи считаются одним символом", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/company");
    const name = page.locator("#name");

    await name.fill("Ф".repeat(300));
    expect(codePoints(await name.inputValue())).toBe(256);

    await name.fill("😀".repeat(300));
    expect(codePoints(await name.inputValue())).toBe(256);

    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("ИНН ООО: десятая цифра принимается, одиннадцатая отклоняется с пояснением", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/company");
    const inn = page.locator("#inn");
    await inn.fill("7707083893");
    await inn.press("1");
    await expect(inn).toHaveValue("7707083893");
    await expect(page.getByText("Введите не более 10 цифр")).toBeVisible();
  });

  test("ОКВЭД: 16 символов, семнадцатый отклоняется", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/company");
    const okved = page.locator("#okved");
    await okved.fill("10.71");
    for (const char of "123456789012") await okved.press(char);
    await expect(okved).toHaveValue("10.7112345678901");
    await okved.press("2");
    await expect(okved).toHaveValue("10.7112345678901");
    await expect(page.getByText("Допустимо не более 16 символов")).toBeVisible();
  });

  test("пояснение цели: длинный текст обрезается до 1000 символов, а не отправляется целиком", async ({ page }) => {
    const problems = trackProblems(page);
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/assistance");
    const description = page.locator("#help-description");
    await description.fill("а".repeat(1500));
    expect(codePoints(await description.inputValue())).toBe(1000);
    await description.fill("😀".repeat(1200));
    expect(codePoints(await description.inputValue())).toBe(1000);
    expect(problems, problems.join("\n")).toEqual([]);
  });

  test("сумма: слишком длинный ввод отклоняется, а не превращается в другое число", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/products");
    const amount = page.locator("#calc-amount");
    await amount.fill("1000000");
    await amount.fill("1234567890123456789012345");
    await expect(page.getByText("Сумма слишком большая. Значение не изменено.")).toBeVisible();
    // the previous valid value stays, the overlong edit is not parsed into a different amount
    await expect(amount).toHaveValue("1000000");
  });

  test("срок ограничен диапазоном каталога при наборе и вставке", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/products");
    const term = page.locator("#calc-term");

    await term.fill("abc");
    await expect(page.getByText("Введите только цифры. Значение не изменено.")).toBeVisible();
    await term.fill("3");
    await term.press("7");
    await expect(term).toHaveValue("3");
    await expect(page.getByText("Максимальный срок — 36 мес. Значение не изменено.")).toBeVisible();
    await term.press("6");
    await expect(term).toHaveValue("36");
    await term.fill("73");
    await expect(term).toHaveValue("36");
    await expect(page).toHaveURL(/term=36/);
    await term.fill("24");
    await term.press("1");
    await expect(term).toHaveValue("24");
    await expect(page.getByText("Максимальный срок — 36 мес. Значение не изменено.")).toBeVisible();

    await term.fill("12");
    await term.fill("12345678901");
    await expect(term).toHaveValue("12");
    await expect(page.getByText("Максимальный срок — 36 мес. Значение не изменено.")).toBeVisible();

    await page.goto("/cabinet/products?term=73");
    await expect(term).toHaveValue("");
  });

  test("вставка из нескольких строк не склеивает сумму и срок", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/products");
    const amount = page.locator("#calc-amount");
    const term = page.locator("#calc-term");
    const paste = (input: typeof amount, value: string) => input.evaluate((element, text) => {
      const clipboardData = new DataTransfer();
      clipboardData.setData("text/plain", text);
      return element.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
    }, value);

    await amount.fill("1000000");
    expect(await paste(amount, "200\n000")).toBe(false);
    await expect(amount).toHaveValue("1000000");
    await expect(page.getByText("Вставьте сумму одной строкой.")).toBeVisible();

    expect(await paste(amount, "200 000,50 ₽")).toBe(true);
    await amount.fill("200 000,50 ₽");
    await amount.blur();
    await expect(amount).toHaveValue("200 000,50");

    await term.fill("12");
    expect(await paste(term, "2\n4")).toBe(false);
    await expect(term).toHaveValue("12");
    await expect(page.getByText("Вставьте значение одной строкой.")).toBeVisible();
  });

  test("слишком большие положительные числа получают ошибку диапазона", async ({ page }) => {
    await loginAs(page, DEMO.client);
    await page.goto("/cabinet/products");
    await page.getByRole("button", { name: "Оформить заявку" }).first().waitFor();
    const catalogAmount = page.locator("#calc-amount");
    const oversizedAmount = "1" + "0".repeat(23);
    await catalogAmount.fill(oversizedAmount);
    await catalogAmount.press("End");
    await catalogAmount.press("1");
    await expect(catalogAmount).toHaveValue(oversizedAmount);
    await expect(page.locator("#calc-amount-note")).toContainText("Максимальная сумма в каталоге");
    await expect(page.locator("#calc-amount-paste-note")).toHaveCount(0);

    await page.goto("/cabinet/assistance");
    const amount = page.locator("#help-amount");
    await amount.fill(oversizedAmount);
    await expect(page.locator("#help-amount-note")).toContainText("Сумма слишком большая");
    await amount.press("End");
    await amount.press("1");
    await expect(amount).toHaveValue(oversizedAmount);
    await expect(page.locator("#help-amount-paste-note")).toHaveCount(0);
    await expect(page.locator("#help-amount-note")).toContainText("Сумма слишком большая");
    await amount.fill("1000000");
    await expect(page.locator("#help-amount-note")).toHaveCount(0);
    const term = page.locator("#help-term");
    await term.fill("369");
    await expect(page.locator("#help-term-note")).toContainText("Укажите срок от 1 до 120 месяцев.");
    await term.fill("369999999");
    await expect(term).toHaveValue("369");
    await expect(page.locator("#help-term-limit-note")).toHaveCount(0);
    await term.fill("120");
    await expect(page.locator("#help-term-note")).toHaveCount(0);
  });
});
