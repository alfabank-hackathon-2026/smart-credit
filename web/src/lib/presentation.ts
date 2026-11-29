import type { AuditEntry } from "../api/types";
import { assessmentStatusLabel, auditActionLabel, bankStatusLabel, checkCodeLabel, companyStatusLabel, planReasonLabel, purposeLabel, reasonLabel, ruleLabel } from "./labels";

const productNames: Record<string, string> = {
  "Демо: денежный поток": "Кредит по денежному потоку",
  "Демо: профиль ИП/ООО": "Кредит для ИП и ООО",
  "Демо: профиль ИП и ООО": "Кредит для ИП и ООО",
};

export function productName(name: string): string {
  return productNames[name] ?? name;
}

export function productDescription(code: string, description: string): string {
  if (code === "SME_CASHFLOW_V2") return "Условия кредита с учётом поступлений, расходов и платежей вашего бизнеса.";
  if (code === "SME_PROFILE_V2") return "Финансирование для индивидуальных предпринимателей и компаний с учётом особенностей бизнеса.";
  return description;
}

const systemLabels: Record<string, string> = {
  ...bankStatusLabel, ...auditActionLabel, ...reasonLabel, ...ruleLabel, ...planReasonLabel, ...checkCodeLabel, ...purposeLabel, ...companyStatusLabel,
  SME_CASHFLOW_V2: "Кредит по денежному потоку",
  SME_PROFILE_V2: "Кредит для ИП и ООО",
};

export function systemMessage(text: string): string {
  let display = text;
  for (const [name, label] of Object.entries(productNames)) display = display.replaceAll(name, label);
  return display
    .replaceAll("Деньги выданы (демо)", "Деньги выданы")
    .replaceAll("Демо-выдача после подписания договора", "Выдача после подписания договора")
    .replaceAll("Демо-выдача после подписания (симуляция)", "Выдача после подписания договора")
    .replaceAll("ContractSigned: демо-подпись", "Договор подписан")
    .replaceAll("Заявка получена из client.events", "Заявка получена")
    .replaceAll("ApplicationSubmitted получено из client.events", "Заявка получена")
    .replaceAll("GetCompanyProfile: OK; GetCreditHistory: OK", "Получены сведения о компании и кредитной истории")
    .replaceAll("Получены ответы ЕГРЮЛ/ФНС и БКИ (моки)", "Получены сведения о компании и кредитной истории")
    .replaceAll("Профиль не поддерживается текущим демо-конвейером", "Профиль требует проверки специалистом")
    .replaceAll("InfoProvided: клиент ответил на запрос", "Клиент ответил на запрос")
    .replaceAll("OfferAccepted: клиент принял оферту", "Клиент принял предложение")
    .replaceAll("OfferDeclined", "Клиент отказался от предложения")
    .replaceAll("ApplicationCancelled", "Клиент отозвал заявку")
    .replaceAll("Грейд скоринга", "Категория риска")
    .replace(/\bScore (\d+), grade ([A-E])\b/g, "Оценка риска: $1, категория $2")
    .replace(/\b[Gg]rade ([A-E])\b/g, "Категория $1")
    .replace(/\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)*\b/g, (code) => systemLabels[code] ?? code);
}

const decisionReasons: Record<string, string> = {
  APPROVE: "Заявка одобрена",
  COUNTER: "Предложены другие условия",
  REQUEST_INFO: auditActionLabel.REQUEST_INFO,
  MANUAL_REVIEW: "Нужен ручной разбор",
  REJECT: "По заявке отказано",
};

const securityReasons: Record<string, string> = {
  VERIFIED: "Обеспечение подтверждено",
  REJECTED: "Обеспечение отклонено",
};

export function auditTitle(entry: AuditEntry): string {
  if (entry.action === "SCORING_COMPLETED" && /^(?:BASELINE|SCORING)_/.test(entry.reason)) return "Скоринг завершён без балла";
  const from = entry.from_status && bankStatusLabel[entry.from_status];
  const to = entry.to_status && bankStatusLabel[entry.to_status];
  if (from && to) return `${from} → ${to}`;
  return Object.hasOwn(auditActionLabel, entry.action) ? auditActionLabel[entry.action] : to ?? "Событие по заявке";
}

export function auditReason(entry: AuditEntry): string {
  const { action, actor_type, reason } = entry;
  const value = reason?.trim();
  if (!value) return "";
  if (action === "ASSESSMENT_COMPLETED") {
    return Object.hasOwn(assessmentStatusLabel, value) ? assessmentStatusLabel[value] : "";
  }
  if (action === "SECURITY_REVIEWED") {
    return Object.hasOwn(securityReasons, value) ? securityReasons[value] : "";
  }
  if (action === "DECISION" || action === "DECISION_COMPLETED" || action === "ANALYST_DECISION") {
    // Historical demo decisions may include the analyst's own note after the outcome.
    const decision = /^([A-Z][A-Z0-9_]*)(?::|$)/.exec(value);
    if (decision && Object.hasOwn(decisionReasons, decision[1])) {
      const note = actor_type === "ANALYST" ? value.slice(decision[1].length) : "";
      return decisionReasons[decision[1]] + note;
    }
    if (action === "DECISION_COMPLETED" || (action === "DECISION" && decision)) return "";
  }
  if (actor_type === "ANALYST" && (action === "ANALYST_DECISION" || action === "DECISION" || action === "TRANSITION")) return reason;
  if (action === "APPLICATION_CANCELLED" && actor_type === "CLIENT" && value !== "ApplicationCancelled") return reason;

  const text = systemMessage(value);
  // Only presentation text belongs in the timeline. Keep ordinary acronyms and
  // risk grades while leaving untranslated diagnostics in the audit record.
  if (!/[А-Яа-яЁё]/u.test(text) || /[a-zA-Z]/.test(text.replace(/\b(?:PDF|[A-E])\b/g, ""))) return "";
  return text;
}
