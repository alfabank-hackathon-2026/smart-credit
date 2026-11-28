import { expect, test } from "@playwright/test";
import { askAssistant } from "./support";

test("demo assistant resolves a document and reports that only its metadata exists", async ({ page }) => {
  await page.goto("/e2e/fixtures/help-panel.html?view=documents&audience=client");
  const log = page.getByRole("log");
  await askAssistant(page, "Проверь только выписку за октябрь 2026 года");
  await expect(log).toContainText("Юг.txt");
  await expect(log).toContainText("В демоверсии сохранены только сведения о файле. Содержимое проверить нельзя.");
  await expect(log).not.toContainText("Север.txt");
  await expect(log.getByLabel("Результат проверки документов")).toHaveCount(0);
});
