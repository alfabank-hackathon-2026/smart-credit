import type { components } from "../api/generated/partner-common";
import { ApiError } from "../api/problem";
import type { BankAssessment, BankStatus, Candidate, Offer, Product } from "../api/types";
import { isBoundedText } from "../lib/applicationValidation";
import { etag, isUuid, uuid } from "../lib/util";

type S = components["schemas"];
type Decision = S["CounterofferDecision"];
type BankReview = S["BankCounterofferReview"];
type Revision = S["CounterofferRevision"];
type Replay<T> = Record<string, { fingerprint: string; response: T }>;

export type DemoCounteroffer = {
  review: S["CounterofferReview"];
  pending?: { id: string; at: number; version: number };
  agentRequests: Replay<Decision>;
  bankRequests: Replay<BankReview>;
};

export function bankReview(state: DemoCounteroffer, caseVersion: number): BankReview {
  const { review } = state;
  const { current, route } = review;
  const next_action = current.status === "APPROVED" ? "OFFER_ISSUED"
    : current.status === "EXPIRED" || current.status === "CHANGES_REQUESTED" ? "REVISE_TERMS"
    : route.recipient === "BLOCKED" ? "RESTORE_AGENT_ACCESS"
    : route.recipient === "PENDING" ? "WAIT_FOR_ROUTING" : "WAIT_FOR_AGENT";
  return { review, case_version: caseVersion, next_action };
}

export function routeReview(state: DemoCounteroffer, agentId: string | undefined, linked: boolean) {
  const route = state.review.route;
  const recipient = linked && agentId ? "ASSIGNED_AGENT" : "BLOCKED";
  const block_reason = !linked ? "GRANT_REVOKED" : agentId ? undefined : "NO_ASSIGNEE";
  const assigned_agent_id = linked ? agentId : undefined;
  if (route.recipient === recipient && route.assigned_agent_id === assigned_agent_id && route.block_reason === block_reason) return false;
  state.review.route = { version: route.version + 1, recipient, assigned_agent_id, block_reason, checked_at: new Date().toISOString() };
  return true;
}

export function addDemoRevision(state: DemoCounteroffer | undefined, details: Pick<Revision, "case_id" | "application_id" | "partner_id" | "original_terms">,
  proposed: Revision["proposed_terms"], explanation: string, expiry: string): DemoCounteroffer {
  const now = new Date().toISOString();
  const previous = state?.review.current;
  const current: Revision = { ...details, negotiation_id: previous?.negotiation_id ?? uuid(),
    proposal_version: (previous?.proposal_version ?? 0) + 1, status: "PENDING_AGENT", proposed_terms: proposed,
    bank_explanation: explanation, created_at: now, expires_at: expiry };
  if (!state) return { review: { version: 1, current, revisions: [current], decisions: [],
    route: { version: 1, recipient: "PENDING", checked_at: now } }, agentRequests: {}, bankRequests: {} };
  const { review } = state;
  review.revisions = [...review.revisions.map(revision => revision.proposal_version === previous?.proposal_version
    ? { ...revision, status: "SUPERSEDED" as const } : revision), current];
  review.current = current;
  review.version++;
  return state;
}

export function demoReviewRequest<T>(requests: Replay<T>, req: Request, body: object, actor: string) {
  const key = req.headers.get("Idempotency-Key");
  if (!key || !isUuid(key)) throw new ApiError(400, "Нужен ключ запроса.", "INVALID_REQUEST");
  const id = `${actor}:${key}`;
  const version = req.headers.get("If-Match");
  const fingerprint = JSON.stringify([version, body]);
  const replay = requests[id];
  if (replay && replay.fingerprint !== fingerprint) throw new ApiError(409, "Данные повторного запроса изменились.", "IDEMPOTENCY_CONFLICT");
  return { replay: replay?.response, check: (review: S["CounterofferReview"], target: Pick<Revision, "negotiation_id" | "proposal_version">) => {
    if (version !== etag(review.version) || target.negotiation_id !== review.current.negotiation_id || target.proposal_version !== review.current.proposal_version) {
      throw new ApiError(409, "Банк обновил предложение. Проверьте текущую версию.", "COUNTEROFFER_VERSION_CONFLICT");
    }
  }, save: (response: T) => { requests[id] = { fingerprint, response: structuredClone(response) }; return response; } };
}

export function submitDemoDecision(state: DemoCounteroffer, req: Request, body: S["CounterofferDecisionInput"], actor: string, status: BankStatus, now: number) {
  const command = demoReviewRequest(state.agentRequests, req, body, actor);
  if (command.replay) return command.replay;
  const { review } = state;
  command.check(review, body);
  if (Date.parse(review.current.expires_at) <= now) throw new ApiError(410, "Срок предложения истёк.", "COUNTEROFFER_EXPIRED");
  if (status !== "AGENT_NEGOTIATION" || review.current.status !== "PENDING_AGENT" || state.pending) {
    throw new ApiError(409, "Предложение уже обрабатывается или перешло на другой этап.", "COUNTEROFFER_STATE_CONFLICT");
  }
  if ((body.action !== "APPROVE" && body.action !== "REQUEST_CHANGES") ||
    (body.comment !== undefined && !isBoundedText(body.comment, 1000)) ||
    (body.action === "REQUEST_CHANGES" && !body.comment?.trim())) {
    throw new ApiError(422, "Укажите, что нужно изменить в условиях.", "INVALID_COUNTEROFFER");
  }
  const decision: Decision = { decision_id: uuid(), negotiation_id: body.negotiation_id, proposal_version: body.proposal_version,
    action: body.action, comment: body.comment, agent_id: actor, decided_at: new Date(now).toISOString(), result: "PENDING" };
  review.decisions.push(decision);
  state.pending = { id: decision.decision_id, at: now + 1500, version: review.version };
  return command.save(decision);
}

export function advanceDemoReview(state: DemoCounteroffer, now: number, status: BankStatus): { changed: boolean; final?: Offer } {
  const { review, pending } = state;
  const { current } = review;
  function saveCurrent() {
    review.revisions = review.revisions.map(revision => revision.proposal_version === current.proposal_version ? current : revision);
  }
  const expired = status === "AGENT_NEGOTIATION" && current.status === "PENDING_AGENT" && Date.parse(current.expires_at) <= now;
  if (expired) { current.status = "EXPIRED"; review.version++; saveCurrent(); }
  if (!pending || pending.at > now) return { changed: expired };
  state.pending = undefined;
  const decision = review.decisions.find(item => item.decision_id === pending.id)!;
  decision.result = decision.proposal_version !== current.proposal_version ? "STALE_VERSION"
    : current.status === "EXPIRED" ? "EXPIRED"
    : status !== "AGENT_NEGOTIATION" || current.status !== "PENDING_AGENT" ? "STATE_CONFLICT"
    : pending.version !== review.version ? "STALE_VERSION" : "APPLIED";
  review.version++;
  if (decision.result !== "APPLIED") return { changed: true };
  if (decision.action === "REQUEST_CHANGES") {
    current.status = "CHANGES_REQUESTED";
    saveCurrent();
    return { changed: true };
  }
  const final: Offer = { ...current.proposed_terms, id: uuid(), kind: "OFFER", expires_at: current.expires_at,
    explanation: current.bank_explanation, source_counteroffer: { negotiation_id: current.negotiation_id,
      proposal_version: current.proposal_version, decision_id: decision.decision_id } };
  current.status = "APPROVED";
  current.final_offer_id = decision.final_offer_id = final.id;
  saveCurrent();
  return { changed: true, final };
}

export function demoCreditTerms(amount: number, months: number, rate: number): S["CreditTerms"] {
  const anchor = new Date();
  const schedule_date = anchor.toISOString().slice(0, 10);
  let balance = amount;
  let previous = Date.parse(schedule_date);
  const payment_schedule = Array.from({ length: months }, (_, index) => {
    const number = index + 1;
    const last = new Date(Date.UTC(anchor.getUTCFullYear(), anchor.getUTCMonth() + number + 1, 0));
    last.setUTCDate(Math.min(anchor.getUTCDate(), last.getUTCDate()));
    const due_date = last.toISOString().slice(0, 10);
    const days = (last.getTime() - previous) / 86400000;
    previous = last.getTime();
    const interest_kopecks = Math.round(balance * rate / 3650000) * days;
    const principal_kopecks = Math.floor(amount / months) + (index < amount % months ? 1 : 0);
    balance -= principal_kopecks;
    return { number, period: due_date.slice(0, 7), due_date, interest_kopecks, principal_kopecks,
      payment_kopecks: interest_kopecks + principal_kopecks, balance_kopecks: balance };
  });
  return { financing_mode: "SINGLE", repayment_method: "DIFFERENTIATED", interest_day_count: "ACT_365_FIXED",
    security_requirements: [], schedule_date, payment_schedule };
}

export function demoCounterofferAssessment(id: string, status: BankStatus, version: number, createdAt: string, product: Product): BankAssessment {
  const validUntil = new Date(Date.now() + 3600000).toISOString();
  const candidates: Candidate[] = [800_000, 900_000].map((amount, index) => {
    const amount_kopecks = amount * 100;
    const term_months = index === 0 ? 9 : 12;
    const rate_bps = product.indicative_rate_bps ?? 1900;
    const { payment_schedule: payments, schedule_date } = demoCreditTerms(amount_kopecks, term_months, rate_bps);
    const total_interest_kopecks = payments!.reduce((sum, row) => sum + row.interest_kopecks, 0);
    return { candidate_id: `demo-variant-${index + 1}`, product_id: product.id, product_name: product.name, product_version: product.version,
      base: null, stress: null, base_coverage_bps: 15300, stress_coverage_bps: 12200, status: "AVAILABLE", valid_until: validUntil,
      uncovered_need_kopecks: (1_000_000 - amount) * 100,
      schedule: { amount_kopecks, term_months, rate_bps, currency: "RUB", method: "differentiated-act365-daily-half-up-v1", schedule_date, payments: payments!,
        payment_kopecks: Math.max(...payments!.map(row => row.payment_kopecks)), total_interest_kopecks, total_payment_kopecks: amount_kopecks + total_interest_kopecks } };
  });
  return { version, case_status: status, freshness: "CURRENT", input_revision: 1, assessment_generation: 1, baseline_v1: null,
    assessment: { assessment_id: id, schema_version: 1, status: "READY_FOR_CONFIRMATION", valid_until: validUntil, as_of: createdAt,
      assessment_generation: 1, input_revision: 1, input_hash: "demo", policy_version: "demo", policy_checksum: "demo",
      checks: { conclusion: "PASS", codes: [], sources: [], registration_date_is_activity_proxy: false },
      risk: { status: "ASSESSED", score: 760, grade: "B", baseline_score: 760, config_checksum: "demo", model_version: "demo", factors: [], issues: [] },
      changes: [], issues: [], original_failure_codes: [], candidates } };
}
