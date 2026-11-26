import assert from "node:assert/strict";
import test from "node:test";
import { maximumTerm, preferenceAmountError } from "../src/pages/client/clientPreferences.ts";

test("assessment preferences accept an omitted term or 1–120 months", () => {
  assert.deepEqual(maximumTerm(""), { value: undefined, error: null });
  assert.deepEqual(maximumTerm("120"), { value: 120, error: null });
  for (const invalid of ["0", "121", "1.2", "1e2"]) {
    assert.equal(maximumTerm(invalid).value, undefined);
    assert.match(maximumTerm(invalid).error, /1 до 120/);
  }
});

test("assessment preference amounts must be positive and a minimum cannot exceed the request", () => {
  assert.equal(preferenceAmountError(undefined), null);
  assert.equal(preferenceAmountError(100, 100), null);
  for (const invalid of [null, 0, -1, Number.MAX_SAFE_INTEGER + 1]) {
    assert.match(preferenceAmountError(invalid), /сумм/);
  }
  assert.match(preferenceAmountError(101, 100), /больше запрошенной/);
  assert.match(preferenceAmountError(100, 0), /сначала/i);
});
