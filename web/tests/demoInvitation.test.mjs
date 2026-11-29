import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

function storage() {
  const values = new Map();
  return { getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, String(value)), removeItem: key => values.delete(key) };
}

test("copied demo invitation survives role switch, new tab and reload without confirming or resetting", async t => {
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
  const key = "scenario-state:dossier";
  const snapshot = () => JSON.parse(localStorage.getItem(key));
  const agent = await tab();
  await agent.enterScenario(agent.scenario, "/start");
  const c = snapshot().partnerCases[0];
  const response = await agent.mockFetch(new Request("http://demo.test/api/agent/partner-cases/" + c.item.id + "/invitations", {
    method: "POST", headers: { Authorization: "Bearer mock." + sessionStorage.getItem(key + ":session"),
      "If-Match": '"' + c.item.version + '"', "Idempotency-Key": crypto.randomUUID() },
  }));
  assert.equal(response.status, 200);
  const invitation = await response.json();
  // A different case and borrower own the link; focusId still points at the original.
  const data = snapshot();
  const invited = structuredClone(data.partnerCases[0]);
  invited.item.id = crypto.randomUUID();
  invited.invitation.invitation.id = crypto.randomUUID();
  invited.invitation.invitation.case_id = invited.item.id;
  invited.prospect.details.inn = "6671160003";
  data.partnerCases[0].invitation = undefined;
  data.partnerCases.push(invited);
  localStorage.setItem(key, JSON.stringify(data));
  invitation.invitation.id = invited.invitation.invitation.id;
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
