import type { components } from "../../api/generated/assistance-common";
import type { PurposeTag } from "../../api/types";

type NeedFields = components["schemas"]["CreateNeed"];
export const MAX_NEED_TERM_MONTHS = 120;

export type NeedInput = {
  purpose?: PurposeTag;
  description?: string;
  amount?: number | null;
  term: string;
  payment?: number | null;
  minimum?: number | null;
};

export function needInput(need: NeedFields): NeedInput {
  return {
    purpose: need.purpose,
    description: need.purpose_description,
    amount: need.requested_amount_kopecks,
    term: need.requested_term_months === undefined ? "" : String(need.requested_term_months),
    payment: need.max_payment_kopecks,
    minimum: need.minimum_useful_amount_kopecks,
  };
}

type NeedErrors = Partial<Record<"description" | "amount" | "term" | "payment" | "minimum", string>>;

export function normalizeNeed(input: NeedInput): { fields: NeedFields; errors: NeedErrors } {
  const fields: NeedFields = {};
  const errors: NeedErrors = {};
  if (input.purpose) fields.purpose = input.purpose;
  const description = input.description ?? "";
  if (Array.from(description).length > 1000 || /[\u0000\uD800-\uDFFF]/u.test(description)) {
    errors.description = "В пояснении должно быть не больше 1000 допустимых символов.";
  } else if (description.trim()) fields.purpose_description = description.trim();
  const amounts = [
    ["amount", "requested_amount_kopecks"],
    ["payment", "max_payment_kopecks"],
    ["minimum", "minimum_useful_amount_kopecks"],
  ] as const;
  for (const [key, field] of amounts) {
    const amount = input[key];
    if (amount === undefined) continue;
    if (amount === null || !Number.isSafeInteger(amount)) errors[key] = "Проверьте сумму.";
    else if (amount <= 0) errors[key] = "Укажите положительную сумму.";
    else fields[field] = amount;
  }
  const term = input.term.trim();
  if (term) {
    const months = Number(term);
    if (!/^\d+$/.test(term) || months <= 0 || months > MAX_NEED_TERM_MONTHS) {
      errors.term = `Укажите срок от 1 до ${MAX_NEED_TERM_MONTHS} месяцев.`;
    }
    else fields.requested_term_months = months;
  }
  if (fields.minimum_useful_amount_kopecks !== undefined && fields.requested_amount_kopecks !== undefined &&
      fields.minimum_useful_amount_kopecks > fields.requested_amount_kopecks) {
    errors.minimum = "Минимальная сумма не может быть больше запрошенной.";
  }
  return { fields, errors };
}

export function recommendationChoice(productId: string, currentProductId: string | undefined, confirmTransfer: boolean) {
  if (!currentProductId || productId === currentProductId) return { productId };
  return confirmTransfer ? { productId, move: true } : undefined;
}

export type AssistanceReference = { id: string; applicationId?: string; createdAt?: string };

const refsKey = (orgId: string) => `smart-credit:assistance-refs-v2:${orgId}`;

export function readAssistanceRefs(orgId: string): AssistanceReference[] {
  try {
    const refs: unknown = JSON.parse(sessionStorage.getItem(refsKey(orgId)) ?? "[]");
    if (!Array.isArray(refs)) return [];
    return refs.filter((row): row is AssistanceReference => row && typeof row.id === "string" &&
      (row.applicationId === undefined || typeof row.applicationId === "string") &&
      (row.createdAt === undefined || (typeof row.createdAt === "string" && Number.isFinite(Date.parse(row.createdAt)))));
  } catch {
    return [];
  }
}

export function rememberAssistance(orgId: string, ref: AssistanceReference) {
  try {
    const previous = readAssistanceRefs(orgId).filter((row) => row.id !== ref.id);
    sessionStorage.setItem(refsKey(orgId), JSON.stringify([ref, ...previous]));
  } catch {
    // The detail URL still allows opening this request with the current session.
  }
}

export function assistanceHref(params: { id: string } | { draft: string; new?: "1" }): string {
  return `/cabinet/assistance?${new URLSearchParams(params)}`;
}
