import { askAssistant } from "./support";
import { expect, test } from "@playwright/test";

for (const audience of ["client", "analyst"] as const) {
  test(`${audience}: help response keeps useful warnings and role-appropriate details`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.route(/\/api\/.*\/help(?:\?.*)?$/, async route => {
      if (route.request().method() === "POST") {
        expect(route.request().postDataJSON().detail).toBe(audience === "client" ? "CONCISE" : "DETAILED");
      }
      const body = route.request().method() === "GET" ? {
        context_id: "context-test", source_revision: "r1", catalog_version: "smart-credit-help-v1", targets: [], statements: [], actions: [],
      } : {
        source: "RESPONSE_SOURCE_TEMPLATE", blocks: [
          { kind: "BLOCK_KIND_DETAILS", items: [{ statement_id: "next-step", text: "Ожидайте решения банка." }] },
          { kind: "BLOCK_KIND_LIMITATIONS", items: [{ statement_id: "document-warning", text: "Документ загружен, но ещё не проверен." }] },
        ], evidence: [{ id: "ev1", label: "Следующий шаг", source_ref: "snapshot:r1" },
          { id: "rule:APP.DRAFT.SUBMISSION@1", label: "База знаний · Черновик · v1", source_ref: "rule:APP.DRAFT.SUBMISSION@1" }],
      };
      await route.fulfill({ json: body });
    });
    await page.goto(`/e2e/fixtures/help-panel.html?audience=${audience}`);
    await askAssistant(page, "Что делать дальше?");
    await expect(page.getByText("Ожидайте решения банка.", { exact: true })).toBeVisible();
    await expect(page.getByText("Документ загружен, но ещё не проверен.", { exact: true })).toBeVisible();
    await expect(page.getByText(/База знаний/)).toHaveCount(0);
    await expect(page.getByText("Ответ по шаблону банка", { exact: true })).toHaveCount(0);
    if (audience === "client") {
      await expect(page.getByText("На чём основан ответ", { exact: true })).toHaveCount(0);
      await expect(page.getByRole("combobox", { name: "Подробность ответа" })).toHaveCount(0);
      await page.screenshot({ path: "/tmp/smart-credit-client-help.png", fullPage: true });
    } else {
      await expect(page.getByText("На чём основан ответ", { exact: true })).toBeVisible();
    }
    expect(await page.locator("body").evaluate(el => el.scrollWidth)).toBeLessThanOrEqual(390);
  });
}

for (const mode of ["STAGED", "ALL_NOW"] as const) {
  test(`purchase ${mode}: confirmed needs reach the explicit coverage calculation`, async ({ page }) => {
    const total = 500000000, first = mode === "ALL_NOW" ? total : 280000000;
    await page.route("**/api/**/assessment-input", route => route.fulfill({ json: { version:42, assessment_input:{schema_version:1,preferences:{purchase_need:{total_kopecks:total,required_now_kopecks:first,own_funds_kopecks:0,mode,confirmed:true}}}} }));
    let calculations = 0;
    await page.route("**/api/**/credit-guidance", route => {
      const request = route.request().postDataJSON();
      expect(request.version).toBe(42);
      expect(request.budget).toEqual({total_kopecks:total,required_now_kopecks:first,own_funds_kopecks:0});
      calculations++;
      return route.fulfill({ json:{source:"rules",coverage:{offer_amount_kopecks:300000000,first_gap_kopecks:mode === "ALL_NOW" ? 200000000 : 0,total_gap_kopecks:200000000,action:mode === "ALL_NOW" ? "DISCUSS_GAP" : "FUND_FIRST_STAGE"}} });
    });
    await page.goto("/e2e/fixtures/help-panel.html?view=purchase");
    await page.getByText("Хватит ли кредита на закупку?",{exact:true}).click();
    await expect(page.locator("#purchase-own")).toHaveValue("0");
    expect(calculations).toBe(0);
    await page.getByRole("button",{name:"Проверить покрытие расходов",exact:true}).click();
    await expect(page.getByText(mode === "ALL_NOW" ? "На обязательную часть сейчас не хватает. Обсудите сумму с банком или уточните, какие расходы можно перенести." : "На обязательную часть сейчас хватает. На остальную закупку потребуется дополнительное финансирование.",{exact:true})).toBeVisible();
    expect(calculations).toBe(1);
  });
}

test("invalid purchase edits block sending and only a valid explicit save releases it", async ({ page }) => {
 const initial={schema_version:1,preferences:{priority:"KEEP_AMOUNT",purchase_need:{total_kopecks:500000000,required_now_kopecks:280000000,own_funds_kopecks:0,mode:"STAGED",confirmed:true}}};
 let writes=0;
 await page.route("**/api/**/assessment-input", async route=>{
  if(route.request().method()==="GET") return route.fulfill({json:{version:42,assessment_input:initial}});
  writes++;
  expect(route.request().headers()["if-match"]).toBe('"42"');
  const input=route.request().postDataJSON();
  expect(input.preferences.purchase_need).toEqual({...initial.preferences.purchase_need,required_now_kopecks:290000000});
  return route.fulfill({json:{version:43,assessment_input:input}});
 });
 await page.goto("/e2e/fixtures/help-panel.html?view=preferences");
 await page.getByText("Расходы бизнеса и достаточность финансирования",{exact:true}).click();
 const send=page.getByRole("button",{name:"Отправить ответ банку",exact:true});
 await expect(send).toBeEnabled();
 await page.locator("#need-total").fill("100");
 await expect(page.getByRole("alert")).toContainText("Проверьте стоимость");
 await expect(send).toBeDisabled();
 expect(writes).toBe(0);
 await page.locator("#need-total").fill("5000000");
 await page.locator("#need-first").fill("2900000");
 await page.getByRole("checkbox",{name:"Подтверждаю суммы и возможность указанного порядка закупки"}).check();
 await page.getByRole("button",{name:"Сохранить потребность",exact:true}).click();
 await expect(send).toBeEnabled();
 expect(writes).toBe(1);
});


test("assistant opens the exact application form before the company profile fallback", async ({page})=>{
 await page.route(/\/api\/.*\/help(?:\?.*)?$/,route=>route.fulfill({json:route.request().method()==="GET" ? {
  context_id:"context-test",source_revision:"r1",catalog_version:"smart-credit-help-v1",targets:[],statements:[],actions:[]
 } : {
  source:"RESPONSE_SOURCE_MODEL",blocks:[{kind:"BLOCK_KIND_DETAILS",items:[{text:"Продолжите заполнение анкеты."}]}],
  actions:[{id:"open-application",kind:"ACTION_KIND_OPEN_PROFILE",target_id:"application",label:"Открыть анкету заявки"}]
 }}));
 await page.goto("/e2e/fixtures/help-panel.html?view=navigation");
 await askAssistant(page, "Что делать дальше?");
 await page.getByRole("button",{name:"Открыть анкету заявки",exact:true}).click();
 await expect(page.locator("#help-target-application")).toBeFocused();
 await expect(page.getByText("Профиль компании не открывался",{exact:true})).toBeVisible();
});

test("a delayed picker from the previous application is discarded", async ({ page }) => {
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const first = "11111111-1111-4111-8111-111111111111";
  await page.route(url => url.pathname.endsWith("/help"), async route => {
    const old = route.request().url().includes(first);
    if (old) await gate;
    await route.fulfill({ json: {
      context_id: old ? "first" : "second", source_revision: "r1", catalog_version: "smart-credit-help-v1",
      targets: [{ id: "requirement:one", kind:"TARGET_KIND_REQUIREMENT", label: old ? "Прежнее требование" : "Текущее требование" }],
    } });
  });
  await page.goto("/e2e/fixtures/help-panel.html?view=switch");
  const started = page.waitForRequest(req => req.url().includes(first) && req.url().includes("/help?"));
  await askAssistant(page, "Объясните требование банка");
  await started;
  await page.getByRole("button", { name:"Другая заявка" }).click();
  release();
  await askAssistant(page, "Объясните требование банка");
  await expect(page.getByText("Текущее требование")).toBeVisible();
  await expect(page.getByText("Прежнее требование")).toHaveCount(0);
});

test("a description without amounts cannot silently reuse the last confirmed purchase", async ({ page }) => {
  await page.route("**/assessment-input", route => route.fulfill({ json: { version: 42, assessment_input: {
    schema_version: 1, preferences: { purchase_need: { confirmed: true, mode: "STAGED", total_kopecks: 500000000, required_now_kopecks: 280000000, own_funds_kopecks: 0 } },
  } } }));
  const requests: unknown[] = [];
  await page.route("**/credit-guidance", route => {
    requests.push(route.request().postDataJSON());
    return route.fulfill({ json: { source: "rules", suggestion: {} } });
  });
  await page.goto("/e2e/fixtures/help-panel.html?view=purchase");
  await page.getByText("Хватит ли кредита на закупку?").click();
  const calculate = page.getByRole("button", { name: "Проверить покрытие расходов" });
  await expect(calculate).toBeEnabled();
  await page.getByLabel("Опишите закупку").fill("Станок сейчас, линия позже");
  await page.getByRole("button", { name: "Заполнить суммы из описания" }).click();
  await expect(page.getByRole("status")).toContainText("не нашлись суммы");
  await expect(calculate).toBeDisabled();
  await expect(page.getByLabel("Вся закупка", { exact: true })).toHaveValue("");
  await expect(page.getByLabel("Расходы, которые нужны сейчас")).toHaveValue("");
  expect(requests).toHaveLength(1);
  expect(requests[0]).not.toHaveProperty("budget");
});
