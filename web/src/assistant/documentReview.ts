import { failureReason, needsReviewOriginal, savedFacts, type SavedAnalysis } from "./savedAnalysis.ts";
import { formatAmount, parseDocumentMoney, readFacts, statementBalance } from "./documentFacts.ts";
import type { DocumentFacts, Period } from "./documentFacts.ts";
import { extractDocumentText } from "./documentText.ts";
import { compactModelReport, reviewSources } from "./documentEvidence.ts";
export { reviewSources } from "./documentEvidence.ts";
import { documentLabel } from "../lib/labels.ts";
import { INFO_REQUEST_MESSAGE_MAX, isBoundedText } from "../lib/applicationValidation.ts";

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
  selectedFilesOnly?: boolean;
}
export type ReviewSource = { documentId: string; line: number };
export interface ReviewCheck {
  kind: "balance" | "owner" | "payments";
  state: "passed" | "issue" | "unverified";
  text: string;
  shortText?: string;
  sources: ReviewSource[];
}
type Finding = { kind: "issue" | "comparison" | "limitation"; message: string; documentIds: string[]; requirementId?: string; action?: string; sources?: ReviewSource[] };
export type MoneyField = "amount" | "credits" | "debits" | "opening" | "closing" | "revenue" | "profit";
type DocumentMoney = { field: MoneyField; label: string; formatted: string; at: string; sources: ReviewSource[]; manual: boolean };
const moneyLabels: Record<MoneyField, string> = {
  amount: "Сумма кредита", credits: "Поступления", debits: "Списания", opening: "Входящий остаток", closing: "Конечный остаток",
  revenue: "Выручка", profit: "Прибыль",
};
export interface DocumentReview {
  documents: { id: string; name: string; status: "parsed" | "partial" | "unreadable"; recognizedScan?: boolean; analysisState?: SavedAnalysis["state"]; period?: { value: Period; at: string; sources: ReviewSource[]; manual: boolean }; money?: DocumentMoney[]; details: string[]; checks: ReviewCheck[] }[];
  findings: Finding[];
  suggestedRequest: string;
  requestSources: ReviewSource[];
  requestSummarized: boolean;
  requirementIds: string[];
  documentTypes: string[];
}
interface Entry {
  doc: ReviewDocument;
  requirement?: Requirement;
  facts?: DocumentFacts;
  invalidOwner: boolean;
  manualCheck: boolean;
  readError?: string;
  saved?: SavedAnalysis;
  textReport?: SavedAnalysis;
}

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

function statementChecks(entry: Entry, facts: DocumentFacts, inn?: string): ReviewCheck[] {
  const { doc, saved, manualCheck } = entry;
  if (doc.document_type !== "BANK_STATEMENT" || (facts.type && facts.type.value !== doc.document_type)) return [];
  if (saved && !["ready", "partial", "needs_review"].includes(saved.state)) return [];
  const lineAddressable = entry.textReport?.extracted_text || compactModelReport(entry.textReport) || saved?.extracted_text || /\.(?:txt|csv)$/iu.test(doc.file_name);
  const sources = (...locations: (string | undefined)[]) => lineAddressable ? reviewSources(doc.id, ...locations) : [];
  type Check = SavedAnalysis["checks"][number];
  const fromReport = (kind: ReviewCheck["kind"], check: Check): ReviewCheck => ({
    kind,
    state: manualCheck || check.status === "unknown" ? "unverified" : check.status,
    text: manualCheck ? "Сверьте распознанные данные с оригиналом выписки." : check.message,
    sources: sources(check.source),
  });
  const balance = statementBalance(facts);
  const reportedBalance = saved?.checks.find(check => check.code === "balance");
  let balanceCheck: ReviewCheck;
  if (balance && !(balance.matches && reportedBalance?.status === "issue")) {
    const { opening, credits, debits, closing, matches } = balance;
    const formula = `${formatAmount(opening.value)} + ${formatAmount(credits.value)} − ${formatAmount(debits.value)} ${matches ? "=" : "≠"} ${formatAmount(closing.value, facts.currency?.value)}`;
    const conclusion = manualCheck ? "Сверьте распознанные суммы с оригиналом." :
      matches ? "Остаток сходится." : "В прочитанных итогах расходится остаток.";
    balanceCheck = { kind: "balance", state: manualCheck ? "unverified" : matches ? "passed" : "issue",
      shortText: !manualCheck && matches ? `Остаток сходится — ${formatAmount(closing.value, facts.currency?.value)}.` : undefined,
      text: `${conclusion} ${formula}.`, sources: sources(opening.at, credits.at, debits.at, closing.at) };
  } else if (reportedBalance) {
    balanceCheck = fromReport("balance", reportedBalance);
  } else {
    balanceCheck = { kind: "balance", state: "unverified", text: "Для сверки нужны оба остатка, поступления и списания за период.", sources: [] };
  }

  const reportedOwner = saved?.checks.find(check => check.code === "owner");
  let owner: ReviewCheck;
  if (reportedOwner) {
    owner = fromReport("owner", reportedOwner);
  } else if (!manualCheck && !saved && inn && facts.inn) {
    const matches = inn === facts.inn.value;
    owner = { kind: "owner", state: matches ? "passed" : "issue", text: matches ?
      "ИНН владельца в выписке совпадает с ИНН в заявке." : "ИНН владельца в выписке отличается от ИНН в заявке.", sources: sources(facts.inn.at) };
  } else {
    owner = { kind: "owner", state: "unverified",
      text: manualCheck ? "Сверьте ИНН владельца по оригиналу выписки." : !facts.inn ?
        "В прочитанных реквизитах нет ИНН владельца. Сверьте его с заявкой по оригиналу выписки." :
        "Для подтверждения владельца сверьте его ИНН с заявкой.", sources: sources(facts.inn?.at ?? facts.owner?.at) };
  }

  const reportedPayments = saved?.checks.find(check => check.code === "operations" && check.status !== "passed") ??
    saved?.checks.find(check => check.code === "totals");
  const payments: ReviewCheck = reportedPayments ? fromReport("payments", reportedPayments) : {
    kind: "payments", state: "unverified", text: "Отдельные платежи с оборотами выписки пока не сверены.", sources: [],
  };
  if (payments.state === "passed" && reportedPayments?.code === "totals") {
    const count = saved?.payment_evidence?.count;
    if (count != null && Number.isSafeInteger(count) && count >= 0) {
      const operation = new Intl.PluralRules("ru-RU").select(count) === "one" ? "операции" : "операциям";
      payments.text = count === 0 ? "За период нет операций. Поступления и списания равны нулю." :
        `Суммы по ${count.toLocaleString("ru-RU")} ${operation} совпадают с оборотами выписки.`;
    }
    payments.sources = sources(facts.credits?.at, facts.debits?.at, reportedPayments.source);
  }
  return [balanceCheck, owner, payments];
}

function passingCheck(entry: Entry, code: string) {
  // The 1C parser confirms complete, unique payment orders before it can pass totals.
  if (code === "operations" && entry.saved?.format === "1CClientBankExchange-1.03-UTF8") code = "totals";
  return entry.saved?.checks.find(check => check.code === code && check.status === "passed");
}

function sameDocumentRequirement(old: Entry, next: Entry, allowUnlinked = false) {
  const requirement = old.doc.requirement_id ?? old.requirement?.id;
  return !!((requirement || allowUnlinked) && requirement === (next.doc.requirement_id ?? next.requirement?.id) &&
    old.doc.document_type === next.doc.document_type && old.doc.uploaded_at && next.doc.uploaded_at &&
    Date.parse(next.doc.uploaded_at) > Date.parse(old.doc.uploaded_at));
}

function checksNewerVersion(old: Entry, next: Entry, inn: string | undefined, code?: string) {
  const a = old.facts, b = next.facts;
  if (old.doc.document_type !== "BANK_STATEMENT" || !sameDocumentRequirement(old, next, true) || !a?.period || !b?.period ||
      !old.saved || !next.saved || !["ready", "partial", "needs_review"].includes(next.saved.state)) return false;
  if (!a.account || a.account.value !== b.account?.value || !a.currency || a.currency.value !== b.currency?.value ||
      next.manualCheck || !b.inn || !passingCheck(next, "owner") || (inn && b.inn.value !== inn) ||
      (code !== "owner" && a.inn && a.inn.value !== b.inn.value)) return false;
  if (code ? !passingCheck(next, code) : next.saved.state !== "ready") return false;
  if (code === "period" && old.doc.coverage_period) {
    const need = old.doc.coverage_period;
    return b.period.value.from <= need.from && b.period.value.to >= need.to;
  }
  return a.period.value.from === b.period.value.from && a.period.value.to === b.period.value.to;
}

const statementCorrections: Record<string, string> = {
  totals: "Сверьте суммы платёжных операций с оборотами и приложите исправленную банковскую выписку.",
  balance: "Проверьте начальный остаток, поступления, списания и конечный остаток. Приложите согласованную выписку.",
  owner: "Проверьте ИНН владельца счёта и приложите выписку на компанию из заявки.",
  operations: "Проверьте номера, даты и суммы операций. Приложите выгрузку банка со всеми платежами за период.",
  currency: "Проверьте валюту в реквизитах счёта и выгрузите выписку с верной валютой.",
  header: "Сверьте счёт и даты в заголовке и разделе счёта. Приложите согласованную выгрузку.",
};

function statementCorrection(code: string, doc: ReviewDocument) {
  if (code === "period" && doc.coverage_period) return `Выгрузите выписку за весь период ${rangeText(doc.coverage_period)}.`;
  return statementCorrections[code] ?? "Сверьте отмеченные реквизиты с оригиналом и приложите исправленную выписку из банка.";
}

type PaymentRow = NonNullable<SavedAnalysis["payment_evidence"]>["rows"][number];

const paymentFingerprint = (row: PaymentRow) => row.fingerprint;
const sharedPaymentKey = (row: PaymentRow) => JSON.stringify([row.number, row.date, row.direction, row.amount]);
const sharedPaymentProfiles = new Set(["1CClientBankExchange-1.03-UTF8", "bank-statement-table-v1"]);

function hasDistinctSharedKeys(rows: PaymentRow[]) {
  return rows.every(row => /^\d+$/u.test(row.number) && /^\d{4}-\d{2}-\d{2}$/u.test(row.date) &&
    /^(?:credit|debit)$/u.test(row.direction) && /^\d+\.\d{2}$/u.test(row.amount)) &&
    new Set(rows.map(sharedPaymentKey)).size === rows.length;
}

function unmatchedPayments(rows: PaymentRow[], other: PaymentRow[], key: (row: PaymentRow) => string) {
  const counts = new Map<string, number>();
  for (const row of other) counts.set(key(row), (counts.get(key(row)) ?? 0) + 1);
  return rows.filter(row => {
    const id = key(row);
    const matches = counts.get(id) ?? 0;
    if (!matches) return true;
    counts.set(id, matches - 1);
    return false;
  });
}

function paymentMovement(row: PaymentRow) {
  const amount = parseDocumentMoney(row.amount);
  const displayAmount = amount === undefined ? row.amount.replace(".", ",") + " ₽" : formatAmount(amount, "RUB");
  return `${row.direction === "credit" ? "поступление" : "списание"} на ${displayAmount}`;
}

function describePayment(row: PaymentRow, other?: PaymentRow) {
  return [
    `№${row.number}` + (row.date === other?.date ? "" : ` от ${row.date}`),
    (row.amount !== other?.amount || row.direction !== other?.direction) && paymentMovement(row),
    row.counterparty !== other?.counterparty && row.counterparty,
    row.account_suffix !== other?.account_suffix && row.account_suffix && `счёт …${row.account_suffix}`,
    row.purpose !== other?.purpose && row.purpose && `назначение «${row.purpose}»`,
  ].filter(Boolean).join(", ");
}

function changedSharedDetails(before: PaymentRow[], after: PaymentRow[], prev: ReviewDocument, curr: ReviewDocument) {
  const nextRows = new Map(after.map(row => [sharedPaymentKey(row), row]));
  const details: string[] = [], questions: string[] = [], sources: ReviewSource[] = [];
  for (const old of before) {
    const next = nextRows.get(sharedPaymentKey(old));
    if (!next) continue;
    const labels: string[] = [], values: string[] = [];
    for (const [key, label] of [["counterparty", "наименование контрагента"], ["purpose", "назначение платежа"],
      ["account_suffix", "последние четыре цифры счёта контрагента"]] as const) {
      const a = old[key]?.trim().normalize("NFC"), b = next[key]?.trim().normalize("NFC");
      if (!a || !b || a === b) continue;
      const complete = key === "account_suffix" ? /^\d{4}$/u.test(a) && /^\d{4}$/u.test(b) :
        !/(?:…|\.\.\.)$/u.test(a) && !/(?:…|\.\.\.)$/u.test(b);
      if (!complete) continue;
      labels.push(label);
      values.push(`${label} — «${a}» и «${b}»`);
    }
    if (!labels.length) continue;
    const payment = `№${old.number} от ${old.date}`;
    details.push(`У платежа ${payment} в «${prev.file_name}» (строка ${old.line}) и «${curr.file_name}» (строка ${next.line}) различаются реквизиты: ${values.join(", ")}.`);
    questions.push(`По операции ${payment} сверьте с оригиналом банка ${labels.join(", ")}.`);
    sources.push({ documentId: prev.id, line: old.line }, { documentId: curr.id, line: next.line });
  }
  if (!details.length) return;
  return { detail: details.slice(0, 2).join(" ") + (details.length > 2 ? ` Ещё платежей с расхождениями: ${details.length - 2}.` : ""),
    question: questions.slice(0, 2).join(" ") + (details.length > 2 ? " Сверьте также реквизиты остальных отмеченных платежей." : ""), sources };
}

function comparePayments(prev: Entry, curr: Entry) {
  const before = prev.saved?.payment_evidence, after = curr.saved?.payment_evidence;
  if (!before || !after) return { limitation: "В сохранённом отчёте отсутствуют сведения для сверки отдельных платежей. Сверьте операции с оригиналами." };
  const crossProfile = prev.saved?.format !== curr.saved?.format;
  const limitation = crossProfile ? "Форматы содержат разные наборы реквизитов платежей. Общие поля позволяют сверить номер, дату, направление и сумму. Полные реквизиты сверьте с оригиналами." : undefined;
  if (crossProfile && (!sharedPaymentProfiles.has(prev.saved?.format ?? "") || !sharedPaymentProfiles.has(curr.saved?.format ?? "") ||
      !before.complete || !after.complete || !hasDistinctSharedKeys(before.rows) || !hasDistinctSharedKeys(after.rows))) return { limitation };
  if (!crossProfile && before.digest === after.digest) return {};
  if (!before.complete || !after.complete) {
    return { detail: `Состав платежей различается. В «${prev.doc.file_name}» операций — ${before.count}, в «${curr.doc.file_name}» — ${after.count}. Для построчной сверки большого реестра откройте оригиналы.`,
      question: "Подтвердите состав платежей по оригиналам банковских выписок.", sources: [] };
  }
  const key = crossProfile ? sharedPaymentKey : paymentFingerprint;
  const changed = crossProfile ? changedSharedDetails(before.rows, after.rows, prev.doc, curr.doc) : undefined;
  const removed = unmatchedPayments(before.rows, after.rows, key), added = unmatchedPayments(after.rows, before.rows, key);
  const sides = [{ doc: prev.doc, rows: removed }, { doc: curr.doc, rows: added }].filter(s => s.rows.length);
  if (!sides.length) return { limitation, ...changed };
  const singlePair = removed.length === 1 && added.length === 1;
  function versionName(doc: ReviewDocument) {
    if (prev.doc.file_name !== curr.doc.file_name) return `«${doc.file_name}»`;
    const ordered = Date.parse(prev.doc.uploaded_at ?? "") < Date.parse(curr.doc.uploaded_at ?? "");
    const label = ordered ? (doc === prev.doc ? "предыдущей версии" : "новой версии") : (doc === prev.doc ? "первой копии" : "второй копии");
    return `${label} «${doc.file_name}»`;
  }
  let detail = sides.map(({ doc, rows }) => {
    const other = singlePair ? (doc === prev.doc ? added[0] : removed[0]) : undefined;
    const sample = rows.slice(0, 2).map(row => describePayment(row, other)).join(". ");
    return `В ${versionName(doc)} — ${sample}${rows.length > 2 ? ` (ещё ${rows.length - 2})` : ""}.`;
  }).join(" ");
  const refs = sides.map(({ doc, rows }) => `№${rows[0].number} от ${rows[0].date} в ${versionName(doc)} (строка ${rows[0].line})`);
  let question = `Проверьте состав платежей в этих выписках, в том числе ${refs.join(" и ")}.`;
  let nextStep: string | undefined;
  let questionKey: string | undefined;
  if (singlePair) {
    // One unmatched row on each side is evidence of different entries, not proof of their identity.
    const sharedFields = [["number", "номер"], ["date", "дату"], ["direction", "направление"], ["amount", "сумму"]] as const;
    const extraFields = [["counterparty", "контрагента"], ["account_suffix", "счёт контрагента"], ["purpose", "назначение"]] as const;
    const fields = crossProfile ? sharedFields : [...sharedFields, ...extraFields];
    const labels = fields.filter(([field]) => removed[0][field] !== added[0][field]).map(([, label]) => label);
    const sameDate = removed[0].date === added[0].date;
    if (removed[0].amount === added[0].amount && removed[0].direction === added[0].direction) {
      detail = `В обеих версиях есть ${paymentMovement(removed[0])}${sameDate ? " от " + removed[0].date : ""}. ${detail}`;
    } else if (sameDate) {
      detail = `Обе операции датированы ${removed[0].date}. ${detail}`;
    }
    // Group the same visible change in multiple versions, retaining every original line as evidence.
    if (sharedPaymentKey(removed[0]) !== sharedPaymentKey(added[0])) {
      questionKey = JSON.stringify([removed[0], added[0]].map(row =>
        JSON.stringify([sharedPaymentKey(row), row.counterparty, row.account_suffix, row.purpose])).sort());
    }
    const attributes = labels.length ? new Intl.ListFormat("ru").format(labels) : "полные реквизиты";
    const identifiers = removed[0].number === added[0].number ? `платежу №${removed[0].number}` : `платежам №${removed[0].number} и №${added[0].number}`;
    nextStep = `По ${identifiers} сверьте с оригиналом банка ${attributes}. Подтвердите, какая выписка актуальна.`;
    question = `Сверьте платежи ${refs.join(" и ")}. Подтвердите ${attributes} по оригиналу банка.`;
  }
  const sources = sides.flatMap(({ doc, rows }) => rows.map(row => ({ documentId: doc.id, line: row.line })));
  return { detail: `Состав платежей различается. ${detail}` + (changed ? " " + changed.detail : ""),
    question: changed ? question + " " + changed.question : question, nextStep: changed ? undefined : nextStep, questionKey: changed ? undefined : questionKey, limitation,
    sources: [...sources, ...(changed?.sources ?? [])] };
}

function confirmsStatement(old: Entry, response: Entry) {
  const oldLedger = old.saved?.payment_evidence, newLedger = response.saved?.payment_evidence;
  return !!oldLedger && !!newLedger && old.saved?.format === response.saved?.format &&
    oldLedger.digest === newLedger.digest && checksNewerVersion(old, response, undefined) &&
    (["opening", "closing", "credits", "debits"] as const).every(key =>
      old.facts?.[key]?.value !== undefined && old.facts[key]!.value === response.facts?.[key]?.value);
}

type RevisionDifference = { finding: Finding; introduction: string; question: string; questionKey: string };

function compareRevisions(prev: Entry, curr: Entry, includeTotals: boolean): { difference?: RevisionDifference; limitation?: Finding } {
  const a = prev.facts!, b = curr.facts!, currency = b.currency!.value;
  const documentIds = [prev.doc.id, curr.doc.id];
  const payments = comparePayments(prev, curr);
  const limitation: Finding | undefined = payments.limitation
    ? { kind: "limitation", documentIds, message: `«${prev.doc.file_name}», «${curr.doc.file_name}». ${payments.limitation}` }
    : undefined;
  const totals = [];
  for (const [label, left, right] of [["Начальный остаток", a.opening, b.opening], ["Поступления", a.credits, b.credits],
    ["Списания", a.debits, b.debits], ["Конечный остаток", a.closing, b.closing]] as const) {
    if (!includeTotals || !left || !right || left.value === right.value) continue;
    totals.push({ detail: `${label} — ${formatAmount(left.value, currency)} в «${prev.doc.file_name}» (${left.at}), ${formatAmount(right.value, currency)} в «${curr.doc.file_name}» (${right.at}).`,
      sources: [...reviewSources(prev.doc.id, left.at), ...reviewSources(curr.doc.id, right.at)] });
  }
  if (!payments.detail && !totals.length) return { limitation };
  const scope = `по счёту …${b.account!.value.slice(-4)} за ${rangeText(b.period!.value)}`;
  const introduction = `Уточните актуальную версию выписки ${scope}.`;
  const question = payments.question ?? totals[0].detail;
  const sources = [...(payments.sources ?? []), ...totals.flatMap(change => change.sources)];
  const detail = [...totals.map(change => change.detail), payments.detail].filter(Boolean).join(" ");
  return { limitation, difference: { introduction, question, questionKey: payments.questionKey ?? question, finding: { kind: "comparison", documentIds, sources,
    action: !totals.length && payments.nextStep ? payments.nextStep : `${introduction} ${question}`,
    message: detail } } };
}

// An intervening legacy report or different transaction schema cannot supersede comparable payment evidence.
function* revisionPairs(ordered: Entry[]) {
  const lastPaymentReport = new Map<string, Entry>();
  let previous: Entry | undefined;
  for (const current of ordered) {
    const period = rangeText(current.facts!.period!.value);
    if (previous && rangeText(previous.facts!.period!.value) === period) {
      yield { prev: previous, curr: current, includeTotals: true };
    }
    if (current.saved?.payment_evidence) {
      const key = JSON.stringify([period, current.saved.format]);
      const compatible = lastPaymentReport.get(key);
      if (compatible && compatible !== previous) yield { prev: compatible, curr: current, includeTotals: false };
      lastPaymentReport.set(key, current);
    }
    previous = current;
  }
}

function compareStatements(entries: Entry[], historical: ReadonlySet<string>, clarify: (current: Entry, message: string, sources?: ReviewSource[]) => void): Finding[] {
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
      || (Date.parse(a.doc.uploaded_at ?? "") || 0) - (Date.parse(b.doc.uploaded_at ?? "") || 0));
    // Only a verified response to the same request establishes which of its baseline versions is authoritative.
    const confirmations = group.flatMap(response => {
      const baseline = new Set(response.saved?.reply_to_document_ids);
      if (!baseline.size) return [];
      const matches = group.filter(old => baseline.has(old.doc.id) && confirmsStatement(old, response));
      return matches.length ? [{ response, baseline, matches }] : [];
    });
    // Report each revision pair, but ask for the authoritative version only once per period.
    const open = new Map<string, { entry: Entry; introduction: string; questions: Map<string, string>; sources: ReviewSource[] }>();
    for (const { prev, curr, includeTotals } of revisionPairs(group)) {
      if (prev.doc.sha256 && prev.doc.sha256 === curr.doc.sha256) continue;
      const { difference, limitation } = compareRevisions(prev, curr, includeTotals);
      if (limitation) findings.push(limitation);
      if (!difference) continue;
      const confirmed = confirmations.find(({ response, baseline, matches }) =>
        baseline.has(prev.doc.id) && checksNewerVersion(prev, response, undefined) && (response === curr ||
          (baseline.has(curr.doc.id) && checksNewerVersion(curr, response, undefined) &&
            (matches.includes(prev) || matches.includes(curr)))));
      if (confirmed) {
        findings.push({ ...difference.finding, action: undefined,
          documentIds: [...new Set([...difference.finding.documentIds, confirmed.response.doc.id])],
          message: `${difference.finding.message} Актуальная версия подтверждена ответом «${confirmed.response.doc.file_name}».` });
        continue;
      }
      findings.push(difference.finding);
      const key = rangeText(curr.facts!.period!.value);
      const request = open.get(key) ?? { entry: curr, introduction: difference.introduction, questions: new Map<string, string>(), sources: [] };
      request.entry = curr;
      if (!limitation || !request.questions.has(difference.questionKey)) {
        request.questions.set(difference.questionKey, difference.question);
      }
      request.sources.push(...(difference.finding.sources ?? []));
      open.set(key, request);
    }
    for (const request of open.values()) {
      clarify(request.entry, [request.introduction, ...request.questions.values()].join(" "), request.sources);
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
          findings.push({ kind: "comparison", documentIds: sources, sources: [...reviewSources(prev.doc.id, a.credits.at), ...reviewSources(curr.doc.id, b.credits.at)], message: `Поступления по счёту …${b.account!.value.slice(-4)} за ${rangeText(before)} — ${formatAmount(a.credits.value, currency)} («${prev.doc.file_name}», ${a.credits.at}), за ${rangeText(after)} — ${formatAmount(b.credits.value, currency)} («${curr.doc.file_name}», ${b.credits.at}).` });
        }
        if (day(after.from) === day(before.to) + 1 && a.closing && b.opening && a.closing.value !== b.opening.value) {
          const evidence = [...reviewSources(prev.doc.id, a.closing.at), ...reviewSources(curr.doc.id, b.opening.at)];
          const action = `Уточните расхождение по счёту …${b.account!.value.slice(-4)}: в «${prev.doc.file_name}» остаток на ${before.to} — ${formatAmount(a.closing.value, currency)} (${a.closing.at}), в «${curr.doc.file_name}» на начало ${after.from} — ${formatAmount(b.opening.value, currency)} (${b.opening.at}).`;
          findings.push({ kind: "comparison", documentIds: sources, sources: evidence, action, message: `Остатки по одному счёту на стыке последовательных выписок различаются: ${formatAmount(a.closing.value, currency)} на ${before.to} («${prev.doc.file_name}», ${a.closing.at}) и ${formatAmount(b.opening.value, currency)} на ${after.from} («${curr.doc.file_name}», ${b.opening.at}). Уточните расхождение при проверке оригиналов.` });
          clarify(curr, action, evidence);
        }
      }
    }
  }
  return findings;
}

export async function reviewDocuments(inputs: readonly ReviewInput[], context: DocumentReviewContext, signal?: AbortSignal): Promise<DocumentReview> {
  const result: DocumentReview = { documents: [], findings: [], suggestedRequest: "", requestSources: [], requestSummarized: false, requirementIds: [], documentTypes: [] };
  const requests = new Map<string, string>(), summaries = new Set<string>(), ids = new Set<string>(), types = new Set<string>();
  const requestSources = new Map<string, ReviewSource>();
  const entries: Entry[] = [];
  const requirements = (context.requirements ?? []).filter(r => r.kind === "DOCUMENT");
  const addRequest = (message: string, req: Requirement | undefined, type?: string, sources: ReviewSource[] = [], summary?: string, key = message) => {
    requests.set(key, message);
    summaries.add(summary ?? "Сверьте документы с заявкой и предоставьте уточнения по выбранным требованиям.");
    for (const source of sources) requestSources.set(source.documentId + ":" + source.line, source);
    if (req) ids.add(req.id);
    if (type) types.add(type);
  };
  const visited = new Set<string>();
  for (const input of inputs) {
    signal?.throwIfAborted();
    const doc = input.document;
    if (visited.has(doc.id)) continue;
    visited.add(doc.id);
    const requirement = requirements.find(r => r.id === doc.requirement_id) ??
      requirements.find(r => r.document_ids?.includes(doc.id) || r.excluded_document_ids?.includes(doc.id));
    const report = input.analysis;
    const entry: Entry = { doc, requirement, invalidOwner: false, manualCheck: report?.checks.some(c => c.code === "ocr" || c.code === "qwen_vision") ?? false };
    entries.push(entry);
    if (report?.state === "failed") {
      entry.readError = failureReason(report.error_code);
      continue;
    }
    const extractedText = (!report?.format || report.format === "Apache Tika" || report.format === "document-text") && report?.extracted_text;
    const compact = compactModelReport(report);
    const readOriginal = needsReviewOriginal(report, doc.file_name);
    if (report && !extractedText && !readOriginal && !compact) {
      entry.saved = report;
      entry.facts = savedFacts(report);
      entry.invalidOwner = report.checks.some(c => c.code === "owner" && c.status === "issue");
      continue;
    }
    entry.textReport = report;
    const blob = readOriginal ? input.blob ?? await input.load?.(signal) : undefined;
    signal?.throwIfAborted();
    try {
      if (!blob && !extractedText && !compact) throw new Error("Оригинал недоступен для чтения. Повторите проверку после загрузки файла.");
      const extraction = (extractedText || compact) ? { pages: extractedText ? [{ place: "файл", text: extractedText }] : [], warnings: [] } :
        await extractDocumentText(doc.file_name, blob!, signal);
      signal?.throwIfAborted();
      entry.manualCheck ||= extraction.requiresManualVerification === true;
      const hasModelFields = report?.checks.some(check => check.code === "qwen_fields");
      entry.facts = readFacts(extraction, doc.document_type, extractedText || compact ? report : undefined);
      if (report && report.state !== "not_analyzed") {
        const notes = savedFacts(hasModelFields ? { ...report, fields: [], checks: report.checks.filter(c => c.code !== "qwen_fields" || c.status !== "passed") } : report);
        entry.facts.limits.push(...notes.limits, ...notes.issues);
        entry.facts.details.push(...notes.details);
      }
    } catch (error) {
      signal?.throwIfAborted();
      entry.readError = error instanceof Error ? error.message : "Требуется ручной просмотр оригинала.";
    }
  }
  const replaced = new Set(requirements.flatMap(r => r.excluded_document_ids ?? []));
  const candidates = entries.filter(e => !replaced.has(e.doc.id));
  const earlierVersions = new Set(entries.filter(entry =>
    candidates.some(next => checksNewerVersion(entry, next, context.inn))).map(e => e.doc.id));
  for (const entry of entries) {
    const { doc, facts: f } = entry;
    if (!f) {
      result.documents.push({ id: doc.id, name: doc.file_name, status: "unreadable", details: [entry.readError!], checks: [] });
      continue;
    }
    const req = entry.requirement;
    const lineSources = (at: string) => entry.textReport?.extracted_text || compactModelReport(entry.textReport) || /\.(?:txt|csv)$/iu.test(doc.file_name) ? reviewSources(doc.id, at) : [];
    const issue = (text: string, request: string, sources: ReviewSource[] = [], corrected?: (facts: DocumentFacts) => boolean) => {
      if (entry.manualCheck) {
        result.findings.push({ kind: "limitation", message: `Возможное расхождение в «${doc.file_name}» по распознанному тексту: ${text}`, action: "Сверьте распознанную строку с оригиналом.", documentIds: [doc.id], requirementId: req?.id, sources });
        return;
      }
      const fixed = corrected && candidates.find(next => {
        const nextFacts = next.facts;
        if (!sameDocumentRequirement(entry, next) || next.manualCheck || next.invalidOwner || nextFacts?.type?.value !== doc.document_type ||
            (context.inn && nextFacts.inn?.value !== context.inn) || (f.account && f.account.value !== nextFacts.account?.value)) return false;
        return corrected(nextFacts);
      });
      result.findings.push({ kind: fixed ? "comparison" : "issue", message: `«${doc.file_name}»: ${text}` + (fixed ? ` Исправление подтверждено документом «${fixed.doc.file_name}».` : ""),
        documentIds: fixed ? [doc.id, fixed.doc.id] : [doc.id], requirementId: req?.id, action: fixed ? undefined : request, sources });
      if (!fixed) addRequest(request, req, doc.document_type, sources);
    };
    for (const conflict of f.conflicts ?? []) {
      const { label, first, second } = conflict;
      const currency = f.currency ? " Валюта документа — " + f.currency.value + "." : "";
      issue(`для показателя «${label}» указаны разные значения: ${first.value.trim()} (${first.at}) и ${second.value.trim()} (${second.at}).` + currency,
        `Уточните, какое значение показателя «${label}» в документе «${doc.file_name}» актуально.`,
        [...lineSources(first.at), ...lineSources(second.at)]);
    }
    if (entry.saved && doc.document_type === "BANK_STATEMENT") {
      for (const check of entry.saved.checks) {
        if (check.status !== "issue") continue;
        const fixed = candidates.find(next => checksNewerVersion(entry, next, context.inn, check.code));
        const sources = reviewSources(doc.id, check.source);
        const action = statementCorrection(check.code, doc);
        const message = `«${doc.file_name}»: ${check.label} · ${check.message}`;
        if (entry.manualCheck) {
          issue(check.message, action, sources);
          continue;
        }
        if (fixed) {
          const passing = passingCheck(fixed, check.code);
          result.findings.push({ kind: "comparison", message: `${message} Исправление подтверждено выпиской «${fixed.doc.file_name}».`,
            documentIds: [doc.id, fixed.doc.id], requirementId: req?.id, sources: [...sources, ...reviewSources(fixed.doc.id, passing?.source)] });
          continue;
        }
        result.findings.push({ kind: "issue", message, action, sources, documentIds: [doc.id], requirementId: req?.id });
        const key = f.account && f.period && f.currency && f.inn && doc.requirement_id
          ? JSON.stringify([doc.requirement_id, f.account.value, f.period.value, f.currency.value, f.inn.value, check.code])
          : undefined;
        addRequest(`«${doc.file_name}»: ${action} ${check.message}`, req, doc.document_type, sources, action, key);
      }
      const ownerUnknown = entry.saved.checks.find(c => c.code === "owner" && c.status === "unknown");
      if (ownerUnknown && f.account && !earlierVersions.has(doc.id)) {
        result.findings.push({ kind: "limitation", message: `«${doc.file_name}»: ${ownerUnknown.message}`,
          action: f.inn ? "Сверьте ИНН владельца с реквизитами компании в заявке." : "Проверьте ИНН владельца в оригинале выписки.",
          sources: reviewSources(doc.id, ownerUnknown.source), documentIds: [doc.id], requirementId: req?.id });
      }
      const incomplete = entry.saved.checks.find(c => c.code === "operations" && c.status === "unknown" && c.source);
      if (incomplete && !earlierVersions.has(doc.id)) {
        result.findings.push({ kind: "limitation", message: `«${doc.file_name}»: ${incomplete.message}`,
          sources: reviewSources(doc.id, incomplete.source), documentIds: [doc.id], requirementId: req?.id });
      }
    } else {
      for (const msg of f.issues) {
        if (!entry.saved && doc.document_type === "BANK_STATEMENT") {
          result.findings.push({ kind: "limitation", documentIds: [doc.id], sources: lineSources(msg),
            message: `В прочитанных полях «${doc.file_name}»: ${msg} Сверьте строки оригинала.` });
        } else issue(msg, `Уточните расхождение в документе «${doc.file_name}»: ${msg}`, lineSources(msg));
      }
    }
    if (f.type && f.type.value !== doc.document_type) issue(`в содержимом указан тип «${typeLabel(f.type.value)}» (${f.type.at}), при загрузке выбран «${typeLabel(doc.document_type)}».`, `Уточните тип документа «${doc.file_name}» или приложите файл для нужного требования.`, lineSources(f.type.at), next => next.type?.value === doc.document_type);
    if (!entry.saved && payerDocuments.has(doc.document_type)) {
      if (context.inn && f.inn && f.inn.value !== context.inn) {
        entry.invalidOwner = true;
        issue(`В прочитанном поле указан ИНН ${f.inn.value} (${f.inn.at}), в заявке — ${context.inn}.`, `Проверьте ИНН в заявке и владельца файла «${doc.file_name}». При необходимости приложите документ компании из заявки.`, lineSources(f.inn.at), next => next.inn?.value === context.inn);
      } else if (!entry.manualCheck && context.companyName && f.owner && companyKey(f.owner.value) !== companyKey(context.companyName)) {
        result.findings.push({ kind: "comparison", documentIds: [doc.id], sources: lineSources(f.owner.at), message: `В «${doc.file_name}» владелец указан как «${f.owner.value}» (${f.owner.at}), в заявке — «${context.companyName}». Сверьте наименования и реквизиты.` });
      }
    }
    const p = f.period?.value;
    if (!entry.saved && p && doc.coverage_period && (p.from !== doc.coverage_period.from || p.to !== doc.coverage_period.to)) {
      issue(`в тексте указан период ${rangeText(p)} (${f.period!.at}), в карточке файла — ${rangeText(doc.coverage_period)}.`, `Уточните, за какой период представлен «${doc.file_name}», и проверьте даты в карточке.`, lineSources(f.period!.at), next => next.period?.value.from === doc.coverage_period?.from && next.period?.value.to === doc.coverage_period?.to);
    }
    if (f.amount && f.amountCurrency?.value === "RUB" && context.amountKopecks != null && f.amount.value !== context.amountKopecks) {
      issue(`запрошенная сумма в файле — ${formatAmount(f.amount.value, "RUB")} (${f.amount.at}), в заявке — ${formatAmount(context.amountKopecks, "RUB")}.`, `Уточните сумму кредита в заявке и в документе «${doc.file_name}».`, lineSources(f.amount.at), next => next.amountCurrency?.value === "RUB" && next.amount?.value === context.amountKopecks);
    }
    if (f.term && context.termMonths != null && f.term.value !== context.termMonths) {
      issue(`срок в файле — ${f.term.value} мес. (${f.term.at}), в заявке — ${context.termMonths} мес.`, `Уточните срок кредита в заявке и в документе «${doc.file_name}».`, lineSources(f.term.at), next => next.term?.value === context.termMonths);
    }
    const purpose = f.purpose?.value.match(/\b(WORKING_CAPITAL|EQUIPMENT|EXPANSION|OTHER)\b/u)?.[1];
    if (purpose && context.purpose && purpose !== context.purpose) {
      issue(`цель в файле (${f.purpose!.at}) отличается от выбранной цели заявки.`, `Уточните цель кредита в заявке и в документе «${doc.file_name}».`, lineSources(f.purpose!.at), next => next.purpose?.value === context.purpose);
    }
    const basis = f.type?.value === "MANAGEMENT_REPORT" ? "MANAGEMENT" : f.type?.value === "ACCOUNTING_REPORT" ? "ACCOUNTING" : undefined;
    if (!entry.invalidOwner && basis && context.financialBasis === basis && p && p.from === context.financialPeriod?.from && p.to === context.financialPeriod.to && f.currency?.value === "RUB") {
      for (const [label, fact, stated] of [["Выручка", f.revenue, context.revenueKopecks], ["Прибыль", f.profit, context.profitKopecks]] as const) {
        if (fact && stated != null && fact.value !== stated) {
          issue(`${label} за ${rangeText(p)} в отчёте — ${formatAmount(fact.value, "RUB")} (${fact.at}), в заявке — ${formatAmount(stated, "RUB")}.`, `Проверьте показатель «${label}» за ${rangeText(p)} в заявке и в документе «${doc.file_name}».`, lineSources(fact.at), next => next.period?.value.from === p.from && next.period?.value.to === p.to && next.currency?.value === "RUB" && next[label === "Выручка" ? "revenue" : "profit"]?.value === stated);
        }
      }
    }
    const checks = statementChecks(entry, f, context.inn);
    const partial = f.limits.length || f.conflicts?.length || entry.manualCheck || checks.some(check => check.state === "unverified") || (entry.saved && entry.saved.state !== "ready");
    const period = f.period && { ...f.period, sources: lineSources(f.period.at), manual: entry.manualCheck };
    const money = (Object.keys(moneyLabels) as MoneyField[]).flatMap(field => {
      const fact = f[field];
      const currency = field === "amount" ? f.amountCurrency : f.currency;
      return fact ? [{ field, label: moneyLabels[field], formatted: formatAmount(fact.value, currency?.value), at: fact.at,
        sources: lineSources(fact.at), manual: entry.manualCheck }] : [];
    });
    result.documents.push({ id: doc.id, name: doc.file_name, status: partial ? "partial" : "parsed", recognizedScan: entry.manualCheck,
      analysisState: entry.saved?.state, period, money, details: [...f.details, ...f.limits], checks });
  }

  const historical = new Set([...earlierVersions, ...replaced]);
  result.findings.push(...compareStatements(entries, historical, (current, message, sources?: ReviewSource[]) => {
    const req = requirements.find(r => r.id === current.doc.requirement_id || r.document_ids?.includes(current.doc.id));
    addRequest(message, req, current.doc.document_type, sources, "Уточните актуальные версии выписок и подтвердите расхождения между ними.");
  }));
  // Other files in the application may cover a requirement outside the requested selection.
  for (const req of context.selectedFilesOnly ? [] : requirements) {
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
        const action = `Предоставьте документ по требованию «${req.label}»${period}.`;
        result.findings.push({ kind: "issue", message: `По требованию «${req.label}»${period} документ отсутствует.`, documentIds: [], requirementId: req.id, action });
        addRequest(action, req, req.accepted_document_types?.[0], [], "Приложите недостающие документы по выбранным требованиям.");
      }
      continue;
    }
    if (!req.period || !attached.length) continue;
    // A confirmed date range can cover this requirement while ownership is still being checked.
    const requiredPeriod = req.period;
    if (attached.some(e => !e.manualCheck && !e.invalidOwner && passingCheck(e, "period") && e.facts?.period &&
      e.facts.period.value.from <= requiredPeriod.from && e.facts.period.value.to >= requiredPeriod.to)) continue;
    if (attached.some(e => e.manualCheck || !e.facts?.period || e.facts.limits.length || e.invalidOwner ||
      (e.doc.document_type === "BANK_STATEMENT" && !e.saved) || (e.facts.type && e.facts.type.value !== e.doc.document_type))) {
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
      const action = `Предоставьте документ по требованию «${req.label}» за недостающий период ${dates}.`;
      const sources = attached.flatMap(e => reviewSources(e.doc.id, e.facts?.period?.at));
      result.findings.push({ kind: "issue", message: `В документах по требованию «${req.label}» отсутствует период ${dates}.`, documentIds: attached.map(e => e.doc.id), requirementId: req.id, action, sources });
      addRequest(action, req, attached[0].doc.document_type, sources, "Приложите выписки за недостающие периоды.");
    }
  }
  result.suggestedRequest = [...requests.values()].join("\n");
  result.requestSources = [...requestSources.values()];
  if (!isBoundedText(result.suggestedRequest, INFO_REQUEST_MESSAGE_MAX)) {
    result.requestSummarized = true;
    const summary = [...summaries].join("\n");
    result.suggestedRequest = isBoundedText(summary, INFO_REQUEST_MESSAGE_MAX) ? summary :
      "Сверьте реквизиты, периоды и суммы в приложенных документах. Уточните актуальные версии выписок и предоставьте документы по отмеченным требованиям.";
  }
  result.requirementIds = [...ids];
  result.documentTypes = [...types];
  return result;
}
