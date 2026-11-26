import type { BankAssessment, Candidate } from "../api/types";

export type OfferBasis = { candidates: Candidate[]; freshness: BankAssessment["freshness"]; status?: string } | null;

const processing = new Set(["SUBMITTED", "VALIDATION", "ENRICHMENT", "SCORING", "DECISION"]);

export function offerBasis(data: BankAssessment | null, now = Date.now()): OfferBasis {
  if (!data) return null;
  const result = data.assessment;
  let freshness = data.freshness;
  if (!result) {
    // Older bank services sent PENDING even when validation had stopped.
    if (freshness !== "PENDING" || !processing.has(data.case_status)) freshness = "NOT_RUN";
  } else if (freshness === "CURRENT" && !(Date.parse(result.valid_until) > now)) {
    freshness = "STALE";
  }
  return {
    freshness,
    status: result?.status,
    candidates: freshness === "CURRENT" ? (result?.candidates ?? []).filter((c) => Date.parse(c.valid_until) > now) : [],
  };
}
