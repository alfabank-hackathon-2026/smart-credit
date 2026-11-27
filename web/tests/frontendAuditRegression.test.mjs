import assert from "node:assert/strict";
import { test } from "node:test";
import { decodeDraft, hasDraftConflict } from "../src/pages/client/draftRecovery.ts";
import { createSessionTokens } from "../src/api/sessionTokens.ts";
import { ApiError, assertPage, call, toApiError } from "../src/api/problem.ts";
import { appendPage } from "../src/lib/util.ts";

const now = 100;
const journal = { expiresAt: 200, baseVersion: 7, amount: 20000, pendingPrefill: { amount: { amount_kopecks: 20000, currency: "RUB" } } };

test("draft journal restores valid dirty fields and detects changed server version", () => {
  const draft = decodeDraft(journal, now);
  assert.deepEqual(draft, { amount: 20000, baseVersion: 7, pendingPrefill: journal.pendingPrefill });
  assert.equal(hasDraftConflict(draft, 7), false);
  assert.equal(hasDraftConflict(draft, 8), true);
  assert.equal(hasDraftConflict({ baseVersion: 7 }, 8), false);
});

test("draft journal expires and drops malformed or unexpected fields", () => {
  assert.equal(decodeDraft(journal, 200), undefined);
  assert.equal(decodeDraft(null, now), undefined);
  const draft = decodeDraft({ ...journal, amount: "bad", term: -1, purpose: "INVALID", description: "\u0000", pendingPrefill: { company: { inn: "123" }, amount: { currency: "USD", amount_kopecks: 100 }, term_months: 12 } }, now);
  assert.deepEqual(draft, { baseVersion: 7, pendingPrefill: { term_months: 12 } });
  assert.deepEqual(decodeDraft({ expiresAt: 200, pendingPrefill: journal.pendingPrefill }, now), {});
});

test("draft preferences recover only known fields and preserve explicit nulls", () => {
  const draft = decodeDraft({ expiresAt: 200, baseVersion: 7, pendingPrefs: { priority: "LOW_PAYMENT", max_payment_kopecks: null, max_term_months: 12, minimum_useful_amount_kopecks: -3, unknown: 1 } }, now);
  assert.deepEqual(draft.pendingPrefs, { priority: "LOW_PAYMENT", max_payment_kopecks: null, max_term_months: 12 });
  assert.equal(hasDraftConflict(draft, 8), true);
});

function deferred() { let resolve; const promise = new Promise(r => { resolve = r; }); return { promise, resolve }; }

test("refreshes share one request, a logout prevents old token resurrection", async () => {
  const response = deferred();
  let calls = 0;
  const tokens = createSessionTokens(() => { calls++; return response.promise; });
  tokens.replace("old");
  const first = tokens.refresh();
  assert.equal(first, tokens.refresh());
  await Promise.resolve();
  assert.equal(calls, 1);
  tokens.replace(null);
  response.resolve("stale");
  assert.equal(await first, false);
  assert.equal(tokens.token(), null);
});

test("old refresh completion cannot overwrite a newer session or clear its single-flight request", async () => {
  const firstResponse = deferred(), secondResponse = deferred();
  let calls = 0;
  const tokens = createSessionTokens(() => (++calls === 1 ? firstResponse : secondResponse).promise);
  const old = tokens.refresh();
  await Promise.resolve();
  tokens.replace("new-login");
  const fresh = tokens.refresh();
  firstResponse.resolve("old-refresh");
  assert.equal(await old, false);
  assert.equal(tokens.token(), "new-login");
  assert.equal(tokens.refresh(), fresh);
  secondResponse.resolve("new-refresh");
  assert.equal(await fresh, true);
  assert.equal(tokens.token(), "new-refresh");
});

test("Go problem responses without a trace ID retain their recovery code", () => {
  const error = toApiError({ type: "about:blank", status: 409, title: "CONTEXT_STALE", code: "CONTEXT_STALE" }, new Response(null, { status: 409 }));
  assert.equal(error.code, "CONTEXT_STALE");
  assert.match(error.message, /помощник/);
  assert.equal(error.traceId, undefined);
});

test("malformed Problem cannot throw when formatting error", () => {
  const response = new Response(null, { status: 409 });
  const malformed = { status: 409, title: "conflict", code: "VERSION_CONFLICT", trace_id: "trace", detail: 42 };
  assert.equal(toApiError(malformed, response).status, 409);
  const valid = { ...malformed, detail: "Конфликт VERSION_CONFLICT" };
  assert.equal(toApiError(valid, response).code, "VERSION_CONFLICT");
});

test("API boundary rejects missing/primitive success and invalid JSON, accepts 204", async () => {
  const response = new Response(null, { status: 200 });
  for (const data of [undefined, null, 123, "oops"]) {
    await assert.rejects(call(Promise.resolve({ data, response })), { status: 502 });
  }
  await assert.rejects(call(Promise.reject(new SyntaxError("bad JSON"))), { status: 502 });
  assert.equal(await call(Promise.resolve({ response: new Response(null, { status: 204 }) })), undefined);
  assert.deepEqual(await call(Promise.resolve({ data: { ok: true }, response })), { ok: true });
  assert.throws(() => assertPage({ items: null }), ApiError);
  assert.throws(() => assertPage({ items: [], next_cursor: 42 }), ApiError);
  assert.deepEqual(assertPage({ items: [], next_cursor: null }), { items: [], next_cursor: null });
});

test("pagination deduplicates records including duplicates within a returned page", () => {
  assert.deepEqual(appendPage([{ id: "a" }], [{ id: "a" }, { id: "b" }, { id: "b" }, { id: "c" }]), [{ id: "a" }, { id: "b" }, { id: "c" }]);
});


test("a network refresh failure is distinguished from an explicit denial", async () => {
  const unavailable = createSessionTokens(async () => { throw new Error("offline"); });
  unavailable.replace("old");
  assert.equal(await unavailable.refresh(), false);
  assert.equal(unavailable.failure(), "transient");
  assert.equal(unavailable.token(), "old");
  const denied = createSessionTokens(async () => null);
  assert.equal(await denied.refresh(), false);
  assert.equal(denied.failure(), "denied");
});

test("draft recovery preserves explicit zero funds and confirmation only for consistent purchase needs", () => {
 const need={total_kopecks:500000000,required_now_kopecks:280000000,own_funds_kopecks:0,mode:"STAGED",confirmed:true};
 const recover=purchase_need=>decodeDraft({expiresAt:200,baseVersion:7,pendingPrefs:{priority:"",purchase_need}},now).pendingPrefs.purchase_need;
 assert.deepEqual(recover(need),need);
 assert.equal(recover({...need,mode:"ALL_NOW"}),undefined);
 assert.equal(recover({...need,own_funds_kopecks:undefined,confirmed:true}),undefined);
 assert.deepEqual(recover({...need,own_funds_kopecks:undefined,confirmed:false}),{...need,own_funds_kopecks:undefined,confirmed:false});
 assert.equal(recover({...need,own_funds_kopecks:-1}),undefined);
});
