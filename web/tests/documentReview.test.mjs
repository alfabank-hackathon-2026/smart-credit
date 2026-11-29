import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { reviewDocuments } from "../src/assistant/documentReview.ts";
import { sourceWindow } from "../src/assistant/documentEvidence.ts";

const period = { from: "2025-10-01", to: "2026-09-30" };
const req = { id: "cash", kind: "DOCUMENT", label: "Выписка", status: "MISSING", required_at: "ASSESSMENT", accepted_document_types: ["BANK_STATEMENT"], period };
const single = (file, text, meta = {}) => ({ document: { id: file, file_name: file, document_type: "BANK_STATEMENT", ...meta }, blob: new Blob([text]) });
const source = path => readFile(new URL("../../demo/jury-documents/" + path, import.meta.url));
const bankFile = async (path, meta) => single("Выписка.txt", await source(path), meta);

test("conflicting credit amounts keep both sources and never become a single accepted amount", async () => {
  for (const [amounts, conflict] of [[["100.00"], false], [["100.00", "100,00"], false], [["100.00", "200.00"], true], [["200.00", "100.00"], true]]) {
    const text = ["Тип документа: BUSINESS_PLAN", "Валюта: RUB", ...amounts.map(amount => "Сумма кредита: " + amount), "Срок: 12 месяцев"].join("\n");
    const file = single("план.txt", text, { document_type: "BUSINESS_PLAN" });
    const report = { state: "partial", format: "document-text", fields: [], checks: [], extracted_text: text };
    for (const input of [file, { document: file.document, analysis: report }]) {
      const result = await reviewDocuments([input], { amountKopecks: 10000, termMonths: 12 });
      const amountDetails = result.documents[0].details.filter(item => item.startsWith("Запрошенная сумма:"));
      const finding = result.findings.find(item => item.message.includes("указаны разные значения"));
      if (!conflict) {
        assert.equal(finding, undefined);
        assert.equal(amountDetails.length, 1);
        continue;
      }
      assert.equal(result.documents[0].status, "partial");
      assert.equal(amountDetails.length, 0);
      assert.equal(finding.kind, "issue");
      for (const amount of amounts) assert.ok(finding.message.includes(amount));
      assert.deepEqual(finding.sources, [3, 4].map(line => ({ documentId: file.document.id, line })));
      assert.match(result.suggestedRequest, /Уточните, какое значение/u);
    }
    if (conflict) {
      const scan = await reviewDocuments([{ document: file.document, analysis: { ...report, checks: [{ code: "ocr", status: "unknown", label: "Скан", message: "Сверьте текст" }] } }], {});
      assert.equal(scan.findings.find(item => item.message.includes("указаны разные значения")).kind, "limitation");
      assert.equal(scan.suggestedRequest, "");
    }
  }
});

test("a first check of the liquidation demo explains verified balances and pending checks with evidence", async () => {
  const input = await bankFile("03_llc_liquidation/bank_statement.txt");
  input.analysis = { state: "not_analyzed", profile_version: "statement-checks-v2", fields: [], checks: [] };
  const [doc] = (await reviewDocuments([input], { inn: "7707083893" })).documents;
  assert.equal(doc.status, "partial");
  assert.equal(doc.analysisState, undefined);
  assert.doesNotMatch(doc.details.join(" "), /Результата проверки пока нет|statement-checks/);
  const [balance, owner, payments] = doc.checks;
  assert.equal(balance.state, "passed");
  assert.equal(balance.shortText.replace(/\s/gu, " "), "Остаток сходится — 2 900 000 ₽.");
  assert.match(balance.text.replace(/\s/gu, " "), /500 000 \+ 12 000 000 − 9 600 000 = 2 900 000 ₽/);
  assert.deepEqual(balance.sources.map(s => s.line), [15, 16, 17, 18]);
  assert.equal(owner.state, "unverified");
  assert.match(owner.text, /ИНН/);
  assert.deepEqual(owner.sources.map(s => s.line), [7]);
  assert.equal(payments.state, "unverified");
  assert.match(payments.text, /платеж|операци/iu);
});

test("a mismatch stays tied to the four source rows and OCR never confirms a balance or owner", async () => {
  const text = ["Валюта: RUB", "Входящий остаток: 1,01", "Всего поступлений: 2,02",
    "Всего списаний: 1,00", "Исходящий остаток: 2,02", "ИНН владельца: 7707083893"].join("\n");
  const input = single("Выписка.txt", text);
  const review = async file => (await reviewDocuments([file], { inn: "7707083893" })).documents[0];
  const [balance, owner] = (await review(input)).checks;
  assert.equal(balance.state, "issue");
  assert.match(balance.text, /1,01 \+ 2,02 − 1 ≠ 2,02 ₽/);
  assert.deepEqual(balance.sources.map(s => s.line), [2, 3, 4, 5]);
  assert.equal(owner.state, "passed");
  const scanned = await review({ ...input, analysis: { state: "partial", format: "Apache Tika",
    fields: [], extracted_text: text, checks: [{ code: "ocr", status: "unknown", label: "Скан", message: "Проверьте оригинал." }] } });
  assert.ok(scanned.checks.every(check => check.state === "unverified"));
  assert.equal(scanned.checks[0].shortText, undefined);
  assert.match(scanned.checks[0].text, /оригинал/iu);
  const incomplete = await review(single("Без остатка.txt", text.replace("Входящий остаток:", "Прочее:")));
  assert.equal(incomplete.checks[0].state, "unverified");
  assert.doesNotMatch(incomplete.checks[0].text, /[=≠]/u);
});

test("reads actual statement bytes and distinguishes account inflows from revenue", async () => {
  const result = await reviewDocuments([await bankFile("01_llc_approval/bank_statement.txt", { requirement_id: req.id })], { requirements: [req] });
  assert.equal(result.documents[0].status, "partial");
  assert.match(result.documents[0].details.join(" "), /Поступления.*12\s000\s000.*строка/u);
  assert.doesNotMatch(result.documents[0].details.join(" "), /выручка/iu);
  assert.ok(result.findings.every(item => item.kind === "limitation"));
  assert.equal(result.suggestedRequest, "");
});

test("quoted CSV field pairs keep decimal commas and distinguish a bank's own identifier", async () => {
  const file = single("отчёт.csv", ['"Банк","Банк клиента"', '"ИНН","1111111111"', '"Срок кредита","7 месяцев"', '"Сумма кредита","10,05"', '"Валюта","RUB"'].join("\n"), { document_type: "BUSINESS_PLAN" });
  const result = await reviewDocuments([file], { inn: "2222222222", amountKopecks: 1005, termMonths: 8 });
  assert.match(result.suggestedRequest, /срок кредита/);
  assert.doesNotMatch(result.suggestedRequest, /ИНН|сумму кредита/);
  assert.match(result.documents[0].details.join(" "), /Запрошенная сумма: 10,05 ₽ \(CSV, строка 4\)/);
});

test("flags an unverified arithmetic discrepancy for human review without asking the client to correct it", async () => {
  const result = await reviewDocuments([await bankFile("negative/statement_bad_totals.txt", { requirement_id: req.id })], { requirements: [req] });
  assert.ok(result.findings.some(f => f.message.includes("Конечный остаток") && f.documentIds.includes("Выписка.txt")));
  assert.deepEqual(result.requirementIds, []);
  assert.deepEqual(result.documentTypes, []);
  assert.equal(result.suggestedRequest, "");
});

test("reports only the uncovered interval, compares explicit fields with the current form", async () => {
  const docs = [await bankFile("negative/statement_wrong_period.txt", { requirement_id: req.id }),
    single("план.txt", await source("01_llc_approval/business_plan.txt"), { document_type: "BUSINESS_PLAN" })];
  const result = await reviewDocuments(docs, { inn: "7800000000", amountKopecks: 100, termMonths: 7, purpose: "EQUIPMENT", requirements: [req] });
  assert.ok(result.findings.some(f => f.kind === "limitation" && /Покрытие периода/.test(f.message)));
  assert.doesNotMatch(result.suggestedRequest, /2025-10-01 — 2026-08-31/);
  assert.match(result.suggestedRequest, /ИНН/);
  assert.match(result.suggestedRequest, /сумму кредита/);
  assert.match(result.suggestedRequest, /срок кредита/);
  assert.match(result.suggestedRequest, /цель кредита/);
});

const oneC = (from, to, opening, credit, close, account = "40702810000000000001") => [
  "1CClientBankExchange", "СекцияРасчСчет", "ДатаНачала=" + from, "ДатаКонца=" + to, "РасчСчет=" + account,
  "НачальныйОстаток=" + opening, "ВсегоПоступило=" + credit, "ВсегоСписано=0.00", "КонечныйОстаток=" + close,
  "КонецРасчСчет", "СекцияДокумент=Платежное поручение", "ПлательщикИНН=1111111111", "КонецДокумента", "КонецФайла",
].join("\n");

test("unverified 1C previews with missing operations and ownership keep fields visible without a cross-statement verdict", async () => {
  const docs = [
    single("01.txt", oneC("01.01.2026", "31.01.2026", "100,00", "0.00", "100.00"), { requirement_id: "cash" }),
    single("02.txt", oneC("01.02.2026", "28.02.2026", "99.00", "3.00", "102.00"), { requirement_id: "cash" }),
  ];
  const result = await reviewDocuments(docs, { inn: "2222222222", requirements: [{ ...req, period: { from: "2026-01-01", to: "2026-02-28" } }] });
  assert.equal(result.documents[0].status, "partial");
  assert.ok(result.documents[0].details.some(line => /Поступления.*строка/.test(line)));
  assert.ok(result.findings.some(f => f.kind === "limitation" && /владельца/.test(f.message)));
  assert.equal(result.findings.some(f => f.kind === "comparison"), false);
  assert.equal(result.suggestedRequest, "");
});

test("does not request a historical balance correction or ordinary turnover changes", async () => {
  const create = (id, text, uploaded_at) => single(id + ".txt", text, { id, requirement_id: "cash", uploaded_at });
  const docs = [
    create("old", oneC("01.01.2026", "31.01.2026", "0", "101", "101"), "2026-03-01T00:00:00Z"),
    create("correct", oneC("01.01.2026", "31.01.2026", "0", "100", "100"), "2026-03-03T00:00:00Z"),
    create("feb", oneC("01.02.2026", "28.02.2026", "100", "5", "105"), "2026-03-02T00:00:00Z"),
  ];
  const result = await reviewDocuments(docs, {});
  assert.equal(result.suggestedRequest, "");
  assert.equal(result.findings.some(f => /Поступления по счёту/.test(f.message)), false);
});

test("does not combine different accounts or assert that a scan, unavailable file or optional item is missing", async () => {
  const docs = [
    single("01.txt", oneC("01.01.2026", "31.01.2026", "0", "0", "0"), { requirement_id: "cash" }),
    single("02.txt", oneC("01.02.2026", "28.02.2026", "0", "0", "0", "40702810000000000002"), { requirement_id: "cash" }),
    { document: { id: "x", file_name: "scan.png", document_type: "PATENT" }, blob: new Blob(["data"]) },
    { document: { id: "y", file_name: "y.pdf", document_type: "PATENT" } },
  ];
  const result = await reviewDocuments(docs, { requirements: [req, { ...req, id: "optional", required_at: "ON_REQUEST" }] });
  assert.equal(result.documents.filter(d => d.status === "unreadable").length, 2);
  assert.ok(result.findings.some(f => f.kind === "limitation" && /Сравнение возможно только для совместимых/.test(f.message)));
  assert.equal(result.suggestedRequest, "");
});

test("uses active requirement identity, retains missing items and avoids missing claims with unlinked files", async () => {
  const none = await reviewDocuments([], { requirements: [{ ...req, required_at: "ON_REQUEST" }], activeRequirementIds: ["cash"] });
  assert.deepEqual(none.requirementIds, ["cash"]);
  assert.match(none.suggestedRequest, /Предоставьте/);
  const unlinked = await reviewDocuments([await bankFile("01_llc_approval/bank_statement.txt")], { requirements: [req] });
  assert.equal(unlinked.suggestedRequest, "");
  assert.ok(unlinked.findings.some(f => /привязку/.test(f.message)));
});

test("cancelled document reviews do not produce a stale result", async () => {
  const controller = new AbortController();
  controller.abort();
  await assert.rejects(reviewDocuments([single("file.txt", "x")], {}, controller.signal), { name: "AbortError" });
});

test("loads one original at a time and propagates lost authorization", async () => {
  const calls = [];
  const first = single("first.txt", "ИНН: 1234567890");
  const second = single("second.txt", "ИНН: 1234567890");
  const controller = new AbortController();
  const denied = new Error("403");
  await assert.rejects(reviewDocuments([
    { document: first.document, load: async signal => { assert.equal(signal, controller.signal); calls.push("first"); return first.blob; } },
    { document: second.document, load: async () => { calls.push("second"); throw denied; } }
  ], {}, controller.signal), error => error === denied);
  assert.deepEqual(calls, ["first", "second"]);
  const partial = await reviewDocuments([first], {});
  assert.equal(partial.documents[0].status, "partial");
  assert.match(partial.documents[0].details.join(" "), /В тексте выписки не удалось определить/);
  assert.equal(partial.suggestedRequest, "");
});

test("keeps earlier statement evidence without requesting a corrected document again", async () => {
  const old = await bankFile("negative/statement_bad_totals.txt", { id: "old", uploaded_at: "2026-10-01T01:00:00Z", requirement_id: "cash" });
  const fixed = await bankFile("01_llc_approval/bank_statement.txt", { id: "new", uploaded_at: "2026-10-02T01:00:00Z", requirement_id: "cash" });
  const result = await reviewDocuments([old, fixed], { requirements: [req] });
  assert.equal(result.suggestedRequest, "");
  assert.ok(result.findings.some(f => f.kind === "limitation" && /Конечный остаток/.test(f.message)));
  assert.equal(result.findings.some(f => f.kind === "comparison"), false);
});

test("compares management revenue and profit only when the reporting basis and period match", async () => {
  const report = single("отчёт.txt", await source("01_llc_approval/management_report.txt"), { document_type: "MANAGEMENT_REPORT" });
  const company = { financialBasis: "MANAGEMENT", financialPeriod: period, revenueKopecks: 120000, profitKopecks: 44400 };
  const result = await reviewDocuments([report], company);
  assert.match(result.suggestedRequest, /«Выручка»/);
  assert.match(result.suggestedRequest, /«Прибыль»/);
  assert.match(result.findings.find(f => f.message.startsWith("«отчёт.txt»: Выручка")).message, /строка 12/);
  const otherPeriod = { from: "2025-01-01", to: "2025-12-31" };
  for (const context of [{ ...company, financialPeriod: otherPeriod }, { ...company, financialBasis: "ACCOUNTING" }]) {
    assert.equal((await reviewDocuments([report], context)).suggestedRequest, "");
  }
});

test("existing baseline attachment does not satisfy an active request for a replacement", async () => {
  const old = await bankFile("01_llc_approval/bank_statement.txt", { id: "old", requirement_id: "cash" });
  const result = await reviewDocuments([old], { requirements: [{ ...req, document_ids: [], excluded_document_ids: ["old"] }], activeRequirementIds: ["cash"] });
  assert.deepEqual(result.requirementIds, ["cash"]);
  assert.match(result.suggestedRequest, /Предоставьте/);
});

test("uses saved evidence without reading originals and compares verified consecutive statements down to a kopeck", async () => {
  const saved = (id, from, to, opening, closing, ownerStatus = "passed") => ({
    document: { id, file_name: id + ".txt", document_type: "BANK_STATEMENT", requirement_id: "cash" },
    load() { throw new Error("saved report must not fetch content"); },
    analysis: { profile_version: "v1", state: ownerStatus === "passed" ? "ready" : "partial", fields: Object.entries({
      account: "40702810000000000001", currency: "RUB", inn: "7700000001",
      period_from: from, period_to: to, opening, closing, credits: "100.00", debits: "0.00",
    }).map(([key, value], index) => ({ key, value, label: key, source: "Строка " + (index + 1) })),
    checks: [{ code: "owner", label: "Владелец", status: ownerStatus, message: "Сверка владельца" },
      { code: "totals", label: "Итоги", status: "passed", message: "Проверены обороты" }] },
  });
  const jan = saved("Январь", "2026-01-01", "2026-01-31", "0.00", "100.00");
  const feb = saved("Февраль", "2026-02-01", "2026-02-28", "100.01", "200.01");
  const result = await reviewDocuments([jan, feb], {});
  assert.match(result.suggestedRequest, /100,01 ₽/);
  assert.match(result.findings.find(f => f.message.includes("на стыке")).message, /Строка 7/);
  assert.match(result.documents[1].details.join(" "), /100,01 ₽/);
  const big = saved("Февраль", "2026-02-01", "2026-02-28", "92233720368547758.07", "92233720368547758.07");
  const overflow = await reviewDocuments([jan, big], {});
  assert.equal(overflow.suggestedRequest, "");
  assert.ok(overflow.findings.some(f => f.kind === "limitation" && /точного сравнения/.test(f.message)));
  assert.match(overflow.documents[1].details.join(" "), /92233720368547758.07 RUB/);
  const version = saved("Уточнённый январь", "2026-01-01", "2026-01-31", "0.00", "100.01");
  const versions = await reviewDocuments([jan, version], {});
  assert.match(versions.suggestedRequest, /Уточните актуальную версию.*100,01 ₽/);
  const longer = saved("Январь и февраль", "2026-01-01", "2026-02-28", "0.00", "200.00");
  const overlap = await reviewDocuments([jan, longer], {});
  assert.ok(overlap.findings.some(f => f.kind === "limitation" && /пересекаются/.test(f.message)));
  assert.equal(overlap.suggestedRequest, "");
  const unverified = saved("Февраль", "2026-02-01", "2026-02-28", "100.01", "200.01", "unknown");
  const limited = await reviewDocuments([jan, unverified], {});
  assert.equal(limited.suggestedRequest, "");
  assert.ok(limited.findings.some(f => f.kind === "limitation" && /владельца/.test(f.message)));
  assert.equal(limited.findings.some(f => f.kind === "comparison"), false);
});

test("exact minor-unit formatting at the safe integer boundary preserves every kopeck", async () => {
  const { formatAmount } = await import("../src/assistant/documentFacts.ts");
  assert.equal(formatAmount(9007199254740990, "RUB").replaceAll(/\s/gu, ""), "90071992547409,90₽");
  assert.equal(formatAmount(-9007199254740991, "RUB").replaceAll(/\s/gu, ""), "-90071992547409,91₽");
});

test("model extraction shows cited borrowing terms from prose and preserves source line numbers", async () => {
  const input = single("письмо.txt", "", { document_type: "BUSINESS_PLAN" });
  const report = { state: "partial", format: "document-text", fields: [], checks: [],
    extracted_text: "Для пополнения запасов просим предоставить 845000 RUB.\nВернём кредит за 27 месяцев.\nЗаёмщик: ООО «Лён»" };
  input.analysis = report;
  const baseline = await reviewDocuments([input], {});
  assert.equal(baseline.documents[0].money.some(field => field.field === "amount"), false);
  report.fields = [
    { key: "amount", label: "Запрошенная сумма", value: "845000", source: "Строка 1" },
    { key: "term", label: "Срок", value: "27", source: "Строка 2" },
  ];
  report.checks.push({ code: "qwen_fields", status: "passed", label: "Разбор реквизитов", message: "Реквизиты извлечены." });
  const { documents: [doc] } = await reviewDocuments([input], {});
  assert.ok(doc.details.some(text => /845.000.*строка 1/u.test(text)));
  assert.ok(doc.details.some(text => /27 мес.*строка 2/u.test(text)));
  assert.ok(doc.details.some(text => /ООО «Лён».*строка 3/u.test(text)));
  report.fields[0].source = "Строка 2";
  const invalid = await reviewDocuments([input], {});
  assert.equal(invalid.documents[0].money.some(field => field.field === "amount"), false);
});

test("reviews model-cited borrowing terms at the end of a multi-part PDF", async () => {
  const file = single("plan.pdf", "", { document_type: "BUSINESS_PLAN" });
  const text = ["Бизнес-план", ...Array(210).fill("Описание проекта"),
    "", "Просим предоставить 845000 RUB.", "Вернём кредит за 27 месяцев."].join("\n");
  const fields = [
    { key: "amount", value: "845000", label: "Запрошенная сумма", source: "Строка 213" },
    { key: "currency", value: "RUB", label: "Валюта", source: "Строка 213" },
    { key: "term", value: "27", label: "Срок", source: "Строка 214" },
  ];
  file.analysis = { format: "Apache Tika", state: "partial", extracted_text: text, fields,
    checks: [{ code: "qwen_fields", status: "passed", label: "Разбор", message: "Реквизиты извлечены." }] };
  const result = await reviewDocuments([file], { amountKopecks: 2000, termMonths: 10 });
  assert.deepEqual(result.documents[0].money.find(f => f.field === "amount").sources, [{ documentId: "plan.pdf", line: 213 }]);
  assert.ok(result.documents[0].details.some(d => /27 мес.*строка 214/u.test(d)));
  assert.ok(result.findings.some(f => f.sources.some(s => s.line === 214)));

  file.analysis.checks.push({ code: "qwen_vision", status: "unknown", label: "Распознавание", message: "Проверьте скан по оригиналу." });
  const scan = await reviewDocuments([file], { amountKopecks: 2000, termMonths: 10 });
  assert.equal(scan.documents[0].recognizedScan, true);
  assert.equal(scan.documents[0].money.find(f => f.field === "amount").manual, true);
  assert.equal(scan.suggestedRequest, "");
  assert.ok(scan.findings.some(f => f.kind === "limitation" && f.sources.some(s => s.line === 214)));

  file.analysis.checks.push({ code: "model_conflict_amount", status: "unknown", label: "Расхождение",
    message: "В документе указаны разные суммы кредита.", source: "Строка 1, Строка 213" });
  file.analysis.extracted_text = file.analysis.extracted_text.replace("Бизнес-план", "Сумма кредита: 1000");
  file.analysis.fields = fields.filter(f => f.key !== "amount");
  const conflicted = await reviewDocuments([file], {});
  assert.ok(conflicted.documents[0].details.some(d => /разные суммы кредита.*Строка 1, Строка 213/u.test(d)));
  assert.equal(conflicted.documents[0].money.some(f => f.field === "amount"), false);
});

test("OCR fallback reaches labeled financing terms at the end of the report", async () => {
  const file = single("scan.pdf", "", { document_type: "BUSINESS_PLAN" });
  file.analysis = { state: "needs_review", format: "Apache Tika", fields: [],
    extracted_text: [...Array(175).fill("Раздел плана"), "Сумма кредита: 640000", "Срок кредита: 16 месяцев"].join("\n"),
    checks: [{ code: "ocr", status: "unknown", label: "Скан", message: "Сверьте оригинал." },
      { code: "document_model_unavailable", status: "unknown", label: "Реквизиты", message: "Разбор моделью недоступен." }] };
  const { documents: [doc] } = await reviewDocuments([file], {});
  assert.equal(doc.recognizedScan, true);
  assert.ok(doc.details.some(d => /640.000.*строка 176/u.test(d)));
  assert.ok(doc.details.some(d => /16 мес.*строка 177/u.test(d)));
  assert.ok(doc.details.some(d => d.includes("Разбор моделью недоступен.")));
});

test("a compact model report uses only verified excerpts and keeps distant source line numbers", async () => {
  const document = { id: "plan", file_name: "plan.pdf", document_type: "BUSINESS_PLAN" };
  const analysis = { state: "partial", format: "Apache Tika", checks: [
    { code: "qwen_fields", status: "passed", label: "Разбор", message: "Разбор завершён." },
    { code: "model_conflict_profit", status: "unknown", label: "Прибыль", message: "Значения расходятся.", source: "Строка 5, Строка 80000" },
  ], fields: [
    { key: "amount", label: "Сумма", value: "8246000", raw: "Для закупки просим 8246000 RUB.", source: "Строка 100345" },
    { key: "term", label: "Срок", value: "31", raw: "Вернём за 31 месяц.", source: "Строка 100347" },
    { key: "profit", label: "Прибыль", value: "120000", raw: "Прибыль 120000", source: "Строка 5" },
    { key: "inn", label: "ИНН", value: "9999999999", raw: "ИНН 7707083893", source: "Строка 2" },
    { key: "owner", label: "Владелец", value: "Компания", source: "Строка 1" },
  ] };
  const { documents: [doc], findings } = await reviewDocuments([{ document, analysis, load() { assert.fail("compact report requested original"); } }],
    { termMonths: 12 });
  assert.equal(doc.money.find(item => item.field === "amount").formatted.replaceAll(/\s/gu, ""), "8246000₽");
  assert.deepEqual(doc.money.find(item => item.field === "amount").sources, [{ documentId: "plan", line: 100345 }]);
  assert.ok(findings.some(f => f.sources?.some(s => s.line === 100347)));
  assert.ok(doc.details.some(d => d.includes("Строка 80000")));
  assert.equal(doc.money.some(item => item.field === "profit"), false);
  assert.doesNotMatch(doc.details.join(" "), /9999999999|Компания/u);
});

test("full fallback reports and source previews reach the last line beyond fifty thousand rows", async () => {
  const text = "Раздел плана\r\n".repeat(50101) + "Сумма кредита: 620000 RUB\rСрок: 15 месяцев";
  const document = { id: "scan", file_name: "plan.pdf", document_type: "BUSINESS_PLAN" };
  const analysis = { state: "partial", format: "Apache Tika", fields: [], extracted_text: text, checks: [
    { code: "ocr", status: "unknown", label: "Скан", message: "Сверьте оригинал." },
  ] };
  const { documents: [doc] } = await reviewDocuments([{ document, analysis }], {});
  assert.deepEqual(doc.money.find(item => item.field === "amount").sources, [{ documentId: "scan", line: 50102 }]);
  assert.deepEqual(sourceWindow(text, 50103, 50103), [{ number: 50101, text: "Раздел плана" },
    { number: 50102, text: "Сумма кредита: 620000 RUB" }, { number: 50103, text: "Срок: 15 месяцев" }]);
  assert.deepEqual(sourceWindow(text, 50104, 50104), []);
});

test("a currency suffix belongs to the cited loan amount and disagreements require review", async () => {
  const review = async text => reviewDocuments([single("план.txt", text, { document_type: "BUSINESS_PLAN" })], { amountKopecks: 100 });
  for (const unit of ["RUB", "₽", "рублей", "USD", "EUR", "CNY"]) {
    const { documents: [doc] } = await review("Запрашиваемая сумма: 2 830 400 " + unit + "\nВыручка: 30000");
    const symbol = ["RUB", "₽", "рублей"].includes(unit) ? "₽" : unit;
    const amount = doc.money.find(f => f.field === "amount");
    assert.equal(amount.formatted.replaceAll(/\s/gu, ""), "2830400" + symbol);
    assert.equal(amount.sources[0].line, 1);
    assert.equal(doc.money.find(f => f.field === "revenue").formatted.replaceAll(/\s/gu, ""), "30000");
  }
  for (const text of ["Валюта: RUB\nСумма кредита: 300 USD", "Сумма кредита: 300 USD\nСумма кредита: 300 RUB"]) {
    const result = await review(text);
    assert.equal(result.documents[0].money.find(f => f.field === "amount").formatted, "300");
    assert.ok(result.findings.some(f => f.message.includes("Валюта суммы кредита") && f.sources.length === 2));
    assert.equal(result.findings.some(f => f.message.includes("запрошенная сумма в файле")), false);
  }
  const unrelated = await review("Запрашиваемая сумма: 300\nВыручка: 300 RUB");
  assert.equal(unrelated.documents[0].money.find(f => f.field === "amount").formatted, "300");
  const malformed = await review("Запрашиваемая сумма: 300 RUB USD");
  assert.equal(malformed.documents[0].money.some(f => f.field === "amount"), false);
});
