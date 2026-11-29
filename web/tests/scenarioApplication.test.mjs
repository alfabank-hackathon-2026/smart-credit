import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

test("scenario financial inputs carry the cash flow conditions and current periods", async t => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { scenarioInput } = await server.ssrLoadModule("/src/demo/applicationData.ts");
  const { demoCompanies } = await server.ssrLoadModule("/src/lib/demoCompanies.ts");
  const now = new Date("2026-11-29T12:00:00Z");
  const approval = scenarioInput(demoCompanies[0], now);
  assert.equal(approval.financials.months.length, 12);
  assert.equal(approval.financials.months[0].period, "2025-11");
  assert.equal(approval.financials.months[11].period, "2026-10");
  assert.equal(approval.financials.months[0].operating_receipts_kopecks, 100000000);
  assert.equal(approval.financials.months[0].variable_costs_kopecks, 40000000);
  assert.equal(approval.financials.provenance.quality, "DECLARED");
  assert.equal(approval.financials.provenance.is_mock, true);
  assert.equal(approval.financials.debt_payments.length, 24);
  assert.equal(approval.financials.debt_payments[0].period, "2026-12");
  assert.equal(approval.financials.debt_payments[0].amount_kopecks, 6800000);
  assert.equal(approval.preferences.minimum_useful_amount_kopecks, 100000000);
  const counter = scenarioInput(demoCompanies[4], now);
  assert.equal(counter.preferences.minimum_useful_amount_kopecks, 100000000);
  assert.equal(counter.preferences.max_term_months, 36);
  assert.notDeepEqual(counter.financials, approval.financials);
  const gap = scenarioInput(demoCompanies[5], now);
  assert.equal(gap.financials.months[0].variable_costs_kopecks, 57000000);
  assert.deepEqual(gap.financials.debt_payments, []);
});

test("scenario documents match server requirement periods, including a different calendar year", async t => {
  const server = await createServer({ configFile: false, logLevel: "silent", server: { middlewareMode: true, watch: null, ws: false } });
  t.after(() => server.close());
  const { scenarioDocument } = await server.ssrLoadModule("/src/demo/applicationData.ts");
  const { demoCompanies } = await server.ssrLoadModule("/src/lib/demoCompanies.ts");
  const statement = await scenarioDocument(demoCompanies[0], {
    code: "CASH_FLOW", accepted_document_types: ["BANK_STATEMENT"], period: { from: "2026-02-01", to: "2027-01-31" },
  });
  assert.equal(statement.type, "BANK_STATEMENT");
  assert.match(statement.text, /Начало периода: 2026-02-01/);
  assert.match(statement.text, /Конец периода: 2027-01-31/);
  assert.match(statement.text, /Дата: 2026-02-02/);
  assert.match(statement.text, /Дата: 2027-01-25/);
  assert.doesNotMatch(statement.text, /2025-10/);
  assert.match(statement.text, /Всего поступлений: 12000000.00/);
  const report = await scenarioDocument(demoCompanies[0], {
    code: "BUSINESS_RESULT", accepted_document_types: ["ACCOUNTING_REPORT"], period: { from: "2026-01-01", to: "2026-12-31" },
  });
  assert.match(report.text, /Период покрытия: 2026-01-01 - 2026-12-31/);
});
