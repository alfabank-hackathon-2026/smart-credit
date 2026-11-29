import type { components } from "../api/generated/partner-common";
import { ApiError } from "../api/problem";
import { currentMoscowMonth } from "../lib/partnerSettlements";
import { uuid } from "../lib/util";
import { command, checkCommandVersion, type CommandHistory } from "./command";
import { renderPayoutDocument, type PayoutDocument } from "./payoutDocument";

type S = components["schemas"];
export type DemoSettlement = {
  commands: CommandHistory;
  statement?: S["Statement"];
  entries?: S["WalletEntry"][];
  payout?: S["Payout"];
  document?: PayoutDocument;
  pdf?: string;
};
const money = (amount_kopecks: number) => ({ currency: "RUB" as const, amount_kopecks });
const missing = () => new ApiError(404, "Запись не найдена.");
const conflict = () => new ApiError(409, "Операция недоступна для текущего состояния реестра.");
const response = (data: unknown, version = 1, status = 200) => Response.json(data, { status, headers: { ETag: '"' + version + '"' } });

async function preparePdf(state: DemoSettlement, doc: PayoutDocument) {
  try {
    const pdf = renderPayoutDocument(doc);
    const digest = await crypto.subtle.digest("SHA-256", Uint8Array.from(atob(pdf), c => c.charCodeAt(0)));
    doc.sha256 = Array.from(new Uint8Array(digest), n => n.toString(16).padStart(2, "0")).join("");
    state.pdf = pdf;
    doc.status = "READY";
  } catch {
    doc.status = "FAILED";
  }
}

export async function settlementRequest(state: DemoSettlement, req: Request, actor: string, bank: boolean, partner: string,
  entries: S["WalletEntry"][], failGeneration: boolean) {
  const url = new URL(req.url);
  const [section, id, action] = url.pathname.split("/").slice(4);
  const statement = state.statement;
  const payout = state.payout;
  const doc = state.document;
  const period = entries[0] && currentMoscowMonth(new Date(entries[0].recorded_at));
  const total = money(entries.reduce((sum, item) => sum + item.amount.amount_kopecks, 0));
  const legalName = "Демо-агентство";
  const get = req.method === "GET";
  const periodFilter = url.searchParams.get("period");
  if (get && section === "unsettled-partners" && bank) return response({ items: !statement && period && (!periodFilter || periodFilter === period)
    ? [{ partner_id: partner, period, entry_count: entries.length, legal_name: legalName, balance: total }] : [] });
  if (get && section === "documents") {
    const filter = url.searchParams.get("payout_id");
    if (filter && filter !== payout?.id) throw missing();
    if (!id) return response({ items: doc ? [doc] : [] });
    if (!doc || doc.id !== id || action !== "content") throw missing();
    if (!state.pdf) await preparePdf(state, doc);
    if (!state.pdf) throw new ApiError(503, "Формирование документа не удалось.", "DOCUMENT_GENERATION_FAILED");
    return new Response(Uint8Array.from(atob(state.pdf), c => c.charCodeAt(0)), { headers: { "Content-Type": "application/pdf",
      "Content-Disposition": 'attachment; filename="' + doc.number + '.pdf"', "Cache-Control": "private, no-store", ETag: '"' + doc.sha256 + '"' } });
  }
  if (get && section === "payouts" && id === payout?.id && payout) return response(payout, payout.version);
  if (section !== "statements") throw missing();
  if (get && !id) {
    const filters = { period: periodFilter, status: url.searchParams.get("status"), partner_id: url.searchParams.get("partner_id") };
    return response({ items: statement && Object.entries(filters).every(([key, value]) => !value || statement[key as keyof typeof filters] === value) ? [statement] : [] });
  }
  if (id && (!statement || id !== statement.id)) throw missing();
  if (get && statement) return action === "entries" ? response({ items: state.entries }) : response(statement, statement.version);
  if (req.method !== "POST") throw missing();
  const now = new Date().toISOString();
  const body = await req.json().catch(() => null);
  const saved = command(state.commands, req, actor, body, () => {
    if (bank && !id) {
      if (state.statement || !entries.length || body?.period !== period || body.partner_id !== partner) throw conflict();
      const next: S["Statement"] = { id: uuid(), version: 1, partner_id: partner, period: body.period, status: "REVIEW",
        total, opening_carry: money(0), opened_at: now };
      state.entries = entries.map(e => ({ ...e, statement_id: next.id }));
      state.statement = next;
      return { result: next, version: next.version };
    }
    if (!statement) throw missing();
    checkCommandVersion(req, statement.version);
    if (!bank && action === "approve" && statement.status === "REVIEW") {
      statement.status = "APPROVED";
      statement.approved_at = now;
    } else if (!bank && action === "dispute" && statement.status === "REVIEW" && body?.reason?.trim() && state.entries?.some(e => e.id === body.entry_id)) {
      statement.status = "DISPUTED";
      statement.disputed_entry_id = body.entry_id;
      statement.dispute_reason = body.reason;
    } else if (bank && action === "resolve-dispute" && statement.status === "DISPUTED" && body?.reason?.trim()) {
      statement.status = "REVIEW";
      statement.resolution = body.reason;
    } else if (bank && action === "payout" && statement.status === "APPROVED" && !state.payout) {
      const next: S["Payout"] = { id: uuid(), version: 1, status: "PENDING", partner_id: partner, statement_id: id,
        amount: statement.total, requested_at: now, attempt_id: uuid() };
      state.payout = next;
      statement.payout_id = next.id;
      statement.status = "PAYING";
      statement.version++;
      state.document = { id: uuid(), payout_id: next.id, partner_id: partner, number: "PR-" + next.id, created_at: now,
        status: failGeneration ? "FAILED" : "PENDING", snapshot: { bank_name: "Демонстрационный банк", recipient_legal_name: legalName,
          recipient_partner_id: partner, amount: next.amount, requested_at: now, basis: "Согласованный реестр агентского вознаграждения",
          requisites_note: "Банковские реквизиты не подтверждены.", statements: [{ id, period: statement.period, total: statement.total,
            entry_count: state.entries!.length, opening_carry: statement.opening_carry, entry_net: statement.total }] } };
      return { result: next, version: next.version };
    } else throw conflict();
    return { result: statement, version: ++statement.version };
  });
  if (state.document?.status === "PENDING") await preparePdf(state, state.document);
  return response(saved.result, saved.version, action === "payout" ? 202 : id ? 200 : 201);
}
