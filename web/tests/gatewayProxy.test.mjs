import assert from "node:assert/strict";
import { createServer as createHttpServer } from "node:http";
import { test } from "node:test";
import { createServer as createViteServer } from "vite";
import configuration from "../vite.config.ts";

test("development proxy sends each actor to its gateway and preserves uploads and auth cookies", async (t) => {
  async function upstream(actor) {
    const server = createHttpServer(async (request, response) => {
      const chunks = [];
      for await (const chunk of request) chunks.push(chunk);
      response.setHeader("Content-Type", "application/json");
      response.setHeader("Set-Cookie", "refresh=test; Path=/api/auth; HttpOnly; SameSite=Strict");
      response.end(JSON.stringify({ actor, path: request.url,
        body: Buffer.concat(chunks).toString("base64"), authorization: request.headers.authorization }));
    });
    await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
    t.after(() => new Promise((resolve) => server.close(resolve)));
    return `http://127.0.0.1:${server.address().port}`;
  }
  const values = {
    WEB_AGENT_API_PROXY: await upstream("agent"),
    WEB_CLIENT_API_PROXY: await upstream("client"),
    WEB_BACKOFFICE_API_PROXY: await upstream("backoffice"),
    VITE_API_MOCK: "false",
  };
  for (const [name, value] of Object.entries(values)) {
    const previous = process.env[name];
    process.env[name] = value;
    t.after(() => previous === undefined ? delete process.env[name] : process.env[name] = previous);
  }
  const config = configuration({ command: "serve", mode: "development" });
  const vite = await createViteServer({ ...config, configFile: false, logLevel: "silent",
    server: { ...config.server, host: "127.0.0.1", port: 0 } });
  t.after(() => vite.close());
  await vite.listen();
  const base = `http://127.0.0.1:${vite.httpServer.address().port}`;
  for (const [path, actor] of [
    ["/api/client/products?limit=2", "client"],
    ["/api/agent/assignments/a/workspace", "agent"],
    ["/api/backoffice/applications?limit=3", "backoffice"],
    ["/api/.well-known/jwks.json", "client"],
  ]) {
    const response = await fetch(base + path, { headers: { Authorization: "Bearer test" } });
    assert.equal(response.status, 200);
    assert.deepEqual(await response.json(), { actor, path, body: "", authorization: "Bearer test" });
  }
  const payload = Buffer.from([0, 10, 13, 128, 255]);
  const response = await fetch(base + "/api/client/applications/a/documents", {
    method: "POST", body: payload, headers: { "Content-Type": "application/octet-stream" },
  });
  const document = await response.json();
  assert.equal(document.actor, "client");
  assert.equal(document.body, "AAoNgP8=");
  assert.equal(response.headers.get("Set-Cookie"), "refresh=test; Path=/api/auth; HttpOnly; SameSite=Strict");
});
