import { analysisLabels, failureReason, savedFacts, type SavedAnalysis } from "./savedAnalysis.ts";
import { formatAmount, readFacts } from "./documentFacts.ts";
import type { DocumentFacts, Period } from "./documentFacts.ts";
import { extractDocumentText } from "./documentText.ts";
import { documentLabel } from "../lib/labels.ts";

export interface ReviewDocument {
  id: string;
  file_name: string;
  document_type: string;
  uploaded_at?: string;
  coverage_period?: Period;
  requirement_id?: string;
  sha256?: string;
}
export interface ReviewInput {
  document: ReviewDocument;
  analysis?: SavedAnalysis;
  blob?: Blob;
  load?: (signal?: AbortSignal) => Promise<Blob | undefined>;
}
interface Requirement {
  id: string; label: string; kind: string; status: string; required_at?: string;
  period?: Period; accepted_document_types?: readonly string[]; document_ids?: readonly string[]; excluded_document_ids?: readonly string[];
}
export interface DocumentReviewContext {
  inn?: string; companyName?: string; amountKopecks?: number; termMonths?: number; purpose?: string;
  financialBasis?: string; financialPeriod?: Period; revenueKopecks?: number; profitKopecks?: number;
  requirements?: readonly Requirement[]; activeRequirementIds?: readonly string[];
}
type Finding = { kind: "issue" | "comparison" | "limitation"; message: string; documentIds: string[]; requirementId?: string };
export interface DocumentReview {
  documents: { id: string; name: string; status: "parsed" | "partial" | "unreadable"; analysisState?: SavedAnalysis["state"]; details: string[] }[];
  findings: Finding[];
  suggestedRequest: string;
  requirementIds: string[];
  documentTypes: string[];
}
interface Entry { doc: ReviewDocument; facts?: DocumentFacts; invalidOwner: boolean; manualCheck: boolean; readError?: string; saved?: SavedAnalysis }

const payerDocuments = new Set(["BANK_STATEMENT", "MANAGEMENT_REPORT", "ACCOUNTING_REPORT", "INCOME_LEDGER", "PATENT", "BUSINESS_PLAN", "TAX_DECLARATION_USN", "TAX_DECLARATION_3NDFL", "RECEIVABLES_PAYABLES"]);
const companyKey = (name: string) => name.normalize("NFKC").toLocaleLowerCase("ru").replace(/общество с ограниченной ответственностью/gu, "ооо").replace(/индивидуальный предприниматель/gu, "ип").replace(/[^\p{L}\d]/gu, "");
const day = (iso: string) => Date.parse(iso + "T00:00:00Z") / 86400000;
const dayText = (n: number) => new Date(n * 86400000).toISOString().slice(0, 10);
const rangeText = (p: Period) => `${p.from} — ${p.to}`;
const typeLabel = (type: string) => Object.hasOwn(documentLabel, type) ? documentLabel[type as keyof typeof documentLabel] : type;

function gaps(need: Period, periods: Period[]): Period[] {
  let cursor = day(need.from);
  const end = day(need.to);
  const absent: Period[] = [];
  for (const p of [...periods].sort((a, b) => a.from.localeCompare(b.from))) {
    if (day(p.to) < cursor || day(p.from) > end) continue;
    if (day(p.from) > cursor) absent.push({ from: dayText(cursor), to: dayText(day(p.from) - 1) });
    cursor = Math.max(cursor, day(p.to) + 1);
    if (cursor > end) break;
  }
  if (cursor <= end) absent.push({ from: dayText(cursor), to: need.to });
  return absent;
}

function isEarlierVersion(entry: Entry, entries: Entry[]) {
  const { doc, facts } = entry;
  if ((doc.document_type === "BANK_STATEMENT" && !entry.saved) || entry.manualCheck || !doc.requirement_id || !doc.uploaded_at || !facts?.period) return false;
  const period = facts.period.value;
  return entries.some(other =>
    !other.manualCheck && other.doc.id !== doc.id && other.doc.requirement_id === doc.requirement_id &&
    other.doc.document_type === doc.document_type && other.doc.uploaded_at &&
    Date.parse(other.doc.uploaded_at) > Date.parse(doc.uploaded_at!) &&
    other.facts?.period?.value.from === period.from && other.facts.period.value.to === period.to &&
    (doc.document_type !== "BANK_STATEMENT" || (!!facts.account && other.facts.account?.value === facts.account.value)));
}

function compareStatements(entries: Entry[], historical: ReadonlySet<string>, replaced: ReadonlySet<string>, clarify: (current: Entry, message: string) => void): Finding[] {
  const groups = new Map<string, Entry[]>();
  const findings: Finding[] = [];
  const statements = entries.filter(e => e.doc.document_type === "BANK_STATEMENT");
  let comparable = 0;
  for (const entry of statements) {
    const f = entry.facts;
    if (!f?.account || !f.period || !f.currency || entry.manualCheck || entry.invalidOwner || entry.doc.document_type !== "BANK_STATEMENT") continue;
    if (f.type && f.type.value !== "BANK_STATEMENT") continue;
    // Cross-file figures require compatible ownership and successfully checked totals.
    if (!entry.saved || !f.opening || !f.closing || !f.credits || !f.debits || entry.saved.checks.some(c => c.status === "issue" && c.code !== "period") || !entry.saved.checks.some(c => c.code === "totals" && c.status === "passed") ||
        !entry.saved.checks.some(c => c.code === "owner" && c.status === "passed")) continue;
    comparable++;
    const key = JSON.stringify([f.account.value, f.currency.value, f.inn?.value, entry.saved?.profile_version]);
    const group = groups.get(key) ?? [];
    group.push(entry);
    groups.set(key, group);
  }
  if (statements.length > 1 && (comparable !== statements.length || groups.size > 1)) {
    findings.push({ kind: "limitation", documentIds: statements.map(e => e.doc.id), message: "Сравнение возможно только для совместимых выписок. Сверьте владельца, счёт, валюту и наличие всех четырёх сумм в диапазоне точного сравнения." });
  }
  for (const group of groups.values()) {
    group.sort((a, b) => a.facts!.period!.value.from.localeCompare(b.facts!.period!.value.from)
      || a.facts!.period!.value.to.localeCompare(b.facts!.period!.value.to)
      || (a.doc.uploaded_at ?? "").localeCompare(b.doc.uploaded_at ?? ""));
    for (let i = 1; i < group.length; i++) {
      const prev = group[i - 1], curr = group[i];
      if (prev.doc.sha256 && prev.doc.sha256 === curr.doc.sha256) continue;
      const a = prev.facts!, b = curr.facts!, before = a.period!.value, after = b.period!.value;
      const sources = [prev.doc.id, curr.doc.id];
      const currency = a.currency!.value;
      if (before.from === after.from && before.to === after.to) {
        for (const [label, av, bv] of [["Поступления", a.credits, b.credits], ["Списания", a.debits, b.debits], ["Конечный остаток", a.closing, b.closing]] as const) {
          if (!av || !bv || av.value === bv.value) continue;
          findings.push({ kind: "comparison", documentIds: sources, message: `${label} по одному счёту за один период (${rangeText(after)}) различаются: ${formatAmount(av.value, currency)} в «${prev.doc.file_name}» (${av.at}) и ${formatAmount(bv.value, currency)} в «${curr.doc.file_name}» (${bv.at}). Проверьте версии выписки.` });
          if (prev.saved && curr.saved && !replaced.has(prev.doc.id) && !replaced.has(curr.doc.id)) {
            clarify(curr, `Уточните актуальную версию выписки по счёту …${b.account!.value.slice(-4)} за ${rangeText(after)}. ${label}: ${formatAmount(av.value, currency)} в «${prev.doc.file_name}» (${av.at}), ${formatAmount(bv.value, currency)} в «${curr.doc.file_name}» (${bv.at}).`);
          }
        }
      }
    }
    const current = group.filter(e => !historical.has(e.doc.id));
    for (let i = 1; i < current.length; i++) {
      const prev = current[i - 1], curr = current[i];
      const a = prev.facts!, b = curr.facts!, before = a.period!.value, after = b.period!.value;
      if ((before.from !== after.from || before.to !== after.to) && before.to >= after.from) {
        findings.push({ kind: "limitation", documentIds: [prev.doc.id, curr.doc.id], message: "Периоды выписок пересекаются. Сравнение оборотов требует совпадающих или непересекающихся периодов." });
      }
      if (before.to < after.from) {
        const sources = [prev.doc.id, curr.doc.id];
        const currency = a.currency!.value;
        if (day(after.from) > day(before.to) + 1) {
          findings.push({ kind: "limitation", documentIds: sources, message: "Между выписками не покрыт период " + dayText(day(before.to) + 1) + " — " + dayText(day(after.from) - 1) + ". Непрерывность остатков проверить нельзя." });
        }
        if (a.credits && b.credits) {
          findings.push({ kind: "comparison", documentIds: sources, message: `Поступления по счёту …${b.account!.value.slice(-4)} за ${rangeText(before)} — ${formatAmount(a.credits.value, currency)} («${prev.doc.file_name}», ${a.credits.at}), за ${rangeText(after)} — ${formatAmount(b.credits.value, currency)} («${curr.doc.file_name}», ${b.credits.at}).` });
        }
        if (day(after.from) === day(before.to) + 1 && a.closing && b.opening && a.closing.value !== b.opening.value) {
          findings.push({ kind: "comparison", documentIds: sources, message: `Остатки по одному счёту на стыке последовательных выписок различаются: ${formatAmount(a.closing.value, currency)} на ${before.to} («${prev.doc.file_name}», ${a.closing.at}) и ${formatAmount(b.opening.value, currency)} на ${after.from} («${curr.doc.file_name}», ${b.opening.at}). Уточните расхождение при проверке оригиналов.` });
          clarify(curr, `Уточните расхождение по счёту …${b.account!.value.slice(-4)}: в «${prev.doc.file_name}» остаток на ${before.to} — ${formatAmount(a.closing.value, currency)}, в «${curr.doc.file_name}» остаток на начало ${after.from} — ${formatAmount(b.opening.value, currency)}.`);
        }
      }
    }
  }
  return findings;
}

export async function reviewDocuments(inputs: readonly ReviewInput[], context: DocumentReviewContext, signal?: AbortSignal): Promise<DocumentReview> {
  const result: DocumentReview = { documents: [], findings: [], suggestedRequest: "", requirementIds: [], documentTypes: [] };
  const requests = new Set<string>(), ids = new Set<string>(), types = new Set<string>();
  const entries: Entry[] = [];
  const requirements = (context.requirements ?? []).filter(r => r.kind === "DOCUMENT");
  const addRequest = (message: string, req: Requirement | undefined, type?: string) => {
    requests.add(message);
    if (req) ids.add(req.id);
    if (type) types.add(type);
  };
  const visited = new Set<string>();
  for (const input of inputs) {
    signal?.throwIfAborted();
    const doc = input.document;
    if (visited.has(doc.id)) continue;
    visited.add(doc.id);
    const entry: Entry = { doc, invalidOwner: false, manualCheck: false };
    entries.push(entry);
    if (input.analysis) {
      entry.saved = input.analysis;
      entry.facts = savedFacts(input.analysis);
      entry.invalidOwner = input.analysis.checks.some(c => c.code === "owner" && c.status === "issue");
      continue;
    }
    const blob = input.blob ?? await input.load?.(signal);
    signal?.throwIfAborted();
    try {
      if (!blob) throw new Error("Оригинал недоступен для чтения. Повторите проверку после загрузки файла.");
      const extraction = await extractDocumentText(doc.file_name, blob, signal);
      signal?.throwIfAborted();
      entry.manualCheck = extraction.requiresManualVerification === true;
      entry.facts = readFacts(extraction, doc.document_type);
      if (doc.document_type === "BANK_STATEMENT") entry.facts.limits.push("Поля прочитаны в браузере. Для формальной сверки владельца счёта, операций и итогов требуется проверка оригинала.");
    } catch (error) {
      signal?.throwIfAborted();
      entry.readError = error instanceof Error ? error.message : "Требуется ручной просмотр оригинала.";
    }
  }
  const earlierVersions = new Set(entries.filter(e => isEarlierVersion(e, entries)).map(e => e.doc.id));
  for (const entry of entries) {
    const { doc, facts: f } = entry;
    if (!f) {
      result.documents.push({ id: doc.id, name: doc.file_name, status: "unreadable", details: [entry.readError!] });
      continue;
    }
    const req = requirements.find(r => r.id === doc.requirement_id || r.document_ids?.includes(doc.id) || r.excluded_document_ids?.includes(doc.id));
    const prior = !!req?.excluded_document_ids?.includes(doc.id) || earlierVersions.has(doc.id);
    const issue = (text: string, request: string) => {
      if (entry.manualCheck) {
        result.findings.push({ kind: "limitation", message: `Возможное расхождение в «${doc.file_name}» по распознанному тексту: ${text} Сверьте с оригиналом.`, documentIds: [doc.id], requirementId: req?.id });
        return;
      }
      result.findings.push({ kind: prior ? "comparison" : "issue", message: `${prior ? "Предыдущая версия " : ""}«${doc.file_name}»: ${text}`, documentIds: [doc.id], requirementId: req?.id });
      if (!prior) addRequest(request, req, doc.document_type);
    };
    for (const msg of f.issues) {
      if (!entry.saved && doc.document_type === "BANK_STATEMENT") {
        result.findings.push({ kind: "limitation", documentIds: [doc.id], message: `В прочитанных полях «${doc.file_name}»: ${msg} Сверьте строки оригинала.` });
      } else issue(msg, `Уточните расхождение в документе «${doc.file_name}»: ${msg}`);
    }
    if (f.type && f.type.value !== doc.document_type) issue(`в содержимом указан тип «${typeLabel(f.type.value)}» (${f.type.at}), при загрузке выбран «${typeLabel(doc.document_type)}».`, `Уточните тип документа «${doc.file_name}» или приложите файл для нужного требования.`);
    if (!entry.saved && payerDocuments.has(doc.document_type)) {
      if (context.inn && f.inn && f.inn.value !== context.inn) {
        entry.invalidOwner = true;
        issue(`В прочитанном поле указан ИНН ${f.inn.value} (${f.inn.at}), в заявке — ${context.inn}.`, `Проверьте ИНН в заявке и владельца файла «${doc.file_name}». При необходимости приложите документ компании из заявки.`);
      } else if (!entry.manualCheck && context.companyName && f.owner && companyKey(f.owner.value) !== companyKey(context.companyName)) {
        result.findings.push({ kind: "comparison", documentIds: [doc.id], message: `В «${doc.file_name}» владелец указан как «${f.owner.value}» (${f.owner.at}), в заявке — «${context.companyName}». Сверьте наименования и реквизиты.` });
      }
    }
    const p = f.period?.value;
    if (!entry.saved && p && doc.coverage_period && (p.from !== doc.coverage_period.from || p.to !== doc.coverage_period.to)) {
      issue(`в тексте указан период ${rangeText(p)} (${f.period!.at}), в карточке файла — ${rangeText(doc.coverage_period)}.`, `Уточните, за какой период представлен «${doc.file_name}», и проверьте даты в карточке.`);
    }
    if (f.amount && f.currency?.value === "RUB" && context.amountKopecks != null && f.amount.value !== context.amountKopecks) {
      issue(`запрошенная сумма в файле — ${formatAmount(f.amount.value, "RUB")} (${f.amount.at}), в заявке — ${formatAmount(context.amountKopecks, "RUB")}.`, `Уточните сумму кредита в заявке и в документе «${doc.file_name}».`);
    }
    if (f.term && context.termMonths != null && f.term.value !== context.termMonths) {
      issue(`срок в файле — ${f.term.value} мес. (${f.term.at}), в заявке — ${context.termMonths} мес.`, `Уточните срок кредита в заявке и в документе «${doc.file_name}».`);
    }
    const purpose = f.purpose?.value.match(/\b(WORKING_CAPITAL|EQUIPMENT|EXPANSION|OTHER)\b/u)?.[1];
    if (purpose && context.purpose && purpose !== context.purpose) {
      issue(`цель в файле (${f.purpose!.at}) отличается от выбранной цели заявки.`, `Уточните цель кредита в заявке и в документе «${doc.file_name}».`);
    }
    const basis = f.type?.value === "MANAGEMENT_REPORT" ? "MANAGEMENT" : f.type?.value === "ACCOUNTING_REPORT" ? "ACCOUNTING" : undefined;
    if (!entry.invalidOwner && basis && context.financialBasis === basis && p && p.from === context.financialPeriod?.from && p.to === context.financialPeriod.to && f.currency?.value === "RUB") {
      for (const [label, fact, stated] of [["Выручка", f.revenue, context.revenueKopecks], ["Прибыль", f.profit, context.profitKopecks]] as const) {
        if (fact && stated != null && fact.value !== stated) {
          issue(`${label} за ${rangeText(p)} в отчёте — ${formatAmount(fact.value, "RUB")} (${fact.at}), в заявке — ${formatAmount(stated, "RUB")}.`, `Проверьте показатель «${label}» за ${rangeText(p)} в заявке и в документе «${doc.file_name}».`);
        }
      }
    }
    const partial = f.limits.length || entry.manualCheck || (entry.saved && entry.saved.state !== "ready");
    const origin = entry.saved ? analysisLabels[entry.saved.state] + " · " + entry.saved.profile_version : "Прочитано в браузере по вашему запросу.";
    if (entry.saved && entry.saved.state === "failed") f.limits.push(failureReason(entry.saved.error_code));
    result.documents.push({ id: doc.id, name: doc.file_name, status: partial ? "partial" : "parsed", analysisState: entry.saved?.state, details: [origin, ...f.details, ...f.limits] });
  }

  const replaced = new Set(requirements.flatMap(r => r.excluded_document_ids ?? []));
  const historical = new Set([...earlierVersions, ...replaced]);
  result.findings.push(...compareStatements(entries, historical, replaced, (current, message) => {
    const req = requirements.find(r => r.id === current.doc.requirement_id || r.document_ids?.includes(current.doc.id));
    addRequest(message, req, current.doc.document_type);
  }));
  for (const req of requirements) {
    if (req.required_at === "ON_REQUEST" && !context.activeRequirementIds?.includes(req.id)) continue;
    const current = entries.filter(e => !req.excluded_document_ids?.includes(e.doc.id) && !earlierVersions.has(e.doc.id));
    const attached = current.filter(({ doc }) => doc.requirement_id === req.id || req.document_ids?.includes(doc.id));
    if (!attached.length && req.status === "MISSING") {
      // An unlinked, previously uploaded document may satisfy this request after checking it.
      const possible = current.filter(({ doc }) => !doc.requirement_id && req.accepted_document_types?.includes(doc.document_type));
      if (possible.length || req.document_ids?.some(id => !req.excluded_document_ids?.includes(id))) {
        result.findings.push({ kind: "limitation", message: `Для требования «${req.label}» проверьте привязку ранее загруженного файла.`, documentIds: possible.map(e => e.doc.id), requirementId: req.id });
      } else {
        const period = req.period ? ` за ${rangeText(req.period)}` : "";
        result.findings.push({ kind: "issue", message: `По требованию «${req.label}»${period} документ отсутствует.`, documentIds: [], requirementId: req.id });
        addRequest(`Предоставьте документ по требованию «${req.label}»${period}.`, req, req.accepted_document_types?.[0]);
      }
      continue;
    }
    if (!req.period || !attached.length) continue;
    if (attached.some(e => e.manualCheck || !e.facts?.period || e.facts.limits.length || e.invalidOwner || (e.facts.type && e.facts.type.value !== e.doc.document_type))) {
      result.findings.push({ kind: "limitation", message: `Покрытие периода требования «${req.label}» требует просмотра оригиналов.`, documentIds: attached.map(e => e.doc.id), requirementId: req.id });
      continue;
    }
    if (attached.length > 1 && attached.some(e => e.doc.document_type === "BANK_STATEMENT") &&
        (!attached[0].facts!.account || new Set(attached.map(e => e.facts!.account?.value)).size !== 1)) {
      result.findings.push({ kind: "limitation", message: `По требованию «${req.label}» периоды выписок нужно сверить отдельно по каждому счёту.`, documentIds: attached.map(e => e.doc.id), requirementId: req.id });
      continue;
    }
    const missing = gaps(req.period, attached.map(e => e.facts!.period!.value));
    if (missing.length) {
      const dates = missing.map(rangeText).join(", ");
      result.findings.push({ kind: "issue", message: `В документах по требованию «${req.label}» отсутствует период ${dates}.`, documentIds: attached.map(e => e.doc.id), requirementId: req.id });
      addRequest(`Предоставьте документ по требованию «${req.label}» за недостающий период ${dates}.`, req, attached[0].doc.document_type);
    }
  }
  result.suggestedRequest = [...requests].join("\n");
  result.requirementIds = [...ids];
  result.documentTypes = [...types];
  return result;
}
