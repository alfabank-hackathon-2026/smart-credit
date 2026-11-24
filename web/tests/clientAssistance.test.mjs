import assert from "node:assert/strict";
import { test } from "node:test";
import { normalizeNeed, recommendationChoice } from "../src/pages/client/clientAssistanceState.ts";

test("an incomplete need omits unanswered fields and never sends zeros", () => {
  assert.deepEqual(normalizeNeed({ term: "", description: "  " }), { fields: {}, errors: {} });
  const invalid = normalizeNeed({ amount: 0, term: "0", payment: null });
  assert.deepEqual(invalid.fields, {});
  assert.deepEqual(Object.keys(invalid.errors).sort(), ["amount", "payment", "term"]);
});

test("a credit need preserves optional payment and amount as kopecks", () => {
  const result = normalizeNeed({
    purpose: "OTHER", description: "  Закупка и ремонт  ", amount: 100_000, term: "12", payment: 5000, minimum: 75_000,
  });
  assert.deepEqual(result, {
    fields: {
      purpose: "OTHER", purpose_description: "Закупка и ремонт", requested_amount_kopecks: 100_000,
      requested_term_months: 12, max_payment_kopecks: 5000, minimum_useful_amount_kopecks: 75_000,
    },
    errors: {},
  });
  assert.ok(normalizeNeed({ term: "", amount: 100_000, minimum: 100_001 }).errors.minimum);
});

test("selection requires explicit transfer only when the draft product changes", () => {
  assert.deepEqual(recommendationChoice("same", "same", false), { productId: "same" });
  assert.deepEqual(recommendationChoice("new", undefined, false), { productId: "new" });
  assert.equal(recommendationChoice("new", "old", false), undefined);
  assert.deepEqual(recommendationChoice("new", "old", true), { productId: "new", move: true });
});
