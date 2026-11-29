import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

function storage() {
  const values = new Map();
  return { getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, String(value)), removeItem: key => values.delete(key) };
}

function demo(t) {
  const original = { window: globalThis.window, localStorage: globalThis.localStorage, sessionStorage: globalThis.sessionStorage };
  Object.assign(globalThis, { window: { location: { pathname: "/demo/dossier/start" } }, localStorage: storage(), sessionStorage: storage() });
  t.after(() => Object.assign(globalThis, original));
  const servers = [];
  t.after(() => Promise.all(servers.map(server => server.close())));
  async function tab() {
    const vite = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
    servers.push(vite);
    const server = await vite.ssrLoadModule("/src/mock/server.ts");
    const { scenarios } = await vite.ssrLoadModule("/src/demo/scenarios.ts");
    return { ...server, scenario: scenarios.find(s => s.id === "dossier") };
  }
  return tab;
}

test("copied demo invitation survives role switch, new tab and reload without confirming or resetting", async t => {
  const tab = demo(t);
  const key = "scenario-state:dossier";
  const snapshot = () => JSON.parse(localStorage.getItem(key));
  const agent = await tab();
  await agent.enterScenario(agent.scenario, "/start");
  // Restore a link issued before agent-led submission. It belongs to a
  // different case and borrower than the scenario's current focus.
  const data = snapshot();
  const invited = structuredClone(data.partnerCases[0]);
  invited.item.id = crypto.randomUUID();
  invited.prospect.details.inn = "6671160003";
  const invitation = { invitation_token: crypto.randomUUID(), invitation: {
    id: crypto.randomUUID(), case_id: invited.item.id, version: 1, status: "PENDING",
    dossier_version: invited.dossier.version, expires_at: new Date(Date.now() + 86400000).toISOString(),
  } };
  invited.item.invitation_id = invitation.invitation.id;
  invited.item.status = "AWAITING_CLIENT";
  invited.invitation = invitation;
  data.partnerCases.push(invited);
  localStorage.setItem(key, JSON.stringify(data));
  const hash = "#" + encodeURIComponent(invitation.invitation_token);
  const before = snapshot();
  const path = "/cabinet/partner-invitation";
  const target = path + "/" + invitation.invitation.id + hash;
  const sameTab = await tab();
  assert.equal(await sameTab.enterScenario(sameTab.scenario, path, hash), target);
  assert.equal(sessionStorage.getItem(key + ":session"), "30000000-0000-4000-8000-0000000000a4");
  assert.deepEqual(snapshot(), before);
  globalThis.sessionStorage = storage();
  const director = await tab();
  assert.equal(await director.enterScenario(director.scenario, path, hash), target);
  const refreshed = await tab();
  assert.equal(await refreshed.enterScenario(refreshed.scenario, path + "/" + invitation.invitation.id, hash), target);
  assert.deepEqual(snapshot(), before);
  const obsoleteDecision = await refreshed.mockFetch(new Request("http://demo.test/api/client/partner-invitations/" + invitation.invitation.id + "/decision", {
    method: "POST", headers: { Authorization: "Bearer mock." + sessionStorage.getItem(key + ":session"),
      "If-Match": '"1"', "Idempotency-Key": crypto.randomUUID(), "Content-Type": "application/json" },
    body: JSON.stringify({ action: "CONFIRM", dossier_version: invited.dossier.version, consent_version: 1 }),
  }));
  assert.equal(obsoleteDecision.status, 404);
  assert.deepEqual(snapshot(), before);
  assert.equal(snapshot().apps.length, 0);
  assert.equal(snapshot().partnerCases[1].invitation.invitation.status, "PENDING");
  for (const kind of ["REVOKED", "expired-date", "version", "unknown"]) {
    const changed = structuredClone(before);
    if (kind === "expired-date") changed.partnerCases[1].invitation.invitation.expires_at = "2000-01-01T00:00:00Z";
    else if (kind === "version") changed.partnerCases[1].dossier.version++;
    else if (kind === "REVOKED") changed.partnerCases[1].invitation.invitation.status = kind;
    localStorage.setItem(key, JSON.stringify(changed));
    globalThis.sessionStorage = storage();
    const invalid = await tab();
    await assert.rejects(invalid.enterScenario(invalid.scenario, path, kind === "unknown" ? "#unknown" : hash), error => error.status === 404);
    assert.equal(sessionStorage.getItem(key + ":session"), null);
    assert.deepEqual(snapshot(), changed);
  }
});

test("retrying agent submission after a lost response creates one bank application", async t => {
  const tab = demo(t);
  const agent = await tab();
  await agent.enterScenario(agent.scenario, "/start");
  const key = "scenario-state:dossier";
  const snapshot = () => JSON.parse(localStorage.getItem(key));
  const c = snapshot().partnerCases[0];
  const path = "http://demo.test/api/agent/partner-cases/" + c.item.id;
  const headers = { Authorization: "Bearer mock." + sessionStorage.getItem(key + ":session"),
    "If-Match": '"' + c.dossier.version + '"', "Idempotency-Key": crypto.randomUUID() };
  const send = (headers) => agent.mockFetch(new Request(path + "/submit", { method: "POST", headers }));
  const first = await send(headers);
  assert.equal(first.status, 200);
  const retry = await send(headers);
  assert.equal(retry.status, 200);
  assert.deepEqual(await first.json(), await retry.json());
  assert.equal((await send({ ...headers, "Idempotency-Key": crypto.randomUUID() })).status, 409);
  const data = snapshot();
  assert.equal(data.apps.length, 1);
  assert.equal(data.apps[0].bank.audit[0].actor_type, "AGENT");
  assert.equal(data.partnerCases[0].item.link.application_id, data.apps[0].app.id);
  const read = await agent.mockFetch(new Request(path + "/application", { headers }));
  assert.equal(read.status, 200);
  const projection = await read.json();
  assert.equal(projection.documents_url, "/demo/dossier/cabinet/applications/" + data.apps[0].app.id + "#documents");
  assert.equal("documents" in projection, false);
  assert.equal("company" in projection, false);
});
