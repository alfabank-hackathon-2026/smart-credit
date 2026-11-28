import type { DocumentMetadata, DocumentType, InfoField, Requirement } from "../api/types";

export function validateInfoValue(field: InfoField, value: number | string | null | undefined): string | null {
  if (value === null || value === undefined || value === "") return "Заполните поле перед отправкой ответа.";
  if (field === "APPLICATION_PURPOSE") {
    return ["WORKING_CAPITAL", "EQUIPMENT", "EXPANSION", "OTHER"].includes(String(value)) ? null : "Выберите цель кредита.";
  }
  if (typeof value !== "number" || !Number.isSafeInteger(value)) return "Введите целое число в допустимом диапазоне.";
  if (field === "APPLICATION_TERM_MONTHS") return value > 0 && value <= 2147483647 ? null : "Укажите целый положительный срок в месяцах.";
  if (field === "APPLICATION_AMOUNT") return value > 0 ? null : "Сумма кредита должна быть больше нуля.";
  if (field !== "COMPANY_PROFIT_12M" && value < 0) return "Значение не может быть отрицательным.";
  return null;
}

export function uploadPeriodFits(period: { from: string; to: string }, from: string, to: string, cumulative: boolean) {
  return !!from && !!to && from <= to && (cumulative
    ? from <= period.to && to >= period.from
    : from <= period.from && to >= period.to);
}

export function replyDocuments(requirement: Requirement, documents: readonly DocumentMetadata[]): DocumentMetadata[] {
  const previous = requirement.status === "PROVIDED" ? documents.filter(doc => requirement.document_ids.includes(doc.id)) : [];
  const eligible = documents.filter(doc => {
    if (previous.some(old => old.id === doc.id || (!!old.sha256 && old.sha256 === doc.sha256 && old.document_type === doc.document_type &&
      old.coverage_period?.from === doc.coverage_period?.from && old.coverage_period?.to === doc.coverage_period?.to))) return false;
    return doc.requirement_id === requirement.id && requirement.accepted_document_types.includes(doc.document_type);
  });
  const period = requirement.period;
  if (!period) return eligible;
  const full = eligible.filter(doc => doc.coverage_period && uploadPeriodFits(period, doc.coverage_period.from, doc.coverage_period.to, false));
  if (full.length || requirement.code !== "CASH_FLOW") return full;
  const parts = eligible.filter(doc => doc.document_type === "BANK_STATEMENT" && doc.coverage_period &&
    uploadPeriodFits(period, doc.coverage_period.from, doc.coverage_period.to, true))
    .sort((a, b) => a.coverage_period!.from.localeCompare(b.coverage_period!.from) ||
      b.coverage_period!.to.localeCompare(a.coverage_period!.to) || a.id.localeCompare(b.id));
  const included: DocumentMetadata[] = [];
  const hashes = new Set<string>(), ids = new Set<string>();
  let nextDay = Date.parse(period.from);
  for (const doc of parts) {
    const range = doc.coverage_period!;
    if (Date.parse(range.from) > nextDay) break;
    if (Date.parse(range.to) < nextDay || ids.has(doc.id) || (doc.sha256 && hashes.has(doc.sha256))) continue;
    included.push(doc);
    if (doc.sha256) hashes.add(doc.sha256);
    ids.add(doc.id);
    nextDay = Date.parse(range.to) + 86400000;
  }
  return nextDay > Date.parse(period.to) ? included : [];
}

export function latestDocuments(documents: readonly DocumentMetadata[]): DocumentMetadata[] {
  const latest = new Map<DocumentType, DocumentMetadata>();
  for (const document of documents) {
    const previous = latest.get(document.document_type);
    if (!previous || Date.parse(document.uploaded_at) >= Date.parse(previous.uploaded_at)) latest.set(document.document_type, document);
  }
  return [...latest.values()];
}

export const PURPOSE_DESCRIPTION_MAX = 1000;
export const INFO_REQUEST_MESSAGE_MAX = 1000;
export const BANK_DECISION_COMMENT_MAX = 2000;
export const BANK_PUBLIC_REASON_MAX = 500;
export const CANCEL_REASON_MAX = 500;

export function isBoundedText(text: unknown, max: number): text is string {
  return typeof text === "string" && !/[\u0000\uD800-\uDFFF]/u.test(text) && (text.length <= max || [...text].length <= max);
}

export function limitCodePoints(text: string, max: number): string {
  return text.length <= max ? text : [...text].slice(0, max).join("");
}

export function validatePurposeDescription(purpose: string | undefined, description: string | undefined): string | null {
  const text = description ?? "";
  if (/[\u0000\uD800-\uDFFF]/u.test(text)) return "В пояснении есть недопустимый символ.";
  if ([...text].length > PURPOSE_DESCRIPTION_MAX) return `Не больше ${PURPOSE_DESCRIPTION_MAX} символов.`;
  if (purpose === "OTHER" && text.trim() === "") return "Опишите, на что пойдут деньги.";
  return null;
}

// Length limits apply to the entire raw edit, never a truncated numeric prefix.
export function acceptsRawInput(value: string, limit: number, digitsOnly = false): boolean {
  return value.length <= limit && (!digitsOnly || /^\d*$/.test(value));
}
