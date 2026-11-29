// The disposable Compose test provides two synthetic sessions through stdin.
import { realpathSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";
import { chromium, expect } from "@playwright/test";

let data = "";
for await (const chunk of process.stdin) data += chunk;
const { clientToken, analystToken, clientGateway, bankGateway, applicationId, screenshotBase } = JSON.parse(data);
for (const address of [clientGateway, bankGateway]) {
  const u = new URL(address);
  if (u.protocol !== "http:" || u.hostname !== "127.0.0.1" || u.username || u.password || !u.port) {
    throw new Error("Expected a disposable local gateway");
  }
}
if (!/^[\da-f-]{36}$/iu.test(applicationId) || !clientToken || !analystToken) throw Error("Missing synthetic session");

const root = fileURLToPath(new URL("../", import.meta.url));
const server = await createServer({
  root, logLevel: "error", mode: "development",
  define: { "import.meta.env.VITE_API_MOCK": JSON.stringify("false") },
  server: { host: "127.0.0.1", port: 0, fs: { allow: [root, realpathSync(join(root, "node_modules"))] }, proxy: { "/api/backoffice": bankGateway, "/api": clientGateway } },
});
let browser;
try {
  await server.listen();
  browser = await chromium.launch({ channel: "chrome" });
  const report = { browser: browser.version(), method: "Chrome submit to settled assistant bubble", rows: [] };
  const baseURL = "http://127.0.0.1:" + server.httpServer.address().port;
  for (const [role, token, path, questions] of [
    ["client", clientToken, "/cabinet/applications/", ["Какой статус заявки?", "Почему банк сейчас рассматривает мою заявку?", "Какие факторы влияют на оценку моей заявки?"]],
    ["analyst", analystToken, "/bank/cases/", ["Какой статус заявки?", "Что известно о текущем рассмотрении этого дела?", "Какие факторы влияют на оценку этого дела?"]],
  ]) {
    const session = await browser.newContext({ baseURL, reducedMotion: "reduce" });
    const page = await session.newPage();
    await page.route("**/api/**", route => {
      const req = route.request();
      const pathname = new URL(req.url()).pathname;
      if (pathname === "/api/auth/refresh") return route.fulfill({ json: { access_token: token } });
      if (req.method() === "GET" || (req.method() === "POST" && pathname.endsWith("/help"))) return route.continue();
      return route.abort();
    });
    for (let run = 0; run < 3; run++) {
      for (const question of questions) {
        await page.goto(path + applicationId);
        if (role === "analyst") await page.getByRole("button", { name: "Помощник", exact: true }).click();
        const panel = page.locator(".helper");
        const input = panel.getByRole("textbox");
        await input.fill(question);
        const reply = page.waitForResponse(r => r.request().method() === "POST" && new URL(r.url()).pathname.endsWith("/help"), { timeout: 90000 });
        const start = performance.now();
        await panel.getByRole("button", { name: "Отправить", exact: true }).click();
        const response = await reply;
        const body = await response.json();
        const turn = panel.locator(".helper-own").filter({ hasText: question });
        const bubble = turn.locator("xpath=following-sibling::*[1]");
        // A page refresh can restore the welcome bubble while the RPC is in flight.
        // Count an answer only when this specific question has a settled reply.
        let visible = true;
        try {
          await expect(bubble).toBeVisible({ timeout: 12000 });
          await expect(bubble.locator(".assistant-typing")).toBeHidden({ timeout: 12000 });
          if (response.ok()) await expect(bubble.locator(".helper-block p").first()).toBeVisible({ timeout: 12000 });
        } catch { visible = false; }
        const entry = { role, run: run + 1, question, elapsed_ms: Math.round(performance.now() - start),
                        http: response.status(), rendered: visible,
                        displayed: visible ? (await bubble.innerText()).trim() : "" };
        entry.source = body.source ?? body.code;
        entry.model_version = body.model_version;
        entry.prompt_version = body.prompt_version;
        entry.fallback_reason = body.fallback_reason;
        report.rows.push(entry);
        if (screenshotBase && visible && run === 2 && question === questions.at(-1)) {
          await bubble.locator(".helper-block p").first().evaluate(el => el.scrollIntoView({ block: "start", behavior: "instant" }));
          await panel.screenshot({ path: screenshotBase + "-" + role + ".png", animations: "disabled" });
        }
      }
    }
    await session.close();
  }
  process.stdout.write(JSON.stringify(report));
} finally {
  await browser?.close();
  await server.close();
}
