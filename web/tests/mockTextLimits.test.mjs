import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

test("demo applies the same Unicode limits to drafts, withdrawal and analyst decisions", async (t) => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { mockFetch } = await server.ssrLoadModule("/src/mock/server.ts");
  let token;
  async function request(method, path, body, version) {
    return mockFetch(new Request("http://demo.test/api" + path, {
      method,
      headers: {
        "Content-Type": "application/json", Authorization: "Bearer " + token,
        ...(version === undefined ? {} : { "If-Match": '"' + version + '"' }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    }));
  }
  async function login(user) {
    const response = await request("POST", "/auth/login", { email: user + "@demo.local", password: "demo" });
    assert.equal(response.status, 200);
    token = (await response.json()).access_token;
  }

  await login("workshop");
  const draft = (await (await request("GET", "/client/applications")).json()).items[0];
  const draftPath = "/client/applications/" + draft.id;
  const current = await (await request("GET", draftPath)).json();
  assert.equal((await request("PATCH", draftPath, { purpose_description: "🌿".repeat(1001) }, current.version)).status, 422);
  assert.equal((await request("PATCH", draftPath, { purpose_description: "🌿".repeat(1000) }, current.version)).status, 200);

  await login("warehouse");
  const submitted = (await (await request("GET", "/client/applications")).json()).items[0];
  const submittedPath = "/client/applications/" + submitted.id;
  assert.equal((await request("POST", submittedPath + "/cancel", { reason: "🌿".repeat(501) })).status, 422);

  await login("analyst");
  const casePath = "/backoffice/applications/" + submitted.id;
  const existing = await (await request("GET", casePath)).json();
  const taken = await (await request("POST", casePath + "/take", undefined, existing.version)).json();
  const decision = { outcome: "REJECT", comment: "Проверено", public_reason: "Банк не может предложить эти условия." };
  const decide = (fields) => request("POST", casePath + "/decision", { ...decision, ...fields }, taken.version);
  assert.equal((await decide({ outcome: "INVALID" })).status, 422);
  assert.equal((await decide({ comment: "🌿".repeat(2001) })).status, 422);
  assert.equal((await decide({ public_reason: "🌿".repeat(501) })).status, 422);
  assert.equal((await decide({ comment: "Проверено\u0000" })).status, 422);
  assert.equal((await decide({ public_reason: "  " })).status, 422);
  assert.equal((await decide({ comment: "🌿".repeat(2000), public_reason: "🌿".repeat(500) })).status, 200);
});
