import { command, type CommandHistory } from "./command";
import { settlementRequest, type DemoSettlement } from "./settlements";
import type { components } from "../api/generated/partner-common";
import type { CurrentUser, Product } from "../api/types";
import { ApiError } from "../api/problem";
import { documentFileName, documentUploadError } from "../assistance/documentUpload";
import { documentLabel } from "../lib/labels";
import { uuid } from "../lib/util";

type S = components["schemas"];
type Doc = S["DocumentMetadata"];
type Task = S["CollectionTask"] & { document?: Doc };
export type PartnerDemoCase = {
  prospect: S["Prospect"];
  item: S["PartnerCase"];
  dossier: S["Dossier"];
  invitation?: S["IssuedInvitation"];
  confirmedAt?: string;
  authorizedOrganization?: string;
  applicationCommands?: CommandHistory;
  tasks: Task[];
  files: Record<string, string>;
};
const agency = "10000000-0000-4000-8000-000000000010";
const now = () => new Date().toISOString();
const money = (amount_kopecks: number) => ({ amount_kopecks, currency: "RUB" as const });
const tariff: S["Tariff"] = { rule_version: 1, rate_bps: 100, basis: "POSTED_DISBURSEMENT", currency: "RUB" };

function denied(): never { throw new ApiError(404, "Дело или документ недоступны."); }
function conflict(message: string): never { throw new ApiError(409, message); }
function version(req: Request, current: number) {
  if (req.headers.get("If-Match") !== '"' + current + '"') conflict("Версия изменилась. Обновите страницу.");
}

export function prospect(details: S["ProspectInput"]): S["Prospect"] {
  return { id: uuid(), version: 1, partner_id: agency, details, created_at: now() };
}
export function openCase(p: S["Prospect"], agent: string): PartnerDemoCase {
  const id = uuid();
  return { prospect: p, item: { id, version: 1, partner_id: agency, prospect_id: p.id,
    company_name: p.details.company_name, originating_agent_id: agent, status: "AVAILABLE",
    created_at: now(), updated_at: now() },
    dossier: { case_id: id, version: 1, draft: { request_from_client: [] }, documents: [], collection_options: [], issues: [] },
    tasks: [], files: {} };
}

export function setOptions(dossier: S["Dossier"], product: Product) {
  dossier.collection_options = product.required_document_types
    .map(type => ({ item: { kind: "DOCUMENT", document_type: type, requirement_id: type }, label: documentLabel[type] }));
}

function touch(c: PartnerDemoCase) { c.item.version++; c.item.updated_at = now(); }

function invalidate(c: PartnerDemoCase) {
  if (c.invitation?.invitation.status === "PENDING") c.invitation.invitation.status = "REVOKED";
  c.item.status = "IN_PROGRESS";
  c.dossier.version++;
  touch(c);
}
export function linkCase(c: PartnerDemoCase, orgId: string, applicationId: string) {
  const link = { application_id: applicationId, org_id: orgId, assistance_id: uuid(), assignment_id: uuid() };
  c.confirmedAt = now();
  c.item.link = link;
  c.item.status = "LINKED";
  const invitation = c.invitation?.invitation;
  if (invitation?.status === "PENDING") Object.assign(invitation, { status: "LINKED", link, version: invitation.version + 1 });
  touch(c);
}

export function requestItem(c: PartnerDemoCase, item: S["CollectionItemSpec"], delegated = false) {
  const task = c.tasks.find(t => t.item.requirement_id === item.requirement_id);
  if (task) {
    if (task.status === "ANSWERED") {
      task.status = "OPEN";
      task.version++;
      delete task.document;
    }
    return task;
  }
  const direct = c.dossier.draft.request_from_client.some(r => r.requirement_id === item.requirement_id);
  const created: Task = { item, status: "OPEN", version: 1, can_delegate: !direct,
    recipient: delegated && !direct ? "ASSIGNED_AGENT" : "BORROWER_DIRECT" };
  c.tasks.push(created);
  return created;
}

type Context = {
  settlement?: DemoSettlement;
  failDocument: boolean;
  cases: PartnerDemoCase[];
  prospects: S["Prospect"][];
  members: S["PartnerMember"][];
  products: Product[];
  submitDossier: (c: PartnerDemoCase, agent: CurrentUser) => void;
  application: (c: PartnerDemoCase, agent: CurrentUser, req: Request) => Promise<unknown>;
  attach: (id: string, doc: Doc) => void;
  draft: (id: string) => boolean;
  counteroffer: (c: PartnerDemoCase, me: CurrentUser, req: Request, decision: boolean) => Promise<Response>;
  funding: (id: string) => { amount: number; at: string; loan: string; posting: string } | undefined;
};

async function upload(req: Request, c: PartnerDemoCase, suppliedType?: Doc["document_type"]) {
  const body = await req.formData();
  const file = body.get("file");
  if (!(file instanceof File) || !file.name.toLowerCase().endsWith(".pdf")) throw new ApiError(422, "Выберите PDF.");
  const invalid = await documentUploadError(file);
  if (invalid) throw new ApiError(422, invalid);
  const bytes = new Uint8Array(await file.arrayBuffer());
  const data = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(",")[1]);
    reader.onerror = reject;
    reader.readAsDataURL(file);
  });
  const doc: Doc = { id: uuid(), document_type: suppliedType ?? body.get("document_type") as Doc["document_type"],
    file_name: documentFileName(file.name), content_type: "application/pdf", size_bytes: bytes.length,
    sha256: Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)), n => n.toString(16).padStart(2, "0")).join(""),
    uploaded_at: now(), is_mock: true };
  c.files[doc.id] = data;
  return doc;
}
function documentResponse(c: PartnerDemoCase, id: string, includeAnswers = false) {
  const doc = c.dossier.documents.find(d => d.id === id)
    ?? (includeAnswers ? c.tasks.find(t => t.document?.id === id)?.document : undefined);
  if (!doc) return denied();
  return fileResponse(c, doc);
}
function fileResponse(c: PartnerDemoCase, doc: Doc) {
  const id = doc.id;
  const data = Uint8Array.from(atob(c.files[id]), ch => ch.charCodeAt(0));
  return new Response(data, { headers: { "Content-Type": doc.content_type ?? "text/plain" } });
}
function review(c: PartnerDemoCase, ctx: Context): S["BorrowerReview"] {
  return { invitation: c.invitation!.invitation, partner_name: "Демо-агентство", company_name: c.item.company_name,
    inn: c.prospect.details.inn, originator_name: ctx.members.find(m => m.agent_id === c.item.originating_agent_id)!.display_name,
    consent_version: 1, consent_text: "Разрешаю передать эту версию папки банку для оформления заявки.", dossier: c.dossier };
}

function wallet(ctx: Context, me: CurrentUser, path: string[], req: Request) {
  const entries: S["WalletEntry"][] = [];
  const receipts: S["CaseCommission"][] = [];
  for (const c of ctx.cases) {
    const link = c.item.link;
    if (!link) continue;
    const funded = ctx.funding(link.application_id);
    const earned = money(funded ? Math.round(funded.amount * tariff.rate_bps / 10000) : 0);
    const forecast = money(funded ? 0 : Math.round((c.dossier.draft.fields?.amount?.amount_kopecks ?? 0) / 100));
    receipts.push({ case_id: c.item.id, earned, paid: money(0), forecast, tariff, attribution: { case_id: c.item.id,
      partner_id: agency, originating_agent_id: c.item.originating_agent_id, application_id: link.application_id,
      channel: "AGENT", fixed_at: c.confirmedAt ?? c.item.created_at } });
    if (funded) entries.push({ id: link.assistance_id, case_id: c.item.id, application_id: link.application_id,
      loan_id: funded.loan, posting_id: funded.posting, recorded_at: funded.at, posted_on: funded.at.slice(0,10),
      kind: "ACCRUAL", amount: earned, basis_amount: money(funded.amount), tariff });
  }
  const manager = ctx.members.some(m => m.agent_id === me.id && m.active && m.role === "MANAGER");
  const bank = path[0] === "backoffice";
  if (bank ? me.role !== "ADMIN" : me.role !== "AGENT") throw new ApiError(403, "Нет доступа к расчётам.");
  if (path[2] === "cases") return receipts.find(r => r.case_id === path[3] && (manager || r.attribution?.originating_agent_id === me.id)) ?? denied();
  if (!bank && !manager) throw new ApiError(403, "Требуется менеджер агентства.");
  const settlement = ctx.settlement;
  if (settlement && ["unsettled-partners", "statements", "payouts", "documents"].includes(path[2])) {
    return settlementRequest(settlement, req, me.id, bank, agency, entries, ctx.failDocument);
  }
  if (req.method !== "GET") return denied();
  if (settlement?.statement && path[2] === "entries") {
    const filter = new URL(req.url).searchParams.get("statement_id");
    return { items: !filter || filter === settlement.statement.id ? settlement.entries : [] };
  }
  if (path[2] === "documents") return { items: [] };

  if (path[2] === "entries") return { items: entries };
  if (path[2] === "statements") return { items: [] };
  return { partner_id: agency, forecast: money(receipts.reduce((sum,r) => sum + r.forecast.amount_kopecks, 0)),
    unsettled: money(settlement?.statement ? 0 : entries.reduce((sum,e) => sum + e.amount.amount_kopecks, 0)), paid: money(0),
    payable: settlement?.statement?.status === "APPROVED" ? settlement.statement.total : money(0), in_transfer: settlement?.payout?.amount ?? money(0), as_of: now() };
}

async function collect(ctx: Context, req: Request, c: PartnerDemoCase, parts: string[], agent: boolean) {
  if (req.method === "GET" && !parts.length) {
    if (agent) return { bank_status: c.tasks.some(t => t.status === "OPEN") ? "WAITING" : "COMPLETE",
      tasks: c.tasks.filter(t => t.recipient === "ASSIGNED_AGENT").map(({ item, version, status }) => ({ item, version, status })) };
    return { items: c.tasks.map(({document: _document, ...task}) => task) };
  }
  const task = c.tasks.find(t => t.item.requirement_id === decodeURIComponent(parts[0] ?? ""));
  if (!task || (agent && task.recipient !== "ASSIGNED_AGENT")) return denied();
  version(req, task.version);
  if (!agent && parts[1] === "access" && req.method === "PUT" && task.can_delegate) {
    const body = await req.json() as S["CollectionAccess"];
    task.recipient = body.recipient;
  } else if (parts[1] === "answer" && req.method === "POST" && task.status === "OPEN") {
    task.document = await upload(req, c, task.item.document_type);
    ctx.attach(c.item.link!.application_id, task.document);
    task.status = "ANSWERED";
  } else return denied();
  task.version++;
  return { item: task.item, status: task.status, version: task.version };
}

async function bankRequest(ctx: Context, me: CurrentUser, req: Request, p: string[]) {
  const get = req.method === "GET";
  if (me.role !== "ANALYST" && me.role !== "ADMIN") return denied();
  if (p[1] === "partner-intakes" && get) {
    return { items: ctx.cases.flatMap(c => c.item.link && ctx.draft(c.item.link.application_id) ?
      [{ application_id: c.item.link.application_id, dossier_version: c.dossier.version,
        company_name: c.item.company_name, company_inn: c.prospect.details.inn,
        product_name: ctx.products.find(product => product.id === c.dossier.draft.product_id)?.name,
        received_at: c.confirmedAt ?? c.item.updated_at }] : []) };
  }
  const c = ctx.cases.find(c => c.item.link?.application_id === p[2]);
  if (!c) return denied();
  if (p[3] === "documents" && get) {
    return documentResponse(c, p[4], true);
  }
  if (get) return { application_id: p[2], dossier_version: c.dossier.version, supplied_documents: c.dossier.documents,
    supplied_fields: c.dossier.draft.fields, collection_options: c.dossier.collection_options.map(o => o.item),
    request_from_client: c.dossier.draft.request_from_client,
    tasks: c.tasks.map(t => ({ ...t, request_revision: t.version, routing_version: t.version })) };
  if (req.method !== "POST" || p[4] !== "requests") return denied();
  const requested = await req.json() as S["CollectionItemSpec"];
  const item = c.dossier.collection_options.find(option => option.item.requirement_id === requested.requirement_id)?.item;
  if (!item) return denied();
  const task = requestItem(c, item);
  return { ...task, request_revision: task.version };
}

async function borrowerRequest(ctx: Context, me: CurrentUser, req: Request, p: string[]) {
  const get = req.method === "GET";
  if (me.role !== "CLIENT") return denied();
  const own = ctx.cases.filter(c => me.organization?.inn === c.prospect.details.inn);
  if (p[1] === "applications") {
    const c = own.find(c => c.item.link?.application_id === p[2]);
    if (!c) return denied();
    if (p[3] === "documents" && get) {
      return documentResponse(c, p[4], true);
    }
    return collect(ctx, req, c, p.slice(4), false);
  }
  if (p[2] === "resolve" && !get) {
    const { invitation_token } = await req.json();
    const c = own.find(c => c.invitation?.invitation_token === invitation_token && c.invitation?.invitation.status === "PENDING");
    return c ? review(c, ctx) : denied();
  }
  const c = own.find(c => c.invitation?.invitation.id === p[2]);
  if (!c || c.invitation?.invitation.status === "REVOKED") return denied();
  if (get && p[3] === "documents") return documentResponse(c, p[4]);
  if (get) return review(c, ctx);
  return denied();
}

export async function partnerRequest(ctx: Context, me: CurrentUser, req: Request) {
  const url = new URL(req.url);
  const p = url.pathname.slice(5).split("/");
  const get = req.method === "GET";
  if (p[0] === "backoffice" && p[1] === "partner-settlements") return wallet(ctx, me, p, req);
  if (p[0] === "backoffice") return bankRequest(ctx, me, req, p);
  if (p[0] === "client") return borrowerRequest(ctx, me, req, p);
  const member = ctx.members.find(m => m.agent_id === me.id);
  if (me.role !== "AGENT" || !member) return denied();
  if (p[1] === "partner" && get) return p[2] === "members" ? { items: ctx.members } : { partner_id: agency, legal_name: "Демо-агентство", membership: member };
  if (p[1] === "partner-products" && get) return { items: ctx.products, catalog_version: 1 };
  if (p[1] === "wallet") return wallet(ctx, me, p, req);
  if (p[1] === "prospects") {
    if (get) return { items: ctx.prospects.filter(v => v.details.inn.includes(url.searchParams.get("search") ?? "")) };
    const next = prospect(await req.json());
    if (ctx.prospects.some(p => p.details.inn === next.details.inn)) conflict("Компания с таким ИНН уже есть.");
    ctx.prospects.push(next);
    return next;
  }
  const visible = ctx.cases.filter(c => member.role === "MANAGER" || c.item.status === "AVAILABLE" || c.item.assigned_agent_id === me.id || (c.item.status === "CLOSED" && c.item.originating_agent_id === me.id));
  if (!p[2]) {
    if (get) {
      const status = url.searchParams.get("status");
      const cases = visible.map(c => c.item).filter(item => !status || item.status === status);
      const cursor = url.searchParams.get("cursor");
      const start = cursor ? cases.findIndex(item => item.id === cursor) + 1 : 0;
      const limit = Number(url.searchParams.get("limit") ?? 30);
      const items = cases.slice(start, start + limit);
      return { items, next_cursor: start + limit < cases.length ? items.at(-1)?.id : undefined };
    }
    const body = await req.json();
    const group = ctx.prospects.find(v => v.id === body.prospect_id);
    if (!group) return denied();
    const c = openCase(group, me.id);
    ctx.cases.unshift(c);
    return c.item;
  }
  const c = visible.find(v => v.item.id === p[2]);
  if (!c) return denied();
  if (!p[3] && get) return c.item;
  if (c.item.status === "CLOSED") return denied();
  const assigned = me.id === c.item.assigned_agent_id;
  if (p[3] === "submit" && !p[4] && req.method === "POST" && member.active && assigned && c.authorizedOrganization) {
    return command(c.applicationCommands ??= {}, req, me.id, {}, () => {
      version(req, c.dossier.version);
      if (c.item.link || !["IN_PROGRESS", "AWAITING_CLIENT"].includes(c.item.status)) conflict("Папка уже отправлена.");
      ctx.submitDossier(c, me);
      return { result: c.item, version: c.item.version };
    }).result;
  }
  if (p[3] === "application" && !p[4] && (get || req.method === "POST") && member.active && assigned && c.item.status === "LINKED" && c.authorizedOrganization) {
    return ctx.application(c, me, req);
  }
  if (p[3] === "counteroffer-review" && member.active && assigned && c.item.status === "LINKED" && c.item.link &&
    ((get && !p[4]) || (req.method === "POST" && p[4] === "decisions"))) return ctx.counteroffer(c, me, req, !get);
  if (p[3] === "collection" && assigned && c.item.status === "LINKED") return collect(ctx, req, c, p.slice(4), true);
  if (p[3] === "dossier" && get && (assigned || member.role === "MANAGER")) {
    return p[4] === "documents" ? documentResponse(c, p[5]) : c.dossier;
  }
  if (["claim", "close", "assign"].includes(p[3]) && req.method === "POST") {
    version(req, c.item.version);
    if (p[3] === "claim" && c.item.status === "AVAILABLE") {
      c.item.assigned_agent_id = me.id;
      c.item.status = "IN_PROGRESS";
    } else if (p[3] === "assign" && member.role === "MANAGER") {
      const { agent_id } = await req.json();
      if (!ctx.members.some(m => m.agent_id === agent_id)) return denied();
      c.item.assigned_agent_id = agent_id;
      c.item.status = c.item.link ? "LINKED" : "IN_PROGRESS";
      if (c.item.link) c.item.link.assignment_id = uuid();
      if (c.invitation?.invitation.status === "PENDING") c.invitation.invitation.status = "REVOKED";
    } else if (p[3] === "close" && (assigned || member.role === "MANAGER")) {
      c.item.status = "CLOSED";
      if (c.invitation?.invitation.status === "PENDING") c.invitation.invitation.status = "REVOKED";
      delete c.item.assigned_agent_id;
      for (const task of c.tasks) {
        task.recipient = "BORROWER_DIRECT";
        task.can_delegate = false;
        task.version++;
      }
    } else return denied();
    touch(c);
    return c.item;
  }
  if ((!assigned && member.role !== "MANAGER") || !["IN_PROGRESS", "AWAITING_CLIENT"].includes(c.item.status)) return denied();
  version(req, c.dossier.version);
  if (p[3] !== "dossier") return denied();
  if (req.method === "PUT") {
    const draft = await req.json() as S["DossierDraft"];
    const product = ctx.products.find(v => v.id === draft.product_id && v.version === draft.product_version);
    if (!product) throw new ApiError(422, "Выберите действующий продукт.");
    c.dossier.draft = draft;
    setOptions(c.dossier, product);
  } else if (p[4] === "documents" && req.method === "POST") {
    c.dossier.documents.push(await upload(req, c));
    const product = ctx.products.find(v => v.id === c.dossier.draft.product_id);
    if (product) setOptions(c.dossier, product);
    c.dossier.draft.request_from_client = c.dossier.draft.request_from_client.filter(r => c.dossier.collection_options.some(o => o.item.requirement_id === r.requirement_id));
  } else return denied();
  invalidate(c);
  return c.dossier;
}
