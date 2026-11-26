import type { ApplicationFormPatch, AssessmentPreferences, PurposeTag } from "../../api/types";

export type DraftValues = { amount?: number | null; term?: number; purpose?: PurposeTag; description?: string; pendingPrefill?: ApplicationFormPatch; pendingPrefs?: AssessmentPreferences; baseVersion?: number };

export const positiveInteger = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value > 0;
const validPurpose = (value: unknown): value is PurposeTag => value === "WORKING_CAPITAL" || value === "EQUIPMENT" || value === "EXPANSION" || value === "OTHER";
export const isRecord = (value: unknown): value is Record<string, unknown> => typeof value === "object" && value !== null && !Array.isArray(value);

export function decodeDraft(value: unknown, now = Date.now()): DraftValues | undefined {
  if (!isRecord(value) || !positiveInteger(value.expiresAt) || value.expiresAt <= now) return undefined;
  const out: DraftValues = {};
  if (value.amount === null || positiveInteger(value.amount)) out.amount = value.amount;
  if (positiveInteger(value.term) && value.term <= 2147483647) out.term = value.term;
  if (validPurpose(value.purpose)) out.purpose = value.purpose;
  if (typeof value.description === "string" && Array.from(value.description).length <= 1000 && !/[\u0000\uD800-\uDFFF]/u.test(value.description)) out.description = value.description;
  if (typeof value.baseVersion === "number" && Number.isSafeInteger(value.baseVersion) && value.baseVersion >= 0) out.baseVersion = value.baseVersion;
  if (out.baseVersion !== undefined && isRecord(value.pendingPrefill)) {
    const raw = value.pendingPrefill;
    const patch: ApplicationFormPatch = {};
    if (isRecord(raw.amount) && raw.amount.currency === "RUB" && positiveInteger(raw.amount.amount_kopecks)) patch.amount = { amount_kopecks: raw.amount.amount_kopecks, currency: "RUB" };
    if (positiveInteger(raw.term_months) && raw.term_months <= 2147483647) patch.term_months = raw.term_months;
    if (validPurpose(raw.purpose)) patch.purpose = raw.purpose;
    if (typeof raw.purpose_description === "string" && Array.from(raw.purpose_description).length <= 1000 && !/[\u0000\uD800-\uDFFF]/u.test(raw.purpose_description)) patch.purpose_description = raw.purpose_description;
    if (Object.keys(patch).length) out.pendingPrefill = patch;
  }
  if (out.baseVersion !== undefined && isRecord(value.pendingPrefs)) {
    const raw = value.pendingPrefs;
    if (raw.priority === "" || raw.priority === "KEEP_AMOUNT" || raw.priority === "LOW_PAYMENT" || raw.priority === "LOW_TOTAL_COST") {
      const prefs: AssessmentPreferences = { priority: raw.priority };
      for (const key of ["max_payment_kopecks", "max_term_months", "minimum_useful_amount_kopecks"] as const) {
        const entry = raw[key];
        if (entry === null || positiveInteger(entry)) prefs[key] = entry;
      }
      out.pendingPrefs = prefs;
    }
  }
  return out;
}

export function hasDraftConflict(saved: DraftValues, serverVersion: number): boolean {
  return !!(saved.pendingPrefill || saved.pendingPrefs) && saved.baseVersion !== serverVersion;
}
