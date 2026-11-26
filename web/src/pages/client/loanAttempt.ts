import type { components } from "../../api/generated/client-credit";
import { isUuid } from "../../lib/util";

export type LoanAttempt = { key: string; etag: string; amount: number; kind: components["schemas"]["Repayment"]["kind"] | "TRANCHE" };

export function readLoanAttempt(storageKey: string): LoanAttempt | null {
  try {
    const raw = sessionStorage.getItem(storageKey);
    if (!raw) return null;
    const value = JSON.parse(raw);
    if (value && typeof value.key === "string" && isUuid(value.key) &&
        typeof value.etag === "string" && /^"[0-9]+"$/.test(value.etag) &&
        Number.isSafeInteger(value.amount) && value.amount > 0 &&
        ["TRANCHE", "SCHEDULED", "EARLY_PARTIAL", "EARLY_FULL"].includes(value.kind)) return value;
  } catch { /* The send action checks storage availability before sending. */ }
  return null;
}
