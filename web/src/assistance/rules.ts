import type { ApplicationForm, DocumentMetadata, Product } from "../api/types";
import type { AssistanceStage, ChangeSet, NeedFields } from "./model";

export function needFromForm(form?: Partial<ApplicationForm> | null): NeedFields {
  return {
    ...(form?.purpose && { purpose: form.purpose }),
    ...(form?.purpose_description && { purpose_description: form.purpose_description }),
    ...(form?.amount?.amount_kopecks && { requested_amount_kopecks: form.amount.amount_kopecks }),
    ...(form?.term_months && { requested_term_months: form.term_months }),
  };
}

export function assignmentStage(
  assignment: { stage: AssistanceStage; expiresAt?: string; activatesAt?: number },
  now: number,
): AssistanceStage {
  if (assignment.stage === "OFFERED" && assignment.expiresAt && Date.parse(assignment.expiresAt) <= now) return "EXPIRED";
  if (assignment.stage === "PENDING_ACTIVATION" && assignment.activatesAt !== undefined && assignment.activatesAt <= now) return "ACTIVE";
  return assignment.stage;
}

export function occupiesAgentSlot(stage: AssistanceStage) {
  return stage === "OFFERED" || stage === "PENDING_ACTIVATION" || stage === "ACTIVE";
}

export function changeSetStatus(
  changeSet: Pick<ChangeSet, "status" | "applicationVersion" | "requestId">,
  applicationVersion: number,
  requestId?: string,
): ChangeSet["status"] {
  if (changeSet.status !== "DRAFT" && changeSet.status !== "AWAITING_CLIENT") return changeSet.status;
  if (changeSet.applicationVersion !== applicationVersion || changeSet.requestId !== requestId) return "STALE";
  return changeSet.status;
}

export function submitProblems(
  product: Product,
  form: Partial<ApplicationForm> | null | undefined,
  documents: DocumentMetadata[],
  requireDocuments = true,
): string | null {
  if (!form?.amount?.amount_kopecks || !form.term_months || !form.purpose) return "Укажите сумму, срок и цель кредита.";
  if (!product.purpose_tags.includes(form.purpose)) return "Продукт не подходит для выбранной цели.";
  if (form.purpose === "OTHER" && !form.purpose_description?.trim()) return "Опишите, на что пойдут деньги.";
  if (form.amount.amount_kopecks < product.min_amount.amount_kopecks || form.amount.amount_kopecks > product.max_amount.amount_kopecks) return "Сумма вне диапазона продукта.";
  if (form.term_months < product.min_term_months || form.term_months > product.max_term_months) return "Срок вне диапазона продукта.";
  if (requireDocuments && product.required_document_types.some(type => !documents.some(document => document.document_type === type))) return "Приложите обязательные документы.";
  return null;
}
