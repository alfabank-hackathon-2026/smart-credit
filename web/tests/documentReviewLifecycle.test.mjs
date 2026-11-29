import assert from "node:assert/strict";
import test from "node:test";
import { completedReadLabel, needsReviewOriginal } from "../src/assistant/savedAnalysis.ts";
import { reviewDocuments } from "../src/assistant/documentReview.ts";

const period = { from: "2025-11-01", to: "2026-10-31" };
const inn = "7707083893";
const req = { id: "cash", label: "Банковская выписка", kind: "DOCUMENT", status: "PROVIDED", period };
function file(id, day, {
  account = "40702810000000000001", owner = "passed", ownerInn = inn, totals = "passed",
  balance = "passed", from = period.from, to = period.to, coverage = "passed", currency = "RUB", requirement = req.id,
} = {}) {
  const check = (code, label, status, line) => ({ code, label, status, message: label, source: "Строка " + line });
  const statuses = [
    check("owner", "Принадлежность счёта", owner, 23),
    check("totals", "Обороты и операции", totals, 10),
    check("balance", "Конечный остаток", balance, 12),
    check("period", "Период документа", coverage, 6),
  ];
  return {
    document: { id, file_name: id + ".txt", document_type: "BANK_STATEMENT", requirement_id: requirement, coverage_period: period, uploaded_at: "2026-11-" + day + "T12:00:00Z" },
    analysis: {
      document_id: id, revision: 1, profile_version: "statement-checks-v1",
      state: statuses.some(c => c.status === "issue") ? "needs_review" : statuses.some(c => c.status === "unknown") ? "partial" : "ready",
      checks: statuses, fields: Object.entries({
        account, currency, ...(owner === "unknown" ? {} : { inn: ownerInn }),
        period_from: from, period_to: to, opening: "100000.00", credits: "250000.00", debits: "50000.00", closing: "300000.00",
      }).map(([key, value], i) => ({ key, label: key, value, source: "Строка " + (i + 1) })),
    }
  };
}
const review = (files, requirement = req) => reviewDocuments(files, { inn, requirements: [requirement] });
test("full Qwen reads keep field uncertainty separate from processing and scan status", () => {
  const extraction = { code: "extraction", status: "passed" };
  const model = { code: "qwen_fields", status: "passed" };
  const report = { state: "partial", profile_version: "document-fields-qwen-v3", checks: [extraction, model] };
  assert.equal(completedReadLabel(report), "Документ прочитан.");
  assert.equal(completedReadLabel({ ...report, checks: [...report.checks, { code: "model_conflict_term", status: "unknown" }] }),
    "Документ прочитан. Проверьте отмеченные реквизиты.");
  assert.match(completedReadLabel({ ...report, checks: [extraction, { ...model, status: "unknown" }] }), /Реквизиты не удалось определить/u);
  for (const change of [{ state: "failed" }, { error_code: "ANALYSIS_TIMEOUT" }, { profile_version: "document-fields-qwen-v2" },
    { checks: [extraction] }, { checks: [model, { ...extraction, status: "unknown" }] },
    ...["ocr", "qwen_vision", "limit", "document_model_unavailable"].map(code => ({ checks: [...report.checks, { code, status: "unknown" }] }))]) {
    assert.equal(completedReadLabel({ ...report, ...change }), undefined);
  }
});
const tagged = (result, id, kind) => result.findings.filter(f => f.kind === kind && f.documentIds.includes(id));
test("a failed stored original never produces a successful read or balance", async () => {
  const input = file("unavailable", "11");
  input.analysis = { ...input.analysis, state: "failed", error_code: "STORAGE_UNAVAILABLE", fields: [], checks: [] };
  const result = await review([input]);
  assert.equal(result.documents[0].status, "unreadable");
  assert.match(result.documents[0].details[0], /Хранилище/u);
  assert.deepEqual(result.documents[0].checks, []);
  assert.equal(result.suggestedRequest, "");
});

test("a formal demo review reports counted payments while the owner's INN is still unknown", async () => {
  const input = file("bank_statement", "11", { owner: "unknown" });
  input.analysis.format = "SMART_CREDIT_DEMO_STATEMENT_TXT_V1";
  input.analysis.state = "needs_review";
  input.analysis.payment_evidence = { count: 180, rows: [], complete: false };
  const { documents: [doc], findings } = await review([input]);
  assert.equal(doc.analysisState, "needs_review");
  const [balance, owner, payments] = doc.checks;
  assert.equal(balance.state, "passed");
  assert.equal(owner.state, "unverified");
  assert.equal(payments.state, "passed");
  assert.match(payments.text, /Суммы по 180 операциям совпадают с оборотами выписки/);
  assert.ok(payments.sources.some(source => source.line === 10));
  assert.ok(!findings.some(f => /Покрытие периода.*просмотра/u.test(f.message)));
  input.analysis.payment_evidence.count = 21;
  assert.match((await review([input])).documents[0].checks[2].text, /по 21 операции /);
  input.analysis.checks.find(c => c.code === "totals").status = "issue";
  const issue = (await review([input])).documents[0].checks.find(check => check.kind === "payments");
  assert.equal(issue.state, "issue");
  assert.doesNotMatch(issue.text, /совпадают|Сверены все/);
});

test("keeps an evidenced totals problem open against incomplete, incomparable and explicitly requested replacements", async () => {
  const old = file("02-payment-total", "10", { totals: "issue" });
  for (const overrides of [
    { owner: "unknown" }, { owner: "issue", ownerInn: "7810755500" }, { ownerInn: "7810755500" },
    { account: "40702810000000000009" }, { currency: "USD" }, { from: "2025-11-02" },
    { requirement: "second" }, { totals: "unknown" },
  ]) {
    const newer = file("replacement", "11", overrides);
    for (const r of [req, { ...req, excluded_document_ids: [old.document.id], document_ids: [newer.document.id] }]) {
      const result = await review([old, newer], r);
      const finding = tagged(result, old.document.id, "issue").find(f => f.message.includes("Обороты"));
      assert.ok(finding, JSON.stringify(overrides));
      assert.match(finding.action, /операци/iu);
      assert.deepEqual(finding.sources, [{ documentId: old.document.id, line: 10 }]);
      assert.match(result.suggestedRequest, /02-payment-total/);
      assert.ok(result.requestSources.some(s => s.documentId === old.document.id && s.line === 10));
    }
  }
});
test("only the checks confirmed by a later comparable statement close", async () => {
  const old = file("first", "10", { totals: "issue", balance: "issue" });
  const newer = file("second", "11", { totals: "unknown", balance: "passed" });
  const partial = await review([newer, old]);
  assert.deepEqual(tagged(partial, "first", "issue").map(f => f.sources[0].line), [10]);
  assert.deepEqual(partial.requestSources, [{ documentId: "first", line: 10 }]);
  const fixed = file("complete", "12");
  const closed = await review([old, newer, fixed]);
  assert.deepEqual(tagged(closed, "first", "issue"), []);
  assert.equal(closed.suggestedRequest, "");
  assert.deepEqual(closed.requestSources, []);
});

test("standalone bank attachments use verified account, owner and period as their review scope", async () => {
  const old = file("old", "10", { totals: "issue" });
  const fixed = file("fixed", "11");
  delete old.document.requirement_id;
  delete fixed.document.requirement_id;
  const closed = await reviewDocuments([old, fixed], { inn });
  assert.equal(closed.suggestedRequest, "");
  fixed.document.requirement_id = "separate";
  assert.ok((await reviewDocuments([old, fixed], { inn })).suggestedRequest);
});

test("one bounded draft retains a source for every affected account when the full request is too long", async () => {
  const files = Array.from({ length: 16 }, (_, i) => file("version-" + i, "10", {
    totals: "issue", account: "407028100000000000" + String(i).padStart(2, "0"),
  }));
  const result = await review(files);
  assert.equal(result.requestSummarized, true);
  assert.ok(Array.from(result.suggestedRequest).length <= 1000);
  assert.match(result.suggestedRequest, /операци/iu);
  assert.deepEqual(result.requestSources, files.map(({ document }) => ({ documentId: document.id, line: 10 })));
});
test("a verified correction can close a short statement period only if it covers the original declared interval", async () => {
  const short = file("short", "10", { to: "2026-10-30", coverage: "issue" });
  const fixed = file("complete", "11");
  assert.equal((await review([short, fixed])).suggestedRequest, "");
  const different = file("different", "11", { from: "2026-06-01" });
  assert.ok(tagged(await review([short, different]), "short", "issue").length);
});

const plan = { id: "plan", file_name: "plan.pdf", document_type: "BUSINESS_PLAN" };
const planText = ["Тип документа: BUSINESS_PLAN", "Валюта: RUB", "Сумма кредита: 1200000.00", "Срок: 18 месяцев"].join("\n");
const profile = { code: "profile", label: "Формат документа", status: "unknown", message: "Проверьте оригинал." };
const extracted = { document_id: plan.id, state: "partial", profile_version: "v2", format: "Apache Tika",
  checks: [profile], fields: [], extracted_text: planText };

test("compares text extracted on demand and links to its exact lines without downloading the original", async () => {
  assert.equal(needsReviewOriginal(extracted, plan.file_name), false);
  const result = await reviewDocuments([{ document: plan, analysis: extracted, load() { assert.fail("unexpected original read"); } }],
    { amountKopecks: 100_000_000, termMonths: 7 });
  assert.deepEqual(result.requestSources, [{ documentId: plan.id, line: 3 }, { documentId: plan.id, line: 4 }]);
  assert.equal(result.documents[0].status, "partial");
  assert.ok(result.documents[0].details.some(line => line.includes(profile.message)));
  assert.equal(result.documents[0].recognizedScan, false);
  assert.match(result.suggestedRequest, /сумму кредита/u);
  assert.match(result.suggestedRequest, /срок кредита/u);
});

test("OCR discrepancies stay tentative, keeping the draft clear and linking the OCR line for a manual check", async () => {
  const result = await reviewDocuments([{ document: plan, analysis: { ...extracted, checks: [
    { code: "ocr", status: "unknown", label: "Качество распознавания", message: "Сверьте с оригиналом." },
  ] } }], { termMonths: 7 });
  assert.equal(result.documents[0].recognizedScan, true);
  assert.equal(result.documents[0].status, "partial");
  assert.equal(result.suggestedRequest, "");
  assert.deepEqual(result.findings.find(f => f.kind === "limitation" && f.message.includes("срок")).sources, [{ documentId: plan.id, line: 4 }]);
});

test("old unsupported reports can read browser-supported originals on request; failed and formal reports retain the saved result", async () => {
  const legacy = { state: "partial", profile_version: "v1", fields: [], checks: [profile] };
  assert.equal(needsReviewOriginal(legacy, "plan.txt"), true);
  assert.equal(needsReviewOriginal(legacy, "plan.iso"), false);
  assert.equal(needsReviewOriginal({ ...legacy, state: "failed" }, "plan.txt"), false);
  const result = await reviewDocuments([{ document: { ...plan, file_name: "plan.txt" }, analysis: legacy, load: async () => new Blob([planText]) }],
    { termMonths: 7 });
  assert.deepEqual(result.requestSources, [{ documentId: plan.id, line: 4 }]);
  assert.ok(result.documents[0].details.some(line => line.includes(profile.message)));
  const structured = file("structured", "12", { totals: "issue" });
  structured.analysis.format = "1CClientBankExchange-1.03-UTF8";
  structured.analysis.extracted_text = planText;
  assert.equal(needsReviewOriginal(structured.analysis, "account.docx"), false);
  assert.ok((await review([structured])).findings.some(f => f.kind === "issue" && f.sources?.some(s => s.line === 10)));
});

test("an incomplete, wrong-type or OCR replacement cannot clear a form discrepancy from extracted text", async () => {
  const version = (id, day, text, checks = []) => ({
    document: { ...plan, id, requirement_id: "plan", uploaded_at: "2026-11-" + day + "T12:00:00Z" },
    analysis: { ...extracted, document_id: id, format: "document-text", extracted_text: text + "\nИНН: " + inn, checks },
  });
  const old = version("old", 10, planText);
  const fixed = planText.replace("18 месяцев", "7 месяцев");
  const context = { inn, termMonths: 7, requirements: [
    { id: "plan", kind: "DOCUMENT", label: "Бизнес-план", status: "PROVIDED", excluded_document_ids: ["old"], document_ids: ["new"] },
  ] };
  for (const next of [version("new", 11, planText.replace("Срок:", "Примечание:")),
    version("new", 11, fixed.replace("BUSINESS_PLAN", "PATENT")),
    version("new", 11, fixed, [{ ...profile, code: "ocr" }])]) {
    const result = await reviewDocuments([old, next], context);
    assert.ok(result.requestSources.some(s => s.documentId === "old" && s.line === 4));
  }
  assert.equal((await reviewDocuments([old, version("new", 11, fixed)], context)).suggestedRequest, "");
});
