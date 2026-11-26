import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

// The analyst who requested the data keeps the case: after the client answers,
// the case returns to the same analyst instead of the shared pool.
test("InfoProvided returns the case to the analyst who requested the data", async (t) => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { mockFetch } = await server.ssrLoadModule("/src/mock/server.ts");
  let time = Date.now();
  t.mock.method(Date, "now", () => time);

  let token;
  async function send(method, path, body, headers = {}) {
    const response = await mockFetch(new Request("http://demo.test" + path, {
      method,
      body: body === undefined ? undefined : JSON.stringify(body),
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", ...headers },
    }));
    return response;
  }
  async function login(account) {
    const response = await send("POST", "/api/auth/login", { email: account + "@demo.local", password: "demo" });
    assert.equal(response.status, 200);
    token = (await response.json()).access_token;
    const me = await (await send("GET", "/api/auth/me")).json();
    return me;
  }
  const version = (response) => response.headers.get("ETag").replaceAll('"', "");

  const analyst = await login("analyst");
  const queue = await (await send("GET", "/api/backoffice/applications?status=MANUAL_REVIEW&assignee=unassigned")).json();
  assert.equal(queue.items.length, 1);
  const caseId = queue.items[0].id;

  let response = await send("GET", "/api/backoffice/applications/" + caseId);
  assert.equal(response.status, 200);
  response = await send("POST", `/api/backoffice/applications/${caseId}/take`, undefined, { "If-Match": `"${version(response)}"` });
  assert.equal(response.status, 200);
  const taken = await response.json();
  assert.equal(taken.assignee_id, analyst.id);

  response = await send("POST", `/api/backoffice/applications/${caseId}/decision`, {
    outcome: "REQUEST_INFO",
    comment: "Нужна выручка за 12 месяцев.",
    public_reason: "Пришлите данные о выручке.",
    info_request: { message: "Пришлите данные о выручке.", required_fields: ["COMPANY_REVENUE_12M"], required_document_types: [] },
  }, { "If-Match": `"${taken.version}"` });
  assert.equal(response.status, 200);
  assert.equal((await response.json()).status, "NEEDS_INFO");

  await login("warehouse");
  const applications = await (await send("GET", "/api/client/applications")).json();
  const clientItem = applications.items.find((item) => item.id === caseId);
  assert.ok(clientItem, "the client sees the case the analyst is working");
  response = await send("GET", "/api/client/applications/" + clientItem.id);
  const application = await response.json();
  assert.equal(application.status, "NEEDS_INFO");
  assert.ok(application.info_request?.id);

  response = await send("POST", `/api/client/applications/${application.id}/info`, { request_id: application.info_request.id });
  assert.equal(response.status, 202);

  // Client events arrive with the demo pipeline delay and the case walks back
  // through the automatic stages one request at a time.
  await login("analyst");
  let current;
  for (let attempt = 0; attempt < 10; attempt++) {
    time += 2_000;
    response = await send("GET", "/api/backoffice/applications/" + caseId);
    assert.equal(response.status, 200);
    current = await response.json();
    if (current.status === "MANUAL_REVIEW") break;
  }
  assert.equal(current.status, "MANUAL_REVIEW");
  assert.equal(current.assignee_id, analyst.id, "the case must stay assigned to the analyst who requested the data");
  assert.ok(current.allowed_actions.includes("DECIDE"), "the analyst can decide without taking the case again");
  assert.ok(!current.allowed_actions.includes("TAKE"));
});
