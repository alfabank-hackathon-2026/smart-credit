import assert from "node:assert/strict";
import test from "node:test";
import { canStartPayout, currentMoscowMonth, payoutUnresolved, statementBalances } from "../src/lib/partnerSettlements.ts";

const rub = amount_kopecks => ({ currency: "RUB", amount_kopecks });
const statement = { id: "statement", status: "APPROVED", total: rub(750000), opening_carry: rub(0) };
const entries = [330000, 200000, 220000].map((amount, index) => ({ id: `entry-${index}`, statement_id: "statement", amount: rub(amount) }));

test("an exact report includes all component entries and its signed opening carry", () => {
  assert.equal(statementBalances(statement, entries), true);
  assert.equal(statementBalances(statement, entries.slice(0, 2)), false);
  assert.equal(statementBalances(statement, [...entries, entries[0]]), false);
  assert.equal(statementBalances(statement, entries.map(entry => ({ ...entry, statement_id: "other" }))), false);
  assert.equal(statementBalances({ ...statement, opening_carry: rub(-10000), total: rub(740000) }, entries), true);
});

test("only an approved positive statement without an existing logical payout can start a transfer", () => {
  assert.equal(canStartPayout(statement), true);
  for (const status of ["REVIEW", "DISPUTED", "PAYING", "PAID", "CARRIED_FORWARD"]) assert.equal(canStartPayout({ ...statement, status }), false);
  assert.equal(canStartPayout({ ...statement, total: rub(0) }), false);
  assert.equal(canStartPayout({ ...statement, total: rub(-1) }), false);
  assert.equal(canStartPayout({ ...statement, payout_id: "existing" }), false);
});

test("unknown and pending bank outcomes stay unresolved while confirmed payment and failure stop polling", () => {
  for (const status of ["PENDING", "UNKNOWN"]) assert.equal(payoutUnresolved({ status }), true);
  for (const status of ["FAILED", "PAID"]) assert.equal(payoutUnresolved({ status }), false);
});

test("default settlement month follows Moscow calendar across a UTC month boundary", () => {
  assert.equal(currentMoscowMonth(new Date("2026-10-31T20:59:59Z")), "2026-10");
  assert.equal(currentMoscowMonth(new Date("2026-10-31T21:00:00Z")), "2026-11");
});
