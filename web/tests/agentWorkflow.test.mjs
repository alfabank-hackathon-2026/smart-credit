import assert from "node:assert/strict";
import test from "node:test";
import { agentStatus, missingNeedFields, remainingAssignmentTime, reservedPlaces, toggleCompared } from "../src/pages/agent/agentWorkflow.ts";

test("an offer reserves a place until its deadline, along with accepted assignments", () => {
  const now = Date.parse("2026-11-24T15:00:00Z");
  const rows = [
    { stage: "OFFERED", expiresAt: "2026-11-24T15:05:00Z" },
    { stage: "OFFERED", expiresAt: "2026-11-24T15:00:00Z" },
    { stage: "PENDING_ACTIVATION" },
    { stage: "ACTIVE" },
    { stage: "CLOSED" },
  ];
  assert.equal(reservedPlaces(rows, now), 3);
  assert.equal(remainingAssignmentTime(rows[0].expiresAt, now), "5:00");
  assert.equal(agentStatus(rows[1], now), "EXPIRED");
});

test("comparison allows up to three products and lets the agent remove a selection", () => {
  assert.deepEqual(toggleCompared(["a", "b"], "c"), ["a", "b", "c"]);
  assert.deepEqual(toggleCompared(["a", "b", "c"], "d"), ["a", "b", "c"]);
  assert.deepEqual(toggleCompared(["a", "b", "c"], "b"), ["a", "c"]);
});

test("an open need preserves missing values and asks for an explanation for an unspecified use", () => {
  assert.deepEqual(missingNeedFields({ purpose: "OTHER", requested_amount_kopecks: 50000 }), ["срок", "пояснение цели"]);
  assert.deepEqual(missingNeedFields({ purpose: "EQUIPMENT", requested_amount_kopecks: 50000, requested_term_months: 12 }), []);
});

test("prepared packages remain agent work before and after the application changes", () => {
  const row = { stage: "ACTIVE", application: { version: 4, status: "DRAFT" }, changeSet: { status: "AWAITING_CLIENT", applicationVersion: 3 } };
  assert.equal(agentStatus(row, 0), "ACTIVE");
  row.application.version = 3;
  assert.equal(agentStatus(row, 0), "ACTIVE");
});

test("a package for an older bank request does not block the new request", () => {
  const row = {
    stage: "ACTIVE",
    application: { version: 3, status: "NEEDS_INFO", infoRequest: { id: "current" } },
    changeSet: { status: "AWAITING_CLIENT", applicationVersion: 3, requestId: "previous" },
  };
  assert.equal(agentStatus(row, 0), "ACTIVE");
});

test("after the client sends a bank response the agent waits for the next request", () => {
  const row = { stage: "ACTIVE", application: { status: "NEEDS_INFO", version: 2 }, changeSet: { status: "APPLIED" } };
  assert.equal(agentStatus(row, 0), "WAITING_BANK");
  row.application.infoRequest = { id: "next-request" };
  assert.equal(agentStatus(row, 0), "ACTIVE");
  row.application.status = "FORMALIZING";
  assert.equal(agentStatus(row, 0), "WAITING_CLIENT");
});


test("the agent decides recommendations and bank offers; the client only signs", () => {
  const row = { stage: "ACTIVE", recommendation: { status: "AWAITING_CLIENT" } };
  assert.equal(agentStatus(row, 0), "ACTIVE");
  row.application = { status: "OFFER_AVAILABLE" };
  assert.equal(agentStatus(row, 0), "ACTIVE");
  row.application.status = "FORMALIZING";
  assert.equal(agentStatus(row, 0), "WAITING_CLIENT");
});
