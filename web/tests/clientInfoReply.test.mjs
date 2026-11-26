import assert from "node:assert/strict";
import test from "node:test";
import { isCompanyReplyField, mergeRequestedProfile } from "../src/pages/client/clientInfoReply.ts";

const snapshot = { inn: "7707083893", name: "Snapshot", okved: "10.71", registered_at: "2020-01-01", legal_form: "LLC" };
const updated = {
  ...snapshot,
  name: "Current company name",
  profile_schema_version: 2,
  tax_periods: [{ from: "2020-01-01", regimes: ["USN_INCOME"], vat_status: "UNKNOWN" }],
  financial_basis: "ACCOUNTING",
};

test("the current profile supplies requested fields without silently replacing the application snapshot", () => {
  assert.ok(isCompanyReplyField("company.tax_periods"));
  assert.ok(!isCompanyReplyField("company.name"));
  const result = mergeRequestedProfile(snapshot, updated, ["company.tax_periods"]);
  assert.deepEqual(result.missing, []);
  assert.deepEqual(result.company, { ...snapshot, profile_schema_version: 2, tax_periods: updated.tax_periods });
});

test("missing or empty requested data cannot be passed as a completed reply", () => {
  const result = mergeRequestedProfile(snapshot, { ...updated, tax_periods: [] }, ["company.tax_periods", "company.obligations_as_of"]);
  assert.deepEqual(result.missing, ["company.tax_periods", "company.obligations_as_of"]);
});
