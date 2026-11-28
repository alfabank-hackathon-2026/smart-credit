// Run against the isolated assessment smoke. Credentials are read from stdin only.
import { fileURLToPath } from "node:url";
import { join } from "node:path";
import { createServer } from "vite";
import { chromium, expect } from "@playwright/test";

let input = "";
for await (const chunk of process.stdin) input += chunk;
const { applicationId, draftId, clientGateway, bankGateway, clientToken, analystToken, evidenceDir } = JSON.parse(input);
for (const value of [applicationId, draftId]) {
  if (!/^[\da-f-]{36}$/iu.test(value)) throw Error("Expected isolated application IDs");
}
for (const value of [clientGateway, bankGateway]) {
  const endpoint = new URL(value);
  if (endpoint.protocol !== "http:" || !["127.0.0.1", "localhost"].includes(endpoint.hostname) || endpoint.username || endpoint.password) throw Error("Expected local smoke gateways");
}
if (!clientToken || !analystToken) throw Error("Missing smoke sessions");

const root = fileURLToPath(new URL("../", import.meta.url));
let server, browser, step = "start";
let contentReads = 0, mutations = 0;
const observations = {};
try {
  server = await createServer({
    root, logLevel: "error", mode: "development",
    define: { "import.meta.env.VITE_API_MOCK": JSON.stringify("false") },
    server: { host: "127.0.0.1", port: 0, proxy: { "/api/backoffice": bankGateway, "/api": clientGateway } },
  });
  await server.listen();
  const baseURL = "http://127.0.0.1:" + server.httpServer.address().port;
  browser = await chromium.launch({ channel: "chrome" });
  async function authenticatedPage(token) {
    const ctx = await browser.newContext({ baseURL, reducedMotion: "reduce" });
    const page = await ctx.newPage();
    await page.route("**/api/**", route => {
      const req = route.request(), path = new URL(req.url()).pathname;
      if (path === "/api/auth/refresh") return route.fulfill({ json: { access_token: token } });
      if (path.endsWith("/content")) { contentReads++; return route.abort(); }
      if (req.method() !== "GET" && !(req.method() === "POST" && path.endsWith("/help"))) {
        mutations++;
        return route.abort();
      }
      return route.continue();
    });
    return page;
  }

  step = "client field guidance";
  const client = await authenticatedPage(clientToken);
  await client.goto("/cabinet/applications/" + draftId);
  const navigationStarted = performance.now();
  await client.getByRole("button", { name: "Помощник", exact: true }).click();
  await client.getByRole("textbox", { name: "Свой вопрос" }).fill("Что делать дальше");
  await client.getByRole("button", { name: "Отправить", exact: true }).click();
  const fieldLink = client.getByRole("log").getByRole("link").first();
  observations.clientHint = (await fieldLink.innerText()).trim();
  await fieldLink.click();
  const focused = client.locator("[data-assistant-focus]");
  await expect(focused).toBeFocused();
  await expect(focused).toHaveAttribute("id", "amount");
  await expect(focused).toBeEditable();
  observations.clientField = await focused.getAttribute("id");
  observations.clientFieldFocused = true;
  observations.navigationMs = Math.round(performance.now() - navigationStarted);
  if (evidenceDir) await client.screenshot({ path: join(evidenceDir, "client-field.png") });

  step = "saved evidence for the client";
  await client.goto("/cabinet/applications/" + applicationId);
  const clientCard = client.getByRole("region", { name: "Проверка документов" });
  await expect(clientCard.getByText("Поля и выполненные проверки", { exact: true }).first()).toBeVisible();
  await clientCard.getByText("Поля и выполненные проверки", { exact: true }).first().click();
  await expect(clientCard.getByRole("listitem").filter({ hasText: /строка \d+/iu }).first()).toBeVisible();
  observations.clientEvidenceVisible = true;
  await client.close();

  step = "analyst comparison";
  const analyst = await authenticatedPage(analystToken);
  await analyst.goto("/bank/cases/" + applicationId);
  await analyst.getByRole("button", { name: "Помощник", exact: true }).click();
  const dialog = analyst.getByRole("dialog", { name: "Помощник" });
  const reviewStarted = performance.now();
  await dialog.getByRole("textbox", { name: "Свой вопрос" }).fill("Проверить документы");
  await dialog.getByRole("button", { name: "Отправить", exact: true }).click();
  const comparison = dialog.getByRole("listitem")
    .filter({ has: analyst.getByRole("link", { name: /statement-v1\.txt · строка \d+/u }) })
    .filter({ has: analyst.getByRole("link", { name: /statement-v2\.txt · строка \d+/u }) }).first();
  await expect(comparison).toBeVisible();
  await expect(dialog.getByText("Черновик запроса клиенту", { exact: true })).toBeVisible();
  observations.comparisonAndSources = true;
  observations.reviewMs = Math.round(performance.now() - reviewStarted);
  if (evidenceDir) {
    await comparison.scrollIntoViewIfNeeded();
    await dialog.screenshot({ path: join(evidenceDir, "analyst-comparison.png") });
  }

  step = "reviewable draft";
  await dialog.getByRole("button", { name: "Перенести в форму запроса" }).click();
  const message = analyst.locator("#d-msg");
  await expect(message).toBeFocused();
  await expect(message).toBeEditable();
  await expect(message).toHaveValue(/(?:верс|расхожд)/iu);
  observations.draftTransferred = true;
  if (evidenceDir) await analyst.screenshot({ path: join(evidenceDir, "analyst-draft.png") });
  if (contentReads || mutations) throw Error("Unexpected browser request");
  process.stdout.write(JSON.stringify({ ...observations, originalReads: contentReads, bankCommands: mutations }) + "\n");
} catch {
  process.stderr.write("Advisor DOM smoke failed at " + step + "\n");
  process.exitCode = 1;
} finally {
  await browser?.close();
  await server?.close();
}
