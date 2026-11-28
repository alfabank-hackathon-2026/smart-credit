import assert from 'node:assert/strict';
import test from 'node:test';
import { replyDocuments } from '../src/lib/applicationValidation.ts';
import { documentReviewContext, isDocumentReviewQuestion } from '../src/assistant/documentReviewRequest.ts';
import { planQuestion } from '../src/assistant/advisorQuestion.ts';

test('bank receipt and review status stay with the case even if its document is mentioned', () => {
  const plan = text => planQuestion(text, true, () => false);
  for (const text of [
    'Банк уже получил выписку и успел её проверить или файл пока просто лежит в заявке?',
    'Проверка выписки уже закончилась?',
    'Проверь, получил ли банк мою выписку',
    'Проверь статус банковской выписки',
    'Смогли в банке проверить мой документ?',
  ]) {
    assert.equal(plan(text).documents, false, text);
  }
  for (const text of ['Можете проверить мою выписку?', 'Нужно проверить файл', 'Проверка документов', 'Проверить выписку за октябрь']) {
    assert.equal(plan(text).documents, true, text);
  }
  const mixed = plan('Проверка выписки уже закончилась? Прочитай файл Север.txt');
  assert.deepEqual(mixed.documentParts, ['Прочитай файл Север.txt']);
  assert.equal(mixed.remaining, 'Проверка выписки уже закончилась');
});

test('document review questions start a read only for attachment analysis', () => {
  for (const text of ['Проверь прикреплённые документы', 'Проверьте выписку', 'Проверь выписку на расхождения с анкетой', 'Разбери вложения', 'Сравни с прошлой выпиской', 'Есть ли ошибки в документах?', 'Распарси отправленный файл', 'Подготовь запрос недостающих документов']) assert.ok(isDocumentReviewQuestion(text), text);
  for (const text of ['Каких документов не хватает?', 'Что делать дальше?', 'Зачем эти документы?', 'За какой период нужна выписка?', 'Какой период банк запрашивает по выписке?', 'Как загрузить новый файл?', 'Где открыть документ?', 'Какие расхождения между выручкой в анкете и выписке?', 'Сравни данные о выручке в анкете и выписке', 'Сравни варианты кредитов', 'Не проверяй документы', 'Сравни варианты без выписки', 'Как проверить документ?', 'Документ не открывай', 'Объясни решение банка']) assert.equal(isDocumentReviewQuestion(text), false, text);
});

const period = { from: '2026-01-01', to: '2026-01-31' };
const requirement = { id: 'statement-jan', kind: 'DOCUMENT', label: 'Январская выписка', required_at: 'ON_REQUEST', status: 'PROVIDED', period, accepted_document_types: ['BANK_STATEMENT'], document_ids: ['original'] };
const original = { id: 'original', sha256: 'original-bytes', requirement_id: requirement.id, document_type: 'BANK_STATEMENT', coverage_period: period };
const replacement = { ...original, sha256: 'new-bytes', id: 'correction' };

test('replacement reply requires a new attachment for the same requirement, type and period', () => {
  const all = [original, { ...original, id: 'renamed-copy' }, { ...replacement, id: 'other', requirement_id: 'other-req' }, { ...replacement, id: 'other-type', document_type: 'BUSINESS_PLAN' }, { ...replacement, id: 'short-period', coverage_period: { ...period, to: '2026-01-04' } }, replacement];
  assert.deepEqual(replyDocuments(requirement, all), [replacement]);
  assert.deepEqual(replyDocuments({ ...requirement, status: 'MISSING', document_ids: [] }, [original]), [original]);
});

test('document review uses submitted request fields and the current replacement state', () => {
  const record = { id: 'case', company: { inn: '1234567890', name: 'Company' }, draft_fields: { amount: { amount_kopecks: 123 }, purpose: 'EQUIPMENT' }, documents: [original], status: 'NEEDS_INFO', requirements_plan: { items: [requirement] }, info_request: { requirements: [requirement] } };
  let context = documentReviewContext(record);
  assert.equal(context.amountKopecks, 123);
  assert.equal(context.purpose, 'EQUIPMENT');
  assert.deepEqual(context.activeRequirementIds, [requirement.id]);
  assert.equal(context.requirements[0].status, 'MISSING');
  context = documentReviewContext({ ...record, documents: [original, replacement] });
  assert.equal(context.requirements[0].status, 'PROVIDED');
  assert.deepEqual(context.requirements[0].document_ids, ['correction']);
});

test('compound questions preserve financial and knowledge work, and explicit refusal overrides file inspection', async () => {
  const { planQuestion, isStatusQuestion } = await import('../src/assistant/advisorQuestion.ts');
  const plan = q => planQuestion(q, true, s => s === "Что делать дальше");
  assert.deepEqual(plan("Проверь выписку, посчитай покрытие и объясни правило"), {
    documents: true, documentParts: ["Проверь выписку"], guidance: false, remaining: "посчитай покрытие? объясни правило по выписке",
  });
  assert.deepEqual(plan("Что делать дальше и проверь договор"), { documents: true, documentParts: ["проверь договор"], guidance: true, remaining: "" });
  assert.deepEqual(plan("Не открывай мои файлы, посчитай покрытие"), { documents: false, documentParts: [], guidance: false, skipped: true, remaining: "посчитай покрытие" });
  assert.equal(plan("Зачем банку выписка?").documents, false);
  assert.equal(plan("Каких документов не хватает?").documents, false);
  const legacy = q => planQuestion(q, true, s => s === "Что делать дальше", false);
  assert.deepEqual(legacy("Проверь выписку, посчитай покрытие и объясни правило"), { documents: true, documentParts: ["Проверь выписку, посчитай покрытие и объясни правило"], guidance: false, skipped: false, remaining: "" });
  assert.equal(legacy("Что делать дальше").guidance, true);
  assert.equal(legacy("Каких документов не хватает?").documents, true);
  assert.equal(isStatusQuestion("Почему статус не меняется?"), true);
  assert.equal(isStatusQuestion("Подскажите, пожалуйста, почему заявка застряла?"), true);
  assert.equal(isStatusQuestion("Почему моя заявка зависла, пожалуйста?"), true);
  assert.equal(isStatusQuestion("Почему заявка застряла и каких документов не хватает?"), false);
  assert.equal(isStatusQuestion("Почему статус не меняется и чего не хватает?"), false);
});
