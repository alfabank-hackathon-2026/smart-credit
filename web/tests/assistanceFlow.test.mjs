import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

test("assisted demo keeps authorization, draft changes, bank submission and reply consistent", async (t) => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { assistanceCommands: help, mockFetch } = await server.ssrLoadModule("/src/mock/server.ts");
  let time = Date.now();
  t.mock.method(Date, "now", () => time);

  let token;
  async function send(method, path, body, headers) {
    return mockFetch(new Request("http://demo.test/api" + path, {
      method,
      body: body === undefined ? undefined : JSON.stringify(body),
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json", ...headers },
    }));
  }
  async function login(account) {
    const response = await send("POST", "/auth/login", { email: account + "@demo.local", password: "demo" });
    assert.equal(response.status, 200);
    token = (await response.json()).access_token;
  }
  async function readApplication(id) {
    const response = await send("GET", "/client/applications/" + id);
    assert.equal(response.status, 200);
    return response.json();
  }

  await login("service");
  const need = { purpose: "WORKING_CAPITAL", requested_amount_kopecks: 120_000_000, requested_term_months: 12 };
  const { id } = help.request(need);
  assert.equal(help.list()[0].application, undefined);

  await login("agent2");
  assert.deepEqual(help.list(), []);
  assert.throws(() => help.decide(id, "accept"), { status: 404 });

  await login("agent");
  assert.deepEqual(help.list()[0].need, {});
  assert.throws(() => help.catalog(id), { status: 409 });
  assert.equal(help.decide(id, "accept").stage, "PENDING_ACTIVATION");
  time += 2_000;
  const options = help.catalog(id).filter(option => !option.limitation);
  assert.equal(options.length, 2);
  const productIds = options.map(option => option.product.id);
  const recommendation = help.recommend(id, {
    needVersion: 1, productIds, selectedProductId: productIds[0], kind: "PRODUCTS", reason: "Подходит для текущих расходов и нужного срока.",
  }).recommendation;

  await login("service");
  const chosen = help.reviewRecommendation(id, recommendation.version, { productId: productIds[0] });
  const applicationId = chosen.application.id;
  assert.equal((await readApplication(applicationId)).status, "DRAFT");
  assert.equal(help.reviewRecommendation(id, recommendation.version, { productId: productIds[0] }).application.id, applicationId);

  await login("agent");
  assert.throws(() => help.savePackage(id, chosen.application.version, { purposeDescription: "🧾".repeat(1001) }, false), { status: 422 });
  assert.equal(help.list()[0].changeSet, undefined);
  for (const file of [
    new File(["a text file renamed as a PDF"], "fake.pdf"),
    new File([" \r\n\t"], "empty-statement.txt"),
    new File([new Uint8Array([0x74, 0x00, 0xff])], "binary-statement.txt"),
    new File(["Дата,Сумма\n2026-11-25,100,лишняя колонка"], "bad.csv"),
  ]) {
    await assert.rejects(help.uploadPackageDocument(id, chosen.application.version, "BANK_STATEMENT", file), { status: 422 });
    assert.equal(help.list()[0].changeSet, undefined);
  }
  const draft = await help.uploadPackageDocument(id, chosen.application.version, "BANK_STATEMENT", new File(["Test statement"], "statement.txt"));
  const prepared = help.savePackage(id, chosen.application.version, { amountKopecks: 125_000_000 }, true, draft.changeSet.version);

  await login("viewer");
  assert.throws(() => help.reviewPackage(id, prepared.changeSet.version, "submit"), { status: 403, code: "SUBMIT_NOT_ALLOWED" });
  const unchanged = await readApplication(applicationId);
  assert.equal(unchanged.form.amount.amount_kopecks, need.requested_amount_kopecks);
  assert.deepEqual(unchanged.documents, []);
  assert.equal(help.list()[0].changeSet.status, "AWAITING_CLIENT");
  const applied = help.reviewPackage(id, prepared.changeSet.version, "apply");
  assert.equal(applied.application.status, "DRAFT");
  assert.equal(applied.application.documents[0].file_name, "statement.txt");
  assert.equal(help.reviewPackage(id, prepared.changeSet.version, "apply").application.version, applied.application.version);

  await login("agent");
  const second = help.savePackage(id, applied.application.version, { amountKopecks: 130_000_000 }, true, applied.changeSet.version);
  await login("service");
  const submitted = help.reviewPackage(id, second.changeSet.version, "submit");
  assert.equal(submitted.application.status, "SUBMITTED");
  assert.equal(submitted.application.form.amount.amount_kopecks, 130_000_000);
  assert.equal(help.reviewPackage(id, second.changeSet.version, "submit").application.version, submitted.application.version);

  await login("analyst");
  assert.equal(help.bank(applicationId).channel, "AGENT");
  assert.equal(help.bank(applicationId).agentName, "Елена Агент");
  const cases = await (await send("GET", "/backoffice/applications")).json();
  assert.equal(help.bank(cases.items.find(item => item.id !== applicationId).id).channel, "DIRECT");

  await login("agent");
  time += 2_000;
  help.list();
  time += 2_000;
  const pending = help.list()[0];
  assert.equal(pending.application.status, "NEEDS_INFO");
  assert.equal(pending.coins.reduce((sum, entry) => sum + entry.amount, 0), 60);
  const reply = help.savePackage(id, pending.application.version, { obligationsKopecks: 89_000_000 }, true, pending.changeSet.version);
  assert.equal(reply.changeSet.context, "INFO_RESPONSE");

  await login("service");
  assert.throws(() => help.reviewPackage(id, reply.changeSet.version, "apply"), { status: 409 });
  const answered = help.reviewPackage(id, reply.changeSet.version, "answer");
  assert.equal(answered.changeSet.status, "APPLIED");
  assert.equal((await readApplication(applicationId)).pending_action, "INFO_SENT");
  assert.equal(help.reviewPackage(id, reply.changeSet.version, "answer").application.version, answered.application.version);

  let offered;
  for (let step = 0; step < 7; step++) {
    time += 2_000;
    offered = await readApplication(applicationId);
    if (offered.status === "OFFER_AVAILABLE") break;
  }
  assert.equal(offered.status, "OFFER_AVAILABLE");
  const offerId = { offer_id: offered.offer.id };
  await login("agent");
  assert.equal((await send("POST", "/client/applications/" + applicationId + "/offer/accept", offerId)).status, 403);
  await login("service");
  assert.equal((await send("POST", "/client/applications/" + applicationId + "/offer/accept", offerId)).status, 202);
  time += 2_000;
  assert.equal((await readApplication(applicationId)).status, "FORMALIZING");
  assert.equal((await send("POST", "/client/applications/" + applicationId + "/sign", offerId)).status, 202);
  time += 2_000;
  await readApplication(applicationId);
  time += 2_000;
  assert.equal((await readApplication(applicationId)).status, "DISBURSED");

  await login("agent");
  const closed = help.list()[0];
  assert.equal(closed.stage, "CLOSED");
  assert.equal(closed.coins.reduce((sum, entry) => sum + entry.amount, 0), 100);
  assert.equal(closed.application, undefined);
  assert.equal(closed.changeSet, undefined);
  assert.deepEqual(closed.need, {});
  assert.throws(() => help.catalog(id), { status: 410 });
});

test("updated needs and deleted drafts close old paths without producing extra applications", async (t) => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { assistanceCommands: help, mockFetch, resetMock } = await server.ssrLoadModule("/src/mock/server.ts");
  resetMock();
  let time = Date.now();
  t.mock.method(Date, "now", () => time);
  let token;
  async function request(method, path, body, headers = {}) {
    return mockFetch(new Request("http://demo.test/api" + path, { method,
      headers: { "Content-Type": "application/json", Authorization: "Bearer " + token, ...headers },
      body: body ? JSON.stringify(body) : undefined,
    }));
  }
  async function login(account) {
    token = (await (await request("POST", "/auth/login", { email: account + "@demo.local", password: "demo" })).json()).access_token;
  }

  await login("workshop");
  const { items } = await (await request("GET", "/client/applications")).json();
  const draftId = items[0].id;
  const needed = help.request({}, draftId);
  assert.equal(needed.need.purpose, "EQUIPMENT");
  assert.equal(needed.application.id, draftId);
  assert.equal(help.request({}, draftId).id, needed.id);

  await login("agent");
  help.decide(needed.id, "accept");
  time += 2_000;
  const option = help.catalog(needed.id).find(row => !row.limitation);
  function recommend(needVersion, id = option.product.id) {
    return help.recommend(needed.id, {
      needVersion, productIds: [id], selectedProductId: id, kind: "PRODUCTS", reason: "Соответствует цели и сроку.",
    }).recommendation;
  }
  const first = recommend(1);
  await login("workshop");
  assert.equal(help.reviewRecommendation(needed.id, first.version, { productId: option.product.id }).application.id, draftId);
  assert.equal((await (await request("GET", "/client/applications")).json()).items.length, 1);

  const tooLarge = { ...needed.need, requested_amount_kopecks: 9_000_000_000 };
  const updated = help.updateNeed(needed.id, 1, tooLarge);
  await login("agent");
  const noMatch = help.recommend(needed.id, { needVersion: updated.needVersion, kind: "NO_MATCH", productIds: [], reason: "Уменьшите сумму." }).recommendation;
  await login("workshop");
  assert.equal(help.list()[0].stage, "ACTIVE");
  const newNeed = { purpose: "WORKING_CAPITAL", requested_amount_kopecks: 120_000_000, requested_term_months: 12 };
  const revised = help.updateNeed(needed.id, updated.needVersion, newNeed);
  assert.equal(revised.recommendation.status, "STALE");
  assert.throws(() => help.reviewRecommendation(needed.id, noMatch.version, { productId: option.product.id }), { status: 409 });

  await login("agent");
  const different = help.catalog(needed.id).find(row => !row.limitation && row.product.id !== option.product.id);
  const replacement = recommend(revised.needVersion, different.product.id);
  await login("workshop");
  assert.throws(() => help.reviewRecommendation(needed.id, replacement.version, { productId: different.product.id }), { status: 409 });
  const moved = help.reviewRecommendation(needed.id, replacement.version, { productId: different.product.id, move: true });
  assert.notEqual(moved.application.id, draftId);
  const apps = (await (await request("GET", "/client/applications")).json()).items;
  assert.equal(apps.length, 2);
  assert.equal(apps.find(app => app.id === draftId).status, "DRAFT");
  assert.equal((await request("DELETE", "/client/applications/" + moved.application.id, undefined, {
    "If-Match": '"' + moved.application.version + '"',
  })).status, 204);
  assert.equal(help.list()[0].closeReason, "DRAFT_DELETED");
  assert.throws(() => help.reviewRecommendation(needed.id, replacement.version, { productId: different.product.id, move: true }), { status: 410 });
  assert.equal((await (await request("GET", "/client/applications")).json()).items.length, 1);

  const queued = help.request(newNeed);
  await login("agent2");
  assert.equal(help.list().find(item => item.id === queued.id).stage, "OFFERED");
  assert.equal(help.decide(queued.id, "decline").stage, "DECLINED");
  await login("agent");
  assert.equal(help.list().find(item => item.id === queued.id).stage, "OFFERED");
  time += 300_000;
  assert.equal(help.list().find(item => item.id === queued.id).stage, "EXPIRED");
  await login("workshop");
  assert.equal(help.retry(queued.id).id, queued.id);
  assert.equal(help.list().filter(item => item.id === queued.id).length, 1);
  await login("agent2");
  assert.equal(help.list().find(item => item.id === queued.id).stage, "OFFERED");
  time += 300_000;
  assert.equal(help.list().find(item => item.id === queued.id).stage, "EXPIRED");
  await login("workshop");
  help.retry(queued.id);
  await login("agent");
  assert.equal(help.list().find(item => item.id === queued.id).stage, "OFFERED");
  await login("agent2");
  assert.equal(help.list().find(item => item.id === queued.id).stage, "EXPIRED");
  await login("workshop");
  assert.equal(help.cancel(queued.id).closeReason, "CLIENT_CANCELLED");
  await login("agent");
  assert.throws(() => help.catalog(queued.id), { status: 410 });
});

test("demo coin stages follow confirmed work, the original recipient and a motivated outcome", async (t) => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { createAssistanceCommands, makeAssistance } = await server.ssrLoadModule("/src/mock/assistance.ts");
  function setup() {
    const app = { id: "application", productId: "product", version: 1, status: "DRAFT" };
    const records = [Object.assign(makeAssistance("org", "Company", {}, app.id), {
      stage: "ACTIVE", agentId: "agent", recommendation: {
        version: 1, kind: "PRODUCTS", status: "AWAITING_CLIENT", options: [{ product: { id: app.productId } }],
      }, recommendationNeedVersion: 1, recommendationSourceVersion: app.version,
    })];
    const recordsForAgent = createAssistanceCommands({
      actor: () => ({ id: "client", role: "CLIENT", organization: { id: "org" } }),
      records: () => records, application: () => app, products: [{ id: app.productId }], agents: [], save: () => {},
    });
    return { records, help: recordsForAgent, app };
  }

  for (const outcome of ["DISBURSED", "REJECTED", "UNEXPLAINED", "CANCELLED", "CLOSED"]) {
    const { records, help, app } = setup();
    const work = records[0];
    help.reviewRecommendation(work.id, 1, { productId: app.productId });
    // The previously accepted choice still counts if a later proposal is pending.
    work.recommendation = { ...work.recommendation, status: "AWAITING_CLIENT" };
    app.status = "SUBMITTED";
    help.recordSubmission(app.id);
    help.recordSubmission(app.id);
    assert.deepEqual(work.coins.map(e => e.amount), [60], outcome);
    assert.equal(work.coins[0].applicationId, app.id);
    app.status = "OFFER_AVAILABLE";
    help.sync();
    assert.equal(work.coins.length, 1);
    if (outcome === "CANCELLED") {
      help.cancel(work.id);
      // An additional cycle or assignment cannot collect another payment for this application.
      const later = { ...work, id: "other", agentId: "other-agent", stage: "ACTIVE", coins: [] };
      records.push(later);
      help.recordSubmission(app.id);
      app.status = "DISBURSED";
      help.sync();
      assert.deepEqual(later.coins, []);
    } else {
      app.status = outcome === "UNEXPLAINED" ? "REJECTED" : outcome;
      app.publicReason = outcome === "REJECTED" ? "Публичная причина отказа" : undefined;
      help.sync();
      help.sync();
    }
    assert.deepEqual(work.coins.map(e => e.amount), ["DISBURSED", "REJECTED"].includes(outcome) ? [60, 40] : [60], outcome);
  }

  const { records, help, app } = setup();
  records[0].recommendation.kind = "NO_MATCH";
  help.recordSubmission(app.id);
  app.status = "DISBURSED";
  help.sync();
  assert.deepEqual(records[0].coins, []);
});
