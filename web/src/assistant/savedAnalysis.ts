import type { components } from "../api/generated/client";
import { formatAmount, parseDocumentMoney, type DocumentFacts } from "./documentFacts.ts";
import { compactModelReport } from "./documentEvidence.ts";

export type SavedAnalysis = components["schemas"]["DocumentAnalysis"];
export const analysisLabels = {
  not_analyzed: "Результата проверки пока нет", queued: "В очереди на проверку",
  processing: "Идёт проверка", ready: "Проверка завершена", partial: "Проверено частично",
  needs_review: "Требуется разбор", failed: "Не удалось завершить проверку",
} as const;
export const checkLabels = { passed: "Проверено", unknown: "Требует уточнения", issue: "Расхождение" };
export const pendingAnalysis = (state: SavedAnalysis["state"]) => state === "queued" || state === "processing";

export function completedReadLabel(report?: SavedAnalysis | null, fieldsNeedReview = false) {
  if (report?.profile_version !== "document-fields-qwen-v3" || report.error_code ||
      !["ready", "partial", "needs_review"].includes(report.state)) return;
  const model = report.checks.find(c => c.code === "qwen_fields");
  if (!model || model.status === "issue" || !report.checks.some(c => c.code === "extraction" && c.status === "passed")) return;
  // Only field ambiguity can coexist with a confirmed full read. Unknown extraction errors must keep the server status.
  if (report.checks.some(c => c.code === "ocr" || c.code === "qwen_vision" ||
      (c.status !== "passed" && c.code !== "qwen_fields" && !c.code.startsWith("model_conflict_")))) return;
  if (model.status === "unknown") return "Документ прочитан. Реквизиты не удалось определить. Проверьте их по оригиналу.";
  return fieldsNeedReview || report.checks.some(c => c.code.startsWith("model_conflict_"))
    ? "Документ прочитан. Проверьте отмеченные реквизиты." : "Документ прочитан.";
}

export function needsReviewOriginal(report: SavedAnalysis | null | undefined, fileName: string): boolean {
  if (!report || report.state === "not_analyzed") return true;
  return (report.state === "partial" || report.state === "needs_review") && !compactModelReport(report) && !report.format && !report.extracted_text && !report.fields.length &&
    report.checks.some(check => check.code === "profile" && check.status === "unknown") &&
    /\.(?:pdf|docx|xlsx|txt|csv|png|jpe?g)$/iu.test(fileName);
}

const amountFields = new Set(["opening", "credits", "debits", "closing"]);

export function displayField(report: SavedAnalysis, field: SavedAnalysis["fields"][number]) {
  const currency = report.fields.find(f => f.key === "currency")?.value;
  const amount = amountFields.has(field.key) ? parseDocumentMoney(field.value) : undefined;
  if (amount !== undefined) return formatAmount(amount, currency);
  return amountFields.has(field.key) && currency ? field.value + " " + currency : field.value;
}

export function failureReason(code?: string) {
  switch (code) {
    case "EXTRACTOR_UNAVAILABLE": return "Сервис распознавания не смог обработать оригинал.";
    case "STORAGE_UNAVAILABLE": return "Хранилище не смогло выдать оригинал для проверки.";
    case "ORIGINAL_INTEGRITY": return "Контрольная сумма оригинала изменилась.";
    case "ANALYSIS_TIMEOUT": return "Истекло время автоматической проверки.";
    default: return "Для проверки требуется ручной просмотр оригинала.";
  }
}

export function savedFacts(report: SavedAnalysis): DocumentFacts {
  const facts: DocumentFacts = { details: [], issues: [], limits: [] };
  const fields = new Map(report.fields.map(field => [field.key, field]));
  for (const field of report.fields) {
    facts.details.push(field.label + " · " + displayField(report, field) + " (" + field.source + ")");
  }
  for (const key of ["account", "owner", "inn", "currency"] as const) {
    const field = fields.get(key);
    if (field) facts[key] = { value: field.value, at: field.source };
  }
  const from = fields.get("period_from"), to = fields.get("period_to");
  if (from && to) facts.period = { value: { from: from.value, to: to.value }, at: [from.source, to.source].join(", ") };
  for (const key of ["opening", "credits", "debits", "closing"] as const) {
    const field = fields.get(key);
    const value = field && parseDocumentMoney(field.value);
    if (field && value !== undefined) facts[key] = { value, at: field.source };
    else if (field) facts.limits.push(field.label + " (" + field.source + ") выходит за диапазон точного сравнения в браузере. Сверьте сумму по оригиналу.");
  }
  for (const check of report.checks) {
    const text = check.label + " · " + check.message + (check.source ? " (" + check.source + ")" : "");
    if (check.status === "issue") facts.issues.push(text);
    else if (check.status === "unknown") facts.limits.push(text);
    else facts.details.push(checkLabels[check.status] + " · " + text);
  }
  return facts;
}
