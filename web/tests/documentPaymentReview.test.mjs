import assert from "node:assert/strict";
import test from "node:test";
import { reviewDocuments } from "../src/assistant/documentReview.ts";

const period = { from: "2025-11-01", to: "2026-10-31" };
const payment = (fingerprint, number, line, extra = {}) => ({
  fingerprint, number, line, end_line: line + 6, date: "2025-11-10", amount: "250000.00", direction: "credit",
  counterparty: "Пекарня", account_suffix: "0012", purpose: "Поставка", ...extra,
});
const unchanged = payment("stable", "202", 32, { direction: "debit", amount: "50000.00" });
const original = payment("first", "101", 15, { counterparty: "Север" });
const replacement = payment("replacement", "118", 17, { counterparty: "Восток", account_suffix: "0019", purpose: "Новый заказ" });

function version(id, rows, overrides = {}) {
  const account = overrides.account ?? "40702810000000000001";
  const fields = { account, currency: "RUB", inn: "7707083893", period_from: period.from, period_to: period.to,
    opening: "100000.00", credits: "250000.00", debits: "50000.00", closing: "300000.00", ...overrides.fields };
  return {
    document: { id, file_name: id + ".txt", document_type: "BANK_STATEMENT", requirement_id: "cash", sha256: id,
      uploaded_at: "2026-11-28T01:00:0" + id + "Z" },
    analysis: { profile_version: "statement-checks-v2", state: "ready", revision: 1,
      fields: Object.entries(fields).map(([key, value], index) => ({ key, label: key, value, source: "Строка " + (index + 1) })),
      checks: ["owner", "totals", "balance", "period"].map(code => ({ code, label: code, message: code, status: "passed" })),
      payment_evidence: { rows, complete: true, count: rows.length, digest: rows.map(r => r.fingerprint).sort().join(",") },
      ...overrides.analysis },
  };
}

test("equal totals still expose a replaced payment, with one request referencing both originals", async () => {
  const out = await reviewDocuments([version("1", [original, unchanged]), version("2", [replacement, unchanged])], {});
  const changed = out.findings.find(f => f.kind === "comparison" && f.message.includes("101"));
  assert.match(changed.message, /118/);
  assert.match(changed.message, /Север/);
  assert.match(changed.message, /Восток/);
  for (const label of ["1.txt", "2.txt", "№101", "№118"]) assert.equal(changed.message.split(label).length, 2);
  assert.doesNotMatch(changed.message, /Только в|строка 15|строка 17/u);
  assert.match(changed.message, /250\s000 ₽/);
  assert.match(changed.action, /выписк|плат[её]ж/iu);
  assert.match(changed.action, /№101.*№118.*контрагента/u);
  assert.doesNotMatch(changed.action, /\.txt|строка/u);
  assert.deepEqual(changed.sources.map(({ documentId, line }) => [documentId,line]), [["1",15],["2",17]]);
  assert.deepEqual(out.requestSources.map(({ documentId, line }) => [documentId,line]), [["1",15],["2",17]]);
  assert.equal(out.suggestedRequest.split("\n").length, 1);
  assert.match(out.suggestedRequest, /101/);
  assert.match(out.suggestedRequest, /118/);
});

test("ordering, coordinates and repeated copies produce no payment issue", async () => {
  const first = version("1",[original, unchanged]);
  const next = version("2",[{ ...unchanged, line: 7, end_line: 13 }, { ...original, line: 20, end_line: 26 }]);
  const out = await reviewDocuments([next,first],{});
  assert.equal(out.suggestedRequest,"");
  assert.equal(out.findings.filter(f => f.kind === "comparison").length,0);
});

test("equally named uploads still identify the earlier and later payment", async () => {
  const first = version("1", [original]), next = version("2", [replacement]);
  first.document.file_name = next.document.file_name = "Выписка.txt";
  const result = await reviewDocuments([next, first], {});
  const change = result.findings.find(f => f.kind === "comparison");
  assert.match(change.message, /предыдущей версии.*№101.*новой версии.*№118/su);
  assert.deepEqual(change.sources.map(s => s.documentId), ["1", "2"]);
});

test("detects an added or removed transaction, including a change in multiplicity", async () => {
  for (const [before, after] of [[[original], [original, unchanged]], [[original, unchanged], [unchanged]], [[original, original], [original]]]) {
    const out = await reviewDocuments([version("1",before),version("2",after)],{});
    assert.ok(out.findings.some(f => f.kind === "comparison" && f.sources?.length));
    assert.match(out.suggestedRequest, /плат[её]ж/iu);
  }
});

test("generates one version question across affected balances and multiple revisions of the same period", async () => {
  const out = await reviewDocuments([version("1",[original]),version("2",[replacement],{fields:{credits:"290000.00",closing:"340000.00"}}),
    version("3",[payment("third","150",11)],{fields:{credits:"295000.00",closing:"345000.00"}})],{});
  assert.equal(out.suggestedRequest.split("\n").length,1);
  assert.match(out.suggestedRequest,/верси/iu);
  for (const number of ["101", "118", "150"]) assert.ok(out.suggestedRequest.includes("№" + number));
  assert.deepEqual(new Set(out.requestSources.map(s=>s.documentId)),new Set(["1","2","3"]));
});

test("separate accounts are never compared and unavailable detail is explicit for old reports", async () => {
  const out = await reviewDocuments([version("1",[original]),version("2",[replacement],{account:"40702810000000000009"})],{});
  assert.equal(out.suggestedRequest,"");
  const legacy = await reviewDocuments([version("1",[],{analysis:{payment_evidence:undefined}}),version("2",[replacement])],{});
  assert.equal(legacy.suggestedRequest,"");
  assert.ok(legacy.findings.some(f=>f.kind==="limitation" && /плат[её]ж/iu.test(f.message)));
});

test("bounded reports can detect a ledger difference but never invent row locations", async () => {
  const large = digest => ({analysis:{payment_evidence:{complete:false,count:300,digest,rows:[]}}});
  const out = await reviewDocuments([version("1",[],large("digest-a")),version("2",[],large("digest-b"))],{});
  assert.match(out.suggestedRequest,/плат[её]ж/iu);
  assert.equal(out.requestSources.length,0);
  const same = await reviewDocuments([version("1",[],large("digest-a")),version("2",[],large("digest-a"))],{});
  assert.equal(same.suggestedRequest,"");
});

test("a replacement request requires a confirmed payment version before closing the difference", async () => {
  const first = version("1", [original]), second = version("2", [replacement]);
  const requirements = [{ id: "cash", label: "Выписка", kind: "DOCUMENT", status: "PROVIDED",
    document_ids: ["3"], excluded_document_ids: ["1", "2"] }];
  const partial = version("3", [original], { analysis: { state: "partial", checks: [] } });
  const open = await reviewDocuments([first, second, partial], { requirements });
  assert.match(open.suggestedRequest, /№101/);
  assert.match(open.suggestedRequest, /№118/);
  assert.equal(open.requestSources.length, 2);
  const uploaded = version("3", [original]);
  assert.match((await reviewDocuments([first, second, uploaded], { requirements })).suggestedRequest, /№118/);
  const response = version("3", [original], {analysis:{reply_to_document_ids:["1", "2"]}});
  for (const context of [{ requirements }, {}]) {
    const resolved = await reviewDocuments([first, second, response], context);
    assert.equal(resolved.suggestedRequest, "");
    assert.ok(resolved.findings.some(f => f.kind === "comparison" && /подтверждена/iu.test(f.message) && !f.action));
  }
  for (const reply of [
    { ...partial, analysis: { ...partial.analysis, reply_to_document_ids: ["1","2"] } },
    version("3", [original], {analysis:{reply_to_document_ids:["another"]}}),
    version("3", [original], {analysis:{reply_to_document_ids:["1","2"]}, account:"40702810000000000009"}),
  ]) assert.match((await reviewDocuments([first, second, reply], {})).suggestedRequest, /№118/);
  const thirdVersion = await reviewDocuments([first, second, version("3", [payment("third", "150", 15)])], { requirements });
  assert.match(thirdVersion.suggestedRequest, /№150/);
});

test("different profiles expose changes in shared payment fields without asserting full equality", async () => {
  const first = version("1", [original], {analysis:{format:"1CClientBankExchange-1.03-UTF8"}});
  const second = version("2", [replacement], {analysis:{format:"bank-statement-table-v1"}});
  const out = await reviewDocuments([first, second], {});
  assert.match(out.suggestedRequest, /№101/);
  assert.match(out.suggestedRequest, /№118/);
  assert.deepEqual(out.requestSources.map(s => s.documentId), ["1", "2"]);
  assert.ok(out.findings.some(f => f.kind === "limitation" && /платежей/iu.test(f.message)));
  const third = version("3", [replacement], {analysis:{format:"1CClientBankExchange-1.03-UTF8"}});
  const mixed = await reviewDocuments([first, second, third], {});
  assert.match(mixed.suggestedRequest, /№118/);
  assert.deepEqual(mixed.requestSources.map(s => s.documentId), ["1", "2", "3"]);
  assert.equal(mixed.suggestedRequest.match(/Сверьте платежи/gu).length, 1);
  const copy = version("3", [{ ...original, fingerprint: "different-schema" }], {analysis:{format:"bank-statement-table-v1", reply_to_document_ids:["1", "2"]}});
  const matched = await reviewDocuments([first, copy], {});
  assert.equal(matched.suggestedRequest, "");
  assert.ok(matched.findings.some(f => f.kind === "limitation"));
  const baseline = version("2", [replacement], {analysis:{format:"1CClientBankExchange-1.03-UTF8"}});
  const requirement = { id: "cash", kind: "DOCUMENT", label: "Выписка", status: "PROVIDED", document_ids: ["3"], excluded_document_ids: ["1", "2"] };
  const notConfirmed = await reviewDocuments([first, baseline, copy], {requirements:[requirement]});
  assert.match(notConfirmed.suggestedRequest, /№101/);
  assert.ok(!notConfirmed.findings.some(f => f.message.includes("подтверждена ответом")));
  const clipped = version("2", [{ ...replacement, number: "123456789012345678901234…" }], {analysis:{format:"bank-statement-table-v1"}});
  assert.equal((await reviewDocuments([first, clipped], {})).suggestedRequest, "");
});

test("a matched payment in different profiles exposes only verifiable changes to its details", async () => {
  const old = version("1", [original], { analysis: { format: "1CClientBankExchange-1.03-UTF8" } });
  const review = fields => reviewDocuments([old, version("2", [{ ...original, line: 21, ...fields }],
    { analysis: { format: "bank-statement-table-v1" } })], {});
  for (const [fields, label] of [
    [{ account_suffix: "0019" }, /сч[её]т/iu], [{ purpose: "Аренда" }, /назначение/iu], [{ counterparty: "Юг" }, /контрагента/iu],
  ]) {
    const result = await review(fields);
    assert.match(result.suggestedRequest, /№101/u);
    assert.match(result.suggestedRequest, label);
    assert.deepEqual(result.requestSources, [{ documentId: "1", line: 15 }, { documentId: "2", line: 21 }]);
  }
  const unknown = await review({ account_suffix: original.account_suffix, counterparty: "Юг…", purpose: "" });
  assert.equal(unknown.suggestedRequest, "");
  assert.ok(unknown.findings.some(f => f.kind === "limitation"));
});
