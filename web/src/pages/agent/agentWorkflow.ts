import type { AssistanceCase, NeedFields } from "../../assistance/model";

export const MAX_COMPARISON = 3;

export function offerExpired(expiresAt: string | undefined, now: number): boolean {
  return expiresAt !== undefined && Date.parse(expiresAt) <= now;
}

export function remainingAssignmentTime(expiresAt: string, now: number): string {
  const seconds = Math.max(0, Math.ceil((Date.parse(expiresAt) - now) / 1_000));
  return Math.floor(seconds / 60) + ":" + String(seconds % 60).padStart(2, "0");
}

export function reservedPlaces(rows: readonly Pick<AssistanceCase, "stage" | "expiresAt">[], now: number): number {
  return rows.filter(({ stage, expiresAt }) =>
    stage === "ACTIVE" || stage === "PENDING_ACTIVATION" || (stage === "OFFERED" && !offerExpired(expiresAt, now)),
  ).length;
}

export function toggleCompared(ids: string[], productId: string): string[] {
  if (ids.includes(productId)) return ids.filter((id) => id !== productId);
  return ids.length < MAX_COMPARISON ? [...ids, productId] : ids;
}

export function missingNeedFields(need: NeedFields): string[] {
  const fields: string[] = [];
  if (!need.purpose) fields.push("цель");
  if (!need.requested_amount_kopecks) fields.push("сумма");
  if (!need.requested_term_months) fields.push("срок");
  if (need.purpose === "OTHER" && !need.purpose_description?.trim()) fields.push("пояснение цели");
  return fields;
}

export function awaitingPackage(row: AssistanceCase): boolean {
  return row.changeSet?.status === "AWAITING_CLIENT"
    && row.changeSet.applicationVersion === row.application?.version
    && row.changeSet.requestId === row.application?.infoRequest?.id;
}

export function agentStatus(row: AssistanceCase, now: number): AssistanceCase["stage"] | "WAITING_CLIENT" | "WAITING_BANK" {
  if (row.stage === "OFFERED" && offerExpired(row.expiresAt, now)) return "EXPIRED";
  if (row.stage !== "ACTIVE") return row.stage;
  const app = row.application;
  if (row.recommendation?.status === "AWAITING_CLIENT" || awaitingPackage(row) || app?.status === "OFFER_AVAILABLE" || app?.status === "FORMALIZING") {
    return "WAITING_CLIENT";
  }
  if (!app || app.status === "DRAFT" || (app.status === "NEEDS_INFO" && app.infoRequest)) return "ACTIVE";
  return "WAITING_BANK";
}
