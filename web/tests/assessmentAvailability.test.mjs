import assert from "node:assert/strict";
import test from "node:test";
import { offerBasis } from "../src/lib/assessmentAvailability.ts";

const now = Date.parse("2026-10-26T12:00:00Z");
const expired = { candidate_id: "old", valid_until: "2026-10-26T12:00:00Z" };
const current = { candidate_id: "new", valid_until: "2026-10-27T12:00:00Z" };
const data = { freshness: "CURRENT", assessment: { status: "READY_FOR_CONFIRMATION", valid_until: current.valid_until, candidates: [expired, current] } };

test("only unexpired candidates from a current assessment can be confirmed", () => {
  assert.deepEqual(offerBasis(data, now).candidates, [current]);
  for (const freshness of ["PENDING", "STALE", "NOT_RUN"]) {
    assert.deepEqual(offerBasis({ ...data, freshness }, now).candidates, []);
  }
  assert.deepEqual(offerBasis(data, Date.parse(current.valid_until)).candidates, []);
  assert.equal(offerBasis(data, Date.parse(current.valid_until)).freshness, "STALE");
});

test("pending v2 data does not become an unrestricted legacy offer", () => {
  assert.equal(offerBasis(null, now), null);
  assert.deepEqual(offerBasis({ case_status: "SCORING", freshness: "PENDING", assessment: null }, now),
    { freshness: "PENDING", status: undefined, candidates: [] });
});

test("manual review without a result is neither pending nor expired", () => {
  for (const freshness of ["PENDING", "NOT_RUN"]) {
    assert.deepEqual(offerBasis({ case_status: "MANUAL_REVIEW", freshness, assessment: null }, now),
      { freshness: "NOT_RUN", status: undefined, candidates: [] });
  }
});
