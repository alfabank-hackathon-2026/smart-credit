import { expect, test, type Page } from "@playwright/test";

const key = "scenario-state:dossier";
async function issue(page: Page) {
  await page.goto("/demo/dossier/start");
  await expect(page.getByRole("button", { name: "Отправить заявку в банк" })).toBeVisible();
  // Restore a pending invitation issued by an earlier version of the demo.
  const token = await page.evaluate(key => {
    const state = JSON.parse(localStorage.getItem(key)!);
    const c = state.partnerCases[0];
    const id = crypto.randomUUID();
    const token = crypto.randomUUID();
    c.invitation = { invitation_token: token, invitation: {
      id, case_id: c.item.id, version: 1, dossier_version: c.dossier.version, status: "PENDING",
      expires_at: new Date(Date.now() + 86400000).toISOString(),
    } };
    c.item.invitation_id = id;
    c.item.status = "AWAITING_CLIENT";
    localStorage.setItem(key, JSON.stringify(state));
    return token;
  }, key);
  return new URL("/demo/dossier/cabinet/partner-invitation#" + token, page.url()).href;
}
async function snapshot(page: Page) {
  return page.evaluate(key => JSON.parse(localStorage.getItem(key)!), key);
}

for (const newTab of [false, true]) {
  test(`скопированная ссылка: ${newTab ? "новая" : "текущая"} вкладка, просмотр старой папки после обновления`, async ({ page, context }) => {
    const link = await issue(page);
    const before = await snapshot(page);
    const c = before.partnerCases.find((c: any) => c.invitation);
    const director = newTab ? await context.newPage() : page;
    await director.goto(link);
    await expect(director).toHaveURL(new RegExp(c.invitation.invitation.id));
    const confirm = director.getByRole("button", { name: "Подтвердить и передать папку банку" });
    await expect(confirm).toHaveCount(0);
    await expect(director.getByRole("heading", { level: 1 })).toContainText(c.item.company_name);
    await expect(director.getByRole("button", { name: "Проверить приглашение" })).toHaveCount(0);
    for (const doc of c.dossier.documents) {
      await expect(director.getByRole("button", { name: `Скачать ${doc.file_name}`, exact: true })).toBeVisible();
    }
    await director.reload();
    await expect(confirm).toHaveCount(0);
    await director.goto(link);
    await expect(confirm).toHaveCount(0);
    expect(await snapshot(director)).toEqual(before);
    if (newTab) {
      // The agent keeps its own session and cannot overwrite the client's changes.
      await page.reload();
      await expect(page.getByRole("heading", { level: 1 })).toContainText(c.item.company_name);
      await expect(page).toHaveURL(/\/agent\/portfolio\//);
    }
    await expect(director.getByText(/Подтверждать передачу папки не требуется/)).toBeVisible();
    expect((await snapshot(director)).apps).toHaveLength(0);
    if (newTab) {
      await page.getByRole("button", { name: "Отправить заявку в банк" }).click();
      await expect(page.getByRole("heading", { name: "Заявка в банке" })).toBeVisible();
      await director.goto(link);
      await expect(director.getByRole("link", { name: "Открыть заявку и запросы банка" })).toBeVisible();
      expect((await snapshot(director)).apps).toHaveLength(1);
    }
  });
}

for (const invalid of ["unknown", "malformed", "missing", "REVOKED", "EXPIRED", "expired-date", "old-version", "reissued", "reset"]) {
  test(`невалидная ссылка: ${invalid}`, async ({ page, context }) => {
    let link = await issue(page);
    if (invalid === "unknown") link = link.split("#")[0] + "#unknown";
    else if (invalid === "malformed") link = link.split("#")[0] + "#%ZZ";
    else if (invalid === "missing") link = link.split("#")[0];
    else if (invalid === "reset") {
      await page.goto("/demo/dossier/start");
      await expect(page.getByRole("button", { name: "Отправить заявку в банк" })).toBeVisible();
    } else await page.evaluate(({ key, invalid }) => {
      const state = JSON.parse(localStorage.getItem(key)!);
      const c = state.partnerCases.find((c: any) => c.invitation);
      if (invalid === "expired-date") c.invitation.invitation.expires_at = "2000-01-01T00:00:00Z";
      else if (invalid === "old-version") c.dossier.version++;
      else if (invalid === "reissued") c.invitation.invitation_token = "replacement-token";
      else c.invitation.invitation.status = invalid;
      localStorage.setItem(key, JSON.stringify(state));
    }, { key, invalid });
    const before = await snapshot(page);
    const tab = await context.newPage();
    await tab.goto(link);
    await expect(tab.getByRole("alert")).toContainText("Приглашение недействительно, отозвано или устарело");
    await expect(tab.getByRole("button", { name: "Подтвердить и передать папку банку" })).toHaveCount(0);
    expect(await snapshot(tab)).toEqual(before);
    expect(await tab.evaluate(key => sessionStorage.getItem(key + ":session"), key)).toBeNull();
    await tab.reload();
    await expect(tab.getByRole("alert")).toBeVisible();
  });
}

test("токен выбирает папку и клиента по приглашению, а не focusId сценария", async ({ page }) => {
  const link = await issue(page);
  const expected = await page.evaluate(key => {
    const state = JSON.parse(localStorage.getItem(key)!);
    const original = state.partnerCases[0];
    const invited = structuredClone(original);
    invited.item.id = crypto.randomUUID();
    invited.item.company_name = "ООО «Уральская мастерская»";
    invited.prospect.details = { company_name: invited.item.company_name, inn: "6671160003" };
    invited.invitation.invitation.id = crypto.randomUUID();
    invited.invitation.invitation.case_id = invited.item.id;
    original.invitation = undefined;
    state.partnerCases.push(invited);
    localStorage.setItem(key, JSON.stringify(state));
    return invited;
  }, key);
  await page.goto(link);
  await expect(page).toHaveURL(new RegExp(expected.invitation.invitation.id));
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Уральская мастерская");
  expect(await page.evaluate(key => sessionStorage.getItem(key + ":session"), key)).toBe("30000000-0000-4000-8000-0000000000a4");
});
