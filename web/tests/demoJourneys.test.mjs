import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { test } from "node:test";
import { createServer } from "vite";

test("loan commands replay before version checks and preserve reserved and non-revolving balances", async t => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { openLoan, loanCommand } = await server.ssrLoadModule("/src/mock/servicing.ts");
  const cash = amount_kopecks => ({ currency: "RUB", amount_kopecks });
  const app = { id: randomUUID(), company: { name: "Demo" }, updated_at: new Date().toISOString() };
  const offer = { amount: cash(100000000), term_months: 12, rate_bps: 1900,
    credit_terms: { financing_mode: "NON_REVOLVING_LINE", drawdown_deadline: app.updated_at.slice(0, 10),
      repayment_method: "DIFFERENTIATED", interest_day_count: "ACT_365_FIXED", security_requirements: [] } };
  const record = openLoan(app, randomUUID(), randomUUID(), offer, randomUUID());
  function send(section, body, actor, version, key, id) {
    const path = (id ? "backoffice" : "client") + "/loans/" + record.loan.id + "/" + section + (id ? "/" + id + "/decision" : "");
    return loanCommand(record, new Request("http://demo.test/api/" + path, {
      method: "POST", headers: { "If-Match": '"' + version + '"', "Idempotency-Key": key }, body: JSON.stringify(body),
    }), actor, section, id).then(r => r.json());
  }
  const key = randomUUID();
  const ask = () => send("tranche-requests", { amount: cash(30000000) }, "client", 1, key);
  const [first, replay] = await Promise.all([ask(), ask()]);
  assert.deepEqual(first, replay);
  assert.equal(record["tranche-requests"].length, 1);
  assert.equal(record.loan.available_limit.amount_kopecks, 70000000);
  assert.equal(record.loan.principal_outstanding.amount_kopecks, 0);
  await assert.rejects(send("tranche-requests", { amount: cash(40000000) }, "client", 1, key), { status: 409 });
  const approveKey = randomUUID();
  const approve = () => send("tranche-requests", { outcome: "APPROVE" }, "analyst", 2, approveKey, first.id);
  assert.deepEqual(await approve(), await approve());
  assert.equal(record.transactions.length, 1);
  const sumPrincipal = () => record.schedule.reduce((total, row) => total + row.principal_due.amount_kopecks, 0);
  assert.equal(sumPrincipal(), 30000000);
  const payment = await send("repayments", { kind: "EARLY_FULL", amount: cash(30000000) }, "client", 3, randomUUID());
  const paymentKey = randomUUID();
  const confirm = () => send("repayments", { outcome: "CONFIRM" }, "analyst", 4, paymentKey, payment.id);
  assert.deepEqual(await confirm(), await confirm());
  assert.equal(record.transactions.length, 2);
  assert.equal(record.loan.status, "REPAID");
  assert.equal(record.loan.available_limit.amount_kopecks, 70000000);
  assert.equal(record.loan.principal_outstanding.amount_kopecks, 0);
  assert.equal(sumPrincipal(), 0);
});

test("a failed payout document survives a lost payout response with its original snapshot and number", async t => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { settlementRequest } = await server.ssrLoadModule("/src/mock/settlements.ts");
  const state = { commands: {} };
  const partner = randomUUID();
  const entries = [{ id: randomUUID(), amount: { amount_kopecks: 1000000, currency: "RUB" }, recorded_at: "2026-10-10T12:00:00Z" }];
  async function write(bank, path, body, version, key = randomUUID()) {
    const base = bank ? "backoffice/partner-settlements" : "agent/wallet";
    const request = new Request("http://demo.test/api/" + base + "/" + path, { method: "POST", headers: {
      "Idempotency-Key": key, ...(version ? { "If-Match": '"' + version + '"' } : {}),
    }, body: JSON.stringify(body) });
    return (await settlementRequest(state, request, bank ? "admin" : "manager", bank, partner, entries, true)).json();
  }
  const statement = await write(true, "statements", { partner_id: partner, period: "2026-10" });
  const path = "statements/" + statement.id;
  await write(false, path + "/approve", null, 1);
  const key = randomUUID();
  const pay = () => write(true, path + "/payout", null, 2, key);
  const payout = await pay();
  const original = structuredClone(state.document);
  assert.equal(original.status, "FAILED");
  assert.equal(original.number, "PR-" + payout.id);
  assert.deepEqual(await pay(), payout);
  await assert.rejects(write(true, path + "/payout", null, state.statement.version), { status: 409 });
  assert.deepEqual(state.document, original);
  const history = await settlementRequest(state, new Request("http://demo.test/api/agent/wallet/documents?payout_id=" + payout.id),
    "manager", false, partner, entries, true);
  assert.deepEqual(await history.json(), { items: [original] });
});
