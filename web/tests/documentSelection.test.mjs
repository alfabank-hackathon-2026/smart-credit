import assert from "node:assert/strict";
import test from "node:test";
import { planQuestion } from "../src/assistant/advisorQuestion.ts";
import { isDocumentContinuation, selectReviewDocuments } from "../src/assistant/documentSelection.ts";

const docs = [
  { id: "sept", document_type: "BANK_STATEMENT", file_name: "Север.txt", coverage_period: { from: "2026-09-01", to: "2026-09-30" } },
  { id: "oct", document_type: "BANK_STATEMENT", file_name: "Юг.txt", coverage_period: { from: "2026-10-01", to: "2026-10-31" } },
  { id: "contract", document_type: "GUARANTEE_AGREEMENT", file_name: "Договор 2021.pdf", coverage_period: { from: "2025-11-01", to: "2025-11-30" } },
];
function ask(text, previous, available = docs) {
  const plan = planQuestion(text, true, () => false, true, part => isDocumentContinuation(part, previous, available));
  const selection = plan.documents ? selectReviewDocuments(plan.documentParts, available, previous) : undefined;
  return { ...plan, selection };
}

test("document clauses select the requested file before reading and preserve financial questions", () => {
  const result = ask("Проверь только выписку за октябрь 2026 года, посчитай покрытие и объясни правило");
  assert.deepEqual(result.selection, { kind: "review", ids: ["oct"], limited: true, focus: "review" });
  assert.equal(result.remaining, "посчитай покрытие? объясни правило по выписке");
  for (const prompt of ["Проверь только договор за ноябрь 2025 года", "Проверь «Договор 2021.pdf»"]) {
    assert.deepEqual(ask(prompt).selection.ids, ["contract"]);
  }
  assert.deepEqual(ask("Проверь файл Юг.txt и проверь Север.txt").selection.ids, ["sept", "oct"]);
  assert.equal(ask("Проверь Юг.txt и absent.txt").selection.kind, "missing");
  assert.equal(ask("Проверь только договор за ноябрь 2024 года").selection.kind, "missing");
  assert.equal(ask("Проверь только файл неЮг.txt").selection.kind, "missing");
  assert.equal(ask("Проверь Юг.txt и архив.Юг.txt").selection.kind, "missing");
  assert.deepEqual(ask("Проверь все файлы, кроме договора").selection.ids, ["sept", "oct"]);
  assert.deepEqual(ask("Проверь выписки, кроме файла Север.txt").selection.ids, ["oct"]);
  assert.deepEqual(ask("Проверь выписку за 10.2026").selection.ids, ["oct"]);
  const invalidDates = ask("Проверь выписку с 2026-09-31 по 2026-10-01").selection;
  assert.equal(invalidDates.kind, "clarify");
  assert.deepEqual(ask("с 2026-10-01 по 2026-10-31", invalidDates).selection.ids, ["oct"]);
  assert.deepEqual(ask("Проверь документы").selection, { kind: "review", ids: ["sept", "oct", "contract"], limited: false, focus: "review" });
});

test("ambiguity asks for a typed clarification and period follow-ups stay with the choice", () => {
  const ambiguous = ask("Проверь только выписку").selection;
  assert.equal(ambiguous.kind, "clarify");
  assert.deepEqual(ambiguous.ids, ["sept", "oct"]);
  assert.doesNotMatch(ambiguous.message, /Договор/u);
  for (const clarification of ["2", "вторую", "Юг.txt", "Юг", "за октябрь 2026"]) {
    const selected = ask(clarification, ambiguous).selection;
    assert.deepEqual(selected.ids, ["oct"], clarification);
    assert.deepEqual(ask("а за какой период?", selected).selection, { ...selected, focus: "period" });
    assert.equal(ask("А за какой период рассчитана прибыль в заявке?", selected).documents, false);
    assert.equal(ask("Не открывай ее, посчитай покрытие", selected).documents, false);
  }
  assert.equal(ask("А за какой период?").documents, false);
  assert.equal(ask("А за какой период?", { kind: "review", ids: ["gone"], focus: "review", limited: true }, []).selection.kind, "missing");
  assert.equal(ask("Не открывай, но проверь выписку", ambiguous).documents, false);
  assert.equal(ask("Как скачать Юг.txt?", ambiguous).documents, false);
  const mixed = ask("Проверь договор и проверь выписку").selection;
  assert.equal(mixed.kind, "clarify");
  assert.deepEqual(ask("2", mixed).selection.ids, ["oct", "contract"]);
});

test("unknown periods and identical names require an explicit choice before a document read", () => {
  const copies = docs.slice(0, 2).map(doc => ({ ...doc, file_name: "Копия.txt", coverage_period: undefined }));
  for (const prompt of ["Проверь файл Копия.txt", "Проверь выписку за 2024 год"]) {
    const result = ask(prompt, undefined, copies).selection;
    assert.equal(result.kind, "clarify");
    assert.deepEqual(ask("2", result, copies).selection.ids, ["oct"]);
  }
});

test("follow-ups distinguish a source amount from a bank offer and a mixed question keeps its offer clause", () => {
  const selected = ask("Проверь Юг.txt").selection;
  for (const [question, focus] of [["а сумма?", "money"], ["а сумма кредита?", "amount"], ["поступления", "credits"], ["конечный остаток", "closing"], ["за какой месяц?", "period"]]) {
    assert.deepEqual(ask(question, selected).selection, { ...selected, focus });
  }
  assert.equal(ask("А сумма предложения банка?", selected).documents, false);
  assert.equal(ask("А сумма?").documents, false);
  assert.equal(ask("Проверь выписку и скажи, сколько банк предложил").remaining, "сколько банк предложил");
  assert.equal(ask("Проверь файл неизвестный.xyz", undefined, [docs[0]]).selection.kind, "missing");
});

test("comparison resolves each side separately and holds one choice while duplicate names are disambiguated", () => {
  const [statement, unused, contract] = docs;
  const prompt = "Сравни выписку за сентябрь 2026 с договором «Договор 2021.pdf»";
  assert.deepEqual(ask(prompt).selection, { kind: "review", ids: [statement.id, contract.id], focus: "compare", limited: true });
  const upload = { ...contract, id: "other-version" };
  const available = [statement, unused, contract, upload];
  const pending = ask(prompt, undefined, available).selection;
  assert.equal(pending.kind, "clarify");
  assert.deepEqual(pending.ids, [contract.id, upload.id]);
  assert.ok(pending.message.includes(upload.id));
  assert.deepEqual(ask("2", pending, available).selection, { kind: "review", ids: [statement.id, upload.id], focus: "compare", limited: true });
});
