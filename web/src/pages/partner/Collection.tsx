import { useId, useState } from "react";
import { FilePicker } from "../../components/FilePicker";
import { MoneyInput } from "../../components/inputs";
import { formForInn } from "../client/Company";
import { ApiError } from "../../api/problem";
import type { CompanyProfile, LegalForm, TaxPeriod } from "../../api/types";
import { rub, moneyInputIssueMessage } from "../../lib/format";
import { COMPANY_DATE_MIN } from "../../lib/companyDates";
import { financialBasisLabel, legalFormLabel, purposeLabel, taxRegimeLabel, taxRegimesFor, vatStatusLabel } from "../../lib/labels";
import { FinancialEditor } from "../client/FinancialEditor";
import { hasFinancialAnswer, type Financials } from "../client/financialInput";
import { CompanyTaxHistory, selectedRegimes, taxHistoryError } from "../client/CompanyTaxHistory";
import { Badge, ErrorNote, Select, useAction } from "../../components/ui";
import { itemName, type Schema, usePartnerRead, usePartnerWrite } from "./api";
import "./bankPanels.css";

const moneyFields = new Set(["company.revenue_12m", "company.profit_12m", "company.obligations", "form.amount"]);
const choices: Record<string, Record<string, string>> = {
  "company.legal_form": legalFormLabel, "company.financial_basis": financialBasisLabel, "form.purpose": purposeLabel,
};

type BorrowerIdentity = { company?: Pick<CompanyProfile, "inn" | "registered_at" | "legal_form">; prospectId?: string };

function TaxPeriods({ form, registered, onChange }: { form: LegalForm; registered: string; onChange: (value: string) => void }) {
  const [history, setHistory] = useState<TaxPeriod[]>([]);
  const [current, setCurrent] = useState<TaxPeriod>({ from: "", regimes: [], vat_status: "UNKNOWN" });
  const [error, setError] = useState<string>();
  const today = new Date().toISOString().slice(0, 10);
  function update(previous: TaxPeriod[], last: TaxPeriod) {
    setHistory(previous);
    setCurrent(last);
    const issue = taxHistoryError([...previous, { ...last, to: last.to || today }], form, registered, today);
    setError(issue);
    onChange(issue ? "" : JSON.stringify([...previous, last]));
  }
  const patch = (value: Partial<TaxPeriod>) => update(history, { ...current, ...value });
  return <fieldset><legend>Текущий налоговый период</legend>
    <label>Дата начала <input type="date" required min={registered || COMPANY_DATE_MIN} max={today} value={current.from} onChange={e => patch({ from: e.target.value })} /></label>
    <label>Дата окончания, если период завершён <input type="date" min={current.from || COMPANY_DATE_MIN} max={today}
      value={current.to ?? ""} onChange={e => patch({ to: e.target.value || undefined })} /></label>
    {taxRegimesFor[form].map(regime => <label className="check" key={regime}><input type="checkbox" checked={current.regimes.includes(regime)}
      onChange={() => patch({ regimes: selectedRegimes(current.regimes, regime) })} />{taxRegimeLabel[regime]}</label>)}
    <label>НДС <Select value={current.vat_status} onChange={e => patch({ vat_status: e.target.value as TaxPeriod["vat_status"] })}>
      {Object.entries(vatStatusLabel).map(([value, title]) => <option value={value} key={value}>{title}</option>)}</Select></label>
    <CompanyTaxHistory periods={history} form={form} registered={registered} today={today} onChange={rows => update(rows, current)} />
    {error && <p className="field-error">{error}</p>}
  </fieldset>;
}

function BorrowerTaxPeriods({ company, prospectId, onChange }: BorrowerIdentity & { onChange: (value: string) => void }) {
  const prospect = usePartnerRead<Schema["Prospect"]>(!company && prospectId ? "/agent/prospects/" + prospectId : undefined);
  const form = company?.legal_form ?? formForInn(company?.inn ?? prospect.data?.details.inn ?? "");
  if (prospect.error) return <ErrorNote error={prospect.error} onRetry={prospect.reload} />;
  if (!form) return <p role="status">Уточняем форму бизнеса по ИНН компании.</p>;
  return <TaxPeriods form={form} registered={company?.registered_at ?? COMPANY_DATE_MIN} onChange={onChange} />;
}

function FieldAnswer({ path, label, onChange, identity }: { path: string; label: string; onChange: (value: string) => void; identity: BorrowerIdentity }) {
  const id = useId();
  const [amount, setAmount] = useState<number>();
  const [issue, setIssue] = useState("");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  if (moneyFields.has(path)) return <div className="field"><label htmlFor={id}>{label}, ₽</label>
    <MoneyInput id={id} value={amount} allowNegative={path === "company.profit_12m"} invalid={!!issue} aria-describedby={issue ? id + "-issue" : undefined}
      onChange={(value, problem) => {
        setAmount(value ?? undefined);
        const error = problem ? moneyInputIssueMessage(problem) : path === "form.amount" && value === 0 ? "Сумма кредита должна быть больше нуля." : "";
        setIssue(error);
        onChange(value == null || error ? "" : JSON.stringify(rub(value)));
      }} />
    {issue && <p className="field-error" id={id + "-issue"}>{issue}</p>}
  </div>;
  if (choices[path]) return <label>{label} <Select required defaultValue="" onChange={e => onChange(e.target.value)}>
    <option value="">Выберите</option>{Object.entries(choices[path]).map(([value, title]) => <option key={value} value={value}>{title}</option>)}</Select></label>;
  if (path === "form.term_months") return <label>Срок, месяцев <input required type="number" min="1" max="2147483647" step="1" onChange={e => onChange(e.target.validity.valid ? e.target.value : "")} /></label>;
  if (path === "company.obligations_as_of") return <label>{label} <input required type="date" max={new Date().toISOString().slice(0, 10)} onChange={e => onChange(e.target.value)} /></label>;
  if (path === "company.financial_period") {
    function period(start: string, end: string) {
      setFrom(start); setTo(end);
      onChange(start && end && start <= end ? JSON.stringify({ from: start, to: end }) : "");
    }
    return <fieldset><legend>{label}</legend>
      <label>Начало периода <input type="date" required value={from} max={to || undefined} onChange={e => period(e.target.value, to)} /></label>
      <label>Конец периода <input type="date" required value={to} min={from || undefined} onChange={e => period(from, e.target.value)} /></label>
    </fieldset>;
  }
  if (path === "company.tax_periods") return <BorrowerTaxPeriods {...identity} onChange={onChange} />;
  return <label>Ответ банку <textarea required maxLength={path === "form.purpose_description" ? 1000 : 8192} onChange={e => onChange(e.target.value.trim())} /></label>;
}

function financialValue(path: string, value: Financials) {
  if (!hasFinancialAnswer(value, path)) throw new ApiError(422, "Заполните запрошенные банком сведения.");
  const [group, month, field] = path.split(".");
  if (group === "debt_schedule") return value.debt_payments;
  if (group === "months") {
    const row = value.months?.find(item => item.period === month);
    return row?.[field as keyof typeof row];
  }
  return value[path as "initial_cash_kopecks" | "debt_schedule_known" | "largest_customer_share_bps"];
}

function Answer({ base, task, reload, borrower, identity }: {
  base: string; task: Schema["AgentCollectionTask"] | Schema["CollectionTask"]; reload: () => Promise<void>; borrower: boolean; identity: BorrowerIdentity;
}) {
  const fileId = useId();
  const [file, setFile] = useState<File>();
  const [text, setText] = useState("");
  const write = usePartnerWrite();
  const action = useAction();
  const path = base + "/" + encodeURIComponent(task.item.requirement_id);
  const open = task.status === "OPEN";
  const document = task.item.kind === "DOCUMENT";
  const delegated = "recipient" in task && task.recipient === "ASSIGNED_AGENT";
  async function answer() {
    let body: FormData | { value: string };
    if (document) {
      if (!file) return;
      body = new FormData();
      body.set("file", file);
    } else { body = { value: text.trim() }; }
    await write(path + "/answer", body, task.version);
    await reload();
  }
  return <article className="agency-bank-answer">
    <header className="collection-task-heading">
      <h3>{itemName(task.item)}</h3>
      <Badge tone={open ? "attention" : "success"}>{open ? "Требуется ответ" : "Ответ получен"}</Badge>
    </header>
    {borrower && <p className="muted">{delegated ? "Назначенный агент" : "Директор"}</p>}
    {open && task.item.field_path?.startsWith("financials.") ? <FinancialEditor id={task.item.requirement_id}
      questions={[task.item.field_path.slice("financials.".length)]} onDirty={() => {}} onReload={() => void reload()}
      onSave={async value => {
        const fact = financialValue(task.item.field_path!.slice("financials.".length), value);
        await write(path + "/answer", { value: JSON.stringify(fact) }, task.version);
        await reload();
      }} /> : open && <form className="agency-bank-answer-form" onSubmit={e => { e.preventDefault(); void action.run(answer); }}>
      {document ? <div className="field"><label htmlFor={fileId}>Файл PDF</label>
        <FilePicker id={fileId} required disabled={action.busy} accept="application/pdf" fileName={file?.name} onChange={e => setFile(e.target.files?.[0])} />
      </div>
        : <FieldAnswer identity={identity} path={task.item.field_path ?? ""} label={itemName(task.item)} onChange={setText} />}
      <button className="btn btn-primary" disabled={action.busy || !(document ? file : text.trim())}>Отправить банку</button>
    </form>}
    {borrower && (delegated || ("can_delegate" in task && task.can_delegate)) && <button className="btn btn-quiet" disabled={action.busy} onClick={() => void action.run(async () => {
      await write(path + "/access", { recipient: delegated ? "BORROWER_DIRECT" : "ASSIGNED_AGENT" }, task.version, "PUT"); await reload();
    })}>{delegated ? "Отозвать разрешение" : "Разрешить помощь агента"}</button>}
    <ErrorNote error={action.error} />
  </article>;
}

export function BorrowerCollection({ id, onAnswered, company }: {id: string; onAnswered: () => Promise<void>; company: CompanyProfile}) {
  const base = "/client/applications/" + id + "/partner-collection";
  const result = usePartnerRead<Schema["CollectionTaskList"]>(base, true, true);
  if (result.missing) return null;
  if (!result.data) return <ErrorNote error={result.error} onRetry={result.reload} />;
  return <section className="panel agency-bank-panel"><h2>Запросы по папке</h2>
    {result.data.items.length === 0 && <p>Открытых запросов пока нет.</p>}
    {result.data.items.map(task => <Answer key={task.item.requirement_id + task.version} base={base} task={task} identity={{ company }} reload={async () => { await result.reload(); await onAnswered(); }} borrower />)}
  </section>;
}

export function AgentCollection({ id, path, ...identity }: {id: string; path?: string} & BorrowerIdentity) {
  const base = path ?? "/agent/partner-cases/" + id + "/collection";
  const result = usePartnerRead<Schema["AgentCollection"]>(base, false, true);
  return <section className="panel agency-bank-panel">
    <div className="agency-answer-heading"><h2>Ответы банку</h2>
      {result.data && <p className="muted" role="status">{result.data.bank_status === "COMPLETE" ? "Сбор завершён" : "Ожидаем ответы"}</p>}
    </div>
    <ErrorNote error={result.error} />
    {result.data?.tasks.map(task => <Answer key={task.item.requirement_id + task.version} base={base} task={task} identity={identity} reload={result.reload} borrower={false} />)}
  </section>;
}
