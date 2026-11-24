import assert from "node:assert/strict";
import test from "node:test";
import {
  assignmentStage, changeSetStatus, needFromForm, occupiesAgentSlot, submitProblems,
} from "../src/assistance/rules.ts";

test("a draft fills the assistance request without turning unknown values into zeros", () => {
  assert.deepEqual(needFromForm({ purpose: "EQUIPMENT", term_months: 12 }), {
    purpose: "EQUIPMENT",
    requested_term_months: 12,
  });
  assert.deepEqual(needFromForm(null), {});
});

test("a reserved offer expires at its deadline and an accepted offer waits for activation", () => {
  const deadline = new Date(10000).toISOString();
  const offer = { stage: "OFFERED", expiresAt: deadline };
  assert.equal(assignmentStage(offer, 9999), "OFFERED");
  assert.equal(assignmentStage(offer, 10000), "EXPIRED");
  const accepted = { stage: "PENDING_ACTIVATION", expiresAt: deadline, activatesAt: 11000 };
  assert.equal(assignmentStage(accepted, 10500), "PENDING_ACTIVATION");
  assert.equal(assignmentStage(accepted, 11000), "ACTIVE");
  assert.equal(assignmentStage({ ...accepted, stage: "CLOSED" }, 11000), "CLOSED");
  assert.equal(occupiesAgentSlot("OFFERED"), true);
  assert.equal(occupiesAgentSlot("EXPIRED"), false);
});

test("a package is stale when the reviewed application or bank request has changed", () => {
  const packageForInfo = { status: "AWAITING_CLIENT", applicationVersion: 4, requestId: "request" };
  assert.equal(changeSetStatus(packageForInfo, 4, "request"), "AWAITING_CLIENT");
  assert.equal(changeSetStatus(packageForInfo, 4, "different"), "STALE");
  assert.equal(changeSetStatus(packageForInfo, 5, "request"), "STALE");
  assert.equal(changeSetStatus({ ...packageForInfo, status: "APPLIED" }, 5, "different"), "APPLIED");
});

test("combined submission requires a complete form and the required documents", () => {
  const product = {
    purpose_tags: ["OTHER"],
    min_amount: { amount_kopecks: 1000 },
    max_amount: { amount_kopecks: 10000 },
    min_term_months: 3,
    max_term_months: 12,
    required_document_types: ["BUSINESS_PLAN"],
  };
  const form = { purpose: "OTHER", amount: { amount_kopecks: 5000 }, term_months: 12 };
  assert.notEqual(submitProblems(product, form, []), null);
  assert.notEqual(submitProblems(product, { ...form, purpose_description: "Закупка сырья и оборудование" }, []), null);
  assert.equal(submitProblems(product, { ...form, purpose_description: "Закупка сырья и оборудование" }, [
    { document_type: "BUSINESS_PLAN" },
  ]), null);
});
