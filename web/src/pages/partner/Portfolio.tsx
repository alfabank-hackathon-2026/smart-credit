import { ActiveFilters } from "../../components/ActiveFilters";
import { AttachmentRegister } from "../../components/AttachmentRegister";
import { useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { ApiError } from "../../api/problem";
import { Badge, ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { documentFileName, documentMetadataError, documentUploadError } from "../../assistance/documentUpload";
import { DocumentViewer } from "../../components/DocumentViewer";
import { calendarDateError, COMPANY_DATE_MIN } from "../../lib/companyDates";
import { HintsPanel } from "../client/DraftExtras";
import { applicationHints } from "../../lib/hints";
import type { Product } from "../../api/types";
import { MoneyInput } from "../../components/inputs";
import { dateTime, rub } from "../../lib/format";
import { documentLabel, purposeLabel, type Tone } from "../../lib/labels";
import { AgentCollection } from "./Collection";
import { AgentApplication } from "./AgentApplication";
import { AgentCounteroffer } from "./AgentCounteroffer";
import { CaseProgress } from "./CaseProgress";
import { type Schema, usePartnerRead, usePartnerWrite, partnerFile } from "./api";
import "./portfolio.css";

const caseStatus: Record<Schema["CaseStatus"], string> = {
  AVAILABLE: "Свободно", IN_PROGRESS: "В работе", AWAITING_CLIENT: "Подготовлено к подаче",
  LINKING: "Передаётся", LINKED: "Передано в банк", CLOSED: "Закрыто"
};

const caseTone: Record<Schema["CaseStatus"], Tone> = {
  AVAILABLE: "neutral", IN_PROGRESS: "progress", AWAITING_CLIENT: "attention", LINKING: "progress", LINKED: "success", CLOSED: "muted",
};

export function Portfolio() {
  useTitle("Дела агентства");
  const [creating, setCreating] = useState(false);
  const [company, setCompany] = useState("");
  const [inn, setInn] = useState("");
  const [params, setParams] = useSearchParams();
  const status = (Object.keys(caseStatus) as Schema["CaseStatus"][]).find(value => value === params.get("status"));
  const cursor = params.get("cursor");
  const query = new URLSearchParams({ limit: "30" });
  if (status) query.set("status", status);
  if (cursor) query.set("cursor", cursor);
  const list = usePartnerRead<Schema["CasePage"]>("/agent/partner-cases?" + query);

  function changePage(key: "status" | "cursor", value: string) {
    const next = new URLSearchParams(params);
    if (key === "status") next.delete("cursor");
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next);
  }
  const write = usePartnerWrite();
  const action = useAction();
  const navigate = useNavigate();
  const prospects = usePartnerRead<Schema["ProspectPage"]>(inn.length >= 10 ? "/agent/prospects?search=" + encodeURIComponent(inn) : undefined);
  const match = prospects.data?.items.find(p => p.details.inn === inn);
  const listError = list.error instanceof ApiError && list.error.status >= 500 ?
    new ApiError(list.error.status, "Не удалось загрузить дела агентства. Попробуйте ещё раз.") : list.error;
  async function open() {
    const prospect = match ?? await write<Schema["Prospect"]>("/agent/prospects", { company_name: company.trim(), inn });
    const created = await write<Schema["PartnerCase"]>("/agent/partner-cases", { prospect_id: prospect.id });
    navigate("/agent/portfolio/" + created.id);
  }
  return <div className="agency-portfolio">
    <header className="agency-portfolio-head">
      <h1>Дела агентства</h1>
      <button type="button" className="btn btn-primary" aria-expanded={creating} aria-controls={creating ? "agency-create" : undefined}
        disabled={action.busy} onClick={() => setCreating(value => !value)}>Новое дело</button>
    </header>
    {creating && <section className="panel agency-create" id="agency-create" aria-label="Новое дело">
      <form onSubmit={event => { event.preventDefault(); void action.run(open); }}>
        <Field label="ИНН компании" htmlFor="agency-inn">
          <input id="agency-inn" autoFocus required inputMode="numeric" maxLength={12} pattern="[0-9]{10}([0-9]{2})?" value={inn} onChange={event => setInn(event.target.value.trim())} />
        </Field>
        <Field label="Название компании" htmlFor="agency-company">
          <input id="agency-company" required maxLength={256} value={match?.details.company_name ?? company} readOnly={!!match} onChange={event => setCompany(event.target.value)} />
        </Field>
        <button className="btn btn-primary" disabled={action.busy}>{action.busy ? "Создаём…" : "Создать дело"}</button>
      </form>
      <ErrorNote error={action.error} />
    </section>}
    <div className="filters">
      <label>Статус
        <Select id="portfolio-status" value={status ?? ""} onChange={event => changePage("status", event.target.value)}>
          <option value="">Все статусы</option>
          {Object.entries(caseStatus).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </Select>
      </label>
    </div>
    <ActiveFilters resetControlId="portfolio-status" onReset={() => changePage("status", "")} filters={[
      { key: "status", label: "Статус", value: status && caseStatus[status], controlId: "portfolio-status", onRemove: () => changePage("status", "") },
    ]} />
    <section className="panel agency-register" aria-label="Портфель">
      {!list.data && !listError && <Loading label="Загружаем дела…" />}
      <ErrorNote error={listError} onRetry={list.reload} />
      {list.data && (list.data.items.length ? <>
        <div className="agency-register-columns" aria-hidden="true"><span>Компания</span><span>Статус</span><span>Обновлено</span></div>
        <ul className="agency-register-list">
          {list.data.items.map(item => <li key={item.id}>
            <Link className="agency-case-row" to={"/agent/portfolio/" + item.id} aria-labelledby={`agency-name-${item.id}`} aria-describedby={`agency-status-${item.id}`}>
              <strong id={`agency-name-${item.id}`}>{item.company_name}</strong>
              <span id={`agency-status-${item.id}`}><Badge tone={caseTone[item.status]}>{caseStatus[item.status]}</Badge></span>
              <time dateTime={item.updated_at}>{dateTime(item.updated_at)}</time>
              <span className="agency-case-chevron" aria-hidden="true" />
            </Link>
          </li>)}
        </ul>
      </> : status ? <div className="agency-register-empty"><h2>Дел с таким статусом нет</h2></div> : <div className="agency-register-empty"><h2>В портфеле пока нет дел</h2><p>Создайте дело по ИНН компании, чтобы начать работу.</p></div>)}
      {(cursor || list.data?.next_cursor) && <div className="agency-register-pages">
        {cursor && <button className="btn btn-quiet btn-sm" onClick={() => changePage("cursor", "")}>В начало</button>}
        {list.data?.next_cursor && <button className="btn btn-secondary btn-sm" onClick={() => changePage("cursor", list.data?.next_cursor ?? "")}>Следующая страница</button>}
      </div>}
    </section>
  </div>;
}

function CaseAssignment({ item, after }: { item: Schema["PartnerCase"]; after: () => Promise<void> }) {
  const [cursor, setCursor] = useState("");
  const [agent, setAgent] = useState("");
  const members = usePartnerRead<Schema["PartnerMemberPage"]>("/agent/partner/members?limit=100" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""));
  const action = useAction();
  const write = usePartnerWrite();
  return <div className="agency-assignment">
    <form onSubmit={event => { event.preventDefault(); void action.run(async () => {
      await write("/agent/partner-cases/" + item.id + "/assign", { agent_id: agent }, item.version);
      setAgent(""); await after();
    }); }}>
      <Field label="Ответственный сотрудник" htmlFor="agency-assignee">
        <Select id="agency-assignee" required value={agent} onChange={event => setAgent(event.target.value)}>
          <option value="">Выберите сотрудника</option>
          {members.data?.items.filter(member => member.active && member.agent_id !== item.assigned_agent_id).map(member =>
            <option key={member.agent_id} value={member.agent_id}>{member.display_name}</option>)}
        </Select>
      </Field>
      <div className="agency-inline-actions">
        {members.data?.next_cursor && <button type="button" className="btn btn-quiet btn-sm" onClick={() => { setAgent(""); setCursor(members.data?.next_cursor ?? ""); }}>Ещё сотрудники</button>}
        {cursor && <button type="button" className="btn btn-quiet btn-sm" onClick={() => { setAgent(""); setCursor(""); }}>В начало</button>}
        <button className="btn btn-secondary" disabled={!agent || action.busy}>Передать дело</button>
      </div>
    </form>
    <ErrorNote error={members.error ?? action.error} />
  </div>;
}

const caseIcons = {
  folder: "M3 7V5a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z",
  document: "M7 2h7l5 5v13a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2Zm7 0v5h5",
  people: "M15 21v-2a4 4 0 0 0-4-4H7a4 4 0 0 0-4 4v2m18 0v-2a4 4 0 0 0-3-4m-1-11a4 4 0 0 1 0 8M13 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0Z",
};

function CaseIcon({ name }: { name: keyof typeof caseIcons }) {
  return <svg width="26" height="26" viewBox="0 0 24 24" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
    <path d={caseIcons[name]} />
  </svg>;
}

export function PartnerCasePage() {
  const { id } = useParams();
  const path = "/agent/partner-cases/" + id;
  const record = usePartnerRead<Schema["PartnerCase"]>(path, false, true);
  const action = useAction();
  const write = usePartnerWrite();
  const account = usePartnerRead<Schema["PartnerAccount"]>("/agent/partner");
  const [confirmClose, setConfirmClose] = useState(false);
  const item = record.data;
  useTitle(item?.company_name);
  if (!item) return record.error ? <ErrorNote error={record.error} onRetry={record.reload} /> : <Loading />;
  const membership = account.data?.membership;
  const assignedToMe = !!membership && item.assigned_agent_id === membership.agent_id;
  const isManager = membership?.role === "MANAGER";
  const applicationLink = item.status === "LINKED" && assignedToMe ? item.link : undefined;
  return <div className="agency-case-view"><Link className="agency-case-back" to="/agent/portfolio">К портфелю</Link>
    <header className="agency-portfolio-head agency-case-head"><h1>{item.company_name}</h1><Badge tone={caseTone[item.status]}>{caseStatus[item.status]}</Badge></header>
    {applicationLink ? <AgentApplication key={applicationLink.assignment_id} caseId={item.id} showProgress /> : <CaseProgress status={item.status} />}
    {applicationLink && membership?.active &&
      <AgentCounteroffer key={`${item.id}:${membership.agent_id}:${applicationLink.assignment_id}`} caseId={item.id} agentId={membership.agent_id} />}
    {item.link && (isManager || membership?.agent_id === item.originating_agent_id) &&
      <p><Link to={"/agent/wallet/cases/" + item.id}>Вознаграждение по делу</Link></p>}
    {item.status === "AVAILABLE" && <div><button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(async () => { await write(path + "/claim", undefined, item.version); await record.reload(); })}>Взять в работу</button></div>}
    {["IN_PROGRESS", "AWAITING_CLIENT"].includes(item.status) &&
      <DossierEditor key={item.id} item={item} after={record.reload} />}
    {applicationLink && <AgentCollection id={item.id} prospectId={item.prospect_id} />}
    {(assignedToMe || isManager) && item.status !== "LINKING" && item.status !== "CLOSED" && <details className="panel agency-manage">
      <summary className="agency-panel-heading">
        <span className="agency-panel-icon agency-panel-icon-info"><CaseIcon name="people" /></span>
        <span><strong className="agency-panel-title">Управление делом</strong><span className="agency-panel-subtitle">{isManager ? "Назначить сотрудника" : "Завершение работы"}</span></span>
      </summary>
      <div className="agency-manage-content">
        {isManager && <CaseAssignment item={item} after={record.reload} />}
        {confirmClose ? <div className="agency-close-confirm"><p>Закрыть дело и отозвать доступ сотрудника к заявке?</p>
          <div className="agency-inline-actions">
            <button className="btn btn-danger" disabled={action.busy} onClick={() => void action.run(async () => {
              await write(path + "/close", undefined, item.version); await record.reload(); setConfirmClose(false);
            })}>Подтвердить закрытие</button>
            <button className="btn btn-quiet" onClick={() => setConfirmClose(false)}>Отмена</button>
          </div>
        </div> : <div><button className="btn btn-quiet" onClick={() => setConfirmClose(true)}>Закрыть дело</button></div>}
      </div>
    </details>}
    <ErrorNote error={action.error} />
  </div>;
}

function adjacentDate(value: string, days: -1 | 1): string {
  const date = new Date(value);
  date.setUTCDate(date.getUTCDate() + days);
  return date.toISOString().slice(0, 10);
}

function DossierEditor({ item, after }: { item: Schema["PartnerCase"]; after: () => Promise<void> }) {
  const path = "/agent/partner-cases/" + item.id;
  const dossier = usePartnerRead<Schema["Dossier"]>(path + "/dossier");
  const catalog = usePartnerRead<Schema["PartnerCatalog"]>("/agent/partner-products");
  const [file, setFile] = useState<File>();
  const [fileType, setFileType] = useState<Schema["DocumentType"]>("BUSINESS_PLAN");
  const [fileError, setFileError] = useState<string | null>(null);
  const [dragging, setDragging] = useState(false);
  const [start, setStart] = useState({ value: "", incomplete: false });
  const [end, setEnd] = useState({ value: "", incomplete: false });
  const write = usePartnerWrite();
  const action = useAction();
  const data = dossier.data;
  if (!data) return dossier.error ? <ErrorNote error={dossier.error} onRetry={dossier.reload} /> : <Loading />;
  const editable = ["IN_PROGRESS", "AWAITING_CLIENT"].includes(item.status);
  const { draft, version } = data;
  const documents = data.documents ?? [];
  const options = data.collection_options ?? [];
  const issues = data.issues ?? [];
  const requested = draft.request_from_client ?? [];
  const products = catalog.data?.items ?? [];
  const selectedProduct = products.find(product => product.id === draft.product_id);
  const from = start.value;
  const to = end.value;
  const today = new Date().toISOString().slice(0, 10);
  const hasPeriod = !!(from || to || start.incomplete || end.incomplete);
  const fromError = hasPeriod ? calendarDateError(from, today, "Укажите начало периода.") : undefined;
  const toDateError = hasPeriod ? calendarDateError(to, today, "Укажите окончание периода.") : undefined;
  const toError = toDateError ?? (hasPeriod && !fromError && from >= to
    ? "Дата окончания должна быть позже даты начала." : undefined);
  const maxStart = to && !toDateError && to > COMPANY_DATE_MIN ? adjacentDate(to, -1) : adjacentDate(today, -1);
  const minEnd = from && !fromError && from < today ? adjacentDate(from, 1) : adjacentDate(COMPANY_DATE_MIN, 1);

  async function save(next: Schema["DossierDraft"]) {
    await write(path + "/dossier", next, version, "PUT");
    await dossier.reload();
    await after();
  }

  function chooseFile(files: FileList | null) {
    if (!files?.length) return;
    const next = files[0];
    const error = files.length > 1 ? "Выберите один PDF за раз."
      : !documentFileName(next.name).toLowerCase().endsWith(".pdf") ? "Выберите PDF."
      : documentMetadataError(next);
    setFileError(error);
    setFile(error ? undefined : next);
  }

  async function upload() {
    if (!file || fromError || toError) return;
    const error = await documentUploadError(file);
    setFileError(error);
    if (error) return;
    const body = new FormData();
    body.set("document_type", fileType);
    body.set("file", file);
    if (from && to) {
      body.set("coverage_from", from);
      body.set("coverage_to", to);
    }
    await write(path + "/dossier/documents", body, version);
    setFile(undefined);
    await dossier.reload();
    await after();
  }

  return <section className="panel agency-dossier" aria-labelledby="agency-dossier-title">
    <header className="agency-panel-heading agency-dossier-heading">
      <span className="agency-panel-icon agency-panel-icon-red"><CaseIcon name="folder" /></span>
      <div>
        <h2 className="agency-panel-title" id="agency-dossier-title">Папка для банка</h2>
        <p className="agency-panel-subtitle">{editable ? "Кредитный продукт" : selectedProduct?.name ?? "Документы заявки"}</p>
      </div>
    </header>
    {editable && <>
      <form className="agency-dossier-grid" onSubmit={event => { event.preventDefault(); void action.run(upload); }}>
        <div>
          <Field label="Кредитный продукт" htmlFor="agency-product">
            <Select id="agency-product" disabled={action.busy} value={draft.product_id ?? ""} onChange={event => {
              const product = products.find(option => option.id === event.target.value);
              if (product) void action.run(() => save({ ...draft, product_id: product.id, product_version: product.version, request_from_client: [] }));
            }}>
              <option value="">Выберите продукт</option>
              {draft.product_id && !selectedProduct && <option value={draft.product_id}>Выбранный продукт</option>}
              {products.map(product => <option key={product.id} value={product.id}>{product.name}</option>)}
            </Select>
          </Field>
          <ErrorNote error={catalog.error} onRetry={catalog.reload} />
        </div>
        <Field label="Тип документа" htmlFor="agency-file-type">
          <Select id="agency-file-type" value={fileType} disabled={action.busy} onChange={event => setFileType(event.target.value as Schema["DocumentType"])}>
            {Object.entries(documentLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </Select>
        </Field>
        <Field label="Период с" htmlFor="agency-period-from" error={fromError}>
          <input id="agency-period-from" type="date" min={COMPANY_DATE_MIN} max={maxStart} value={from}
            required={hasPeriod} disabled={action.busy} onInput={event => {
              const { value, validity } = event.currentTarget;
              setStart({ value, incomplete: validity.badInput });
            }} />
        </Field>
        <Field label="Период по" htmlFor="agency-period-to" error={toError}>
          <input id="agency-period-to" type="date" min={minEnd} max={today} value={to}
            required={hasPeriod} disabled={action.busy} onInput={event => {
              const { value, validity } = event.currentTarget;
              setEnd({ value, incomplete: validity.badInput });
            }} />
        </Field>
        <div className="field">
          <label htmlFor="agency-file">Файл PDF</label>
          <div className={"agency-upload" + (dragging ? " agency-upload-dragging" : "")} onDragOver={event => {
            event.preventDefault();
            if (!action.busy) setDragging(true);
          }} onDragLeave={() => setDragging(false)} onDrop={event => {
            event.preventDefault();
            setDragging(false);
            if (!action.busy) chooseFile(event.dataTransfer.files);
          }}>
            <CaseIcon name="document" />
            <div>
              {file ? <strong>{documentFileName(file.name)}</strong> : <p><strong>Выберите файл</strong> или перетащите сюда</p>}
              <small id="agency-file-hint" className="field-hint">PDF, до 5 МБ</small>
            </div>
            <input id="agency-file" type="file" accept=".pdf,application/pdf" aria-describedby={fileError ? "agency-file-error" : "agency-file-hint"}
              aria-invalid={!!fileError} disabled={action.busy} onChange={event => { chooseFile(event.target.files); event.target.value = ""; }} />
          </div>
          {fileError && <p id="agency-file-error" className="field-error" role="alert">{fileError}</p>}
        </div>
        <div className="agency-upload-action"><button className="btn btn-secondary"
          disabled={!file || !!fileError || !!fromError || !!toError || action.busy}>Приложить документ</button></div>
      </form>
      <details className="agency-dossier-terms">
        <summary>Заполнить известные условия заявки</summary>
        <DossierTerms key={version} fields={draft.fields} product={selectedProduct} busy={action.busy} onSave={fields => void action.run(() => save({ ...draft, fields }))} />
      </details>
      <div className="agency-dossier-requests" role="group" aria-labelledby="agency-requests-title">
        <h3 id="agency-requests-title">Банк запросит у клиента</h3>
        <div className="agency-dossier-options">
          {options.length ? options.map(({ item: option, label }) => {
            const checked = requested.some(request => request.requirement_id === option.requirement_id);
            return <label key={option.requirement_id}>
              <input type="checkbox" checked={checked} disabled={action.busy} onChange={() => void action.run(() => save({
                ...draft, request_from_client: checked ? requested.filter(request => request.requirement_id !== option.requirement_id) : [...requested, option],
              }))} /> {label}
            </label>;
          }) : <p className="muted">{draft.product_id ? "Дополнительных запросов пока нет" : "Выберите кредитный продукт"}</p>}
        </div>
      </div>
    </>}
    {!!documents.length && <AttachmentRegister label="Файлы папки">{documents.map(document => <li key={document.id}>
      <DocumentViewer name={document.file_name} contentType={document.content_type} load={download => partnerFile(path + "/dossier/documents/" + document.id, download)} />
    </li>)}</AttachmentRegister>}
    {editable && <div className="agency-inline-actions agency-dossier-actions">
      <button className="btn btn-primary" disabled={!draft.product_id || action.busy} onClick={() => void action.run(async () => {
        await write(path + "/submit", undefined, version);
        await after();
      })}>Отправить заявку в банк</button>
    </div>}
    {!!issues.length && <ul className="agency-dossier-issues">{issues.map((issue, index) => <li key={issue.code + ":" + index}>{issue.message}</li>)}</ul>}
    <ErrorNote error={action.error} />
  </section>;
}

function DossierTerms({ fields: initial, product, busy, onSave }: {
  fields: Schema["DossierDraft"]["fields"]; product?: Product; busy: boolean; onSave: (fields: Schema["DossierDraft"]["fields"]) => void;
}) {
  const [amountText, setAmountText] = useState(initial?.amount ? String(initial.amount.amount_kopecks / 100) : "");
  const [termText, setTermText] = useState(initial?.term_months?.toString() ?? "");
  const [revenue, setRevenue] = useState<number>();
  const [profit, setProfit] = useState<number>();
  const [obligations, setObligations] = useState<number>();
  const company = initial?.company;
  const hints = applicationHints({
    ...company,
    revenue_12m: company?.revenue_12m ?? (revenue === undefined ? undefined : rub(revenue)),
    profit_12m: company?.profit_12m ?? (profit === undefined ? undefined : rub(profit)),
    obligations: company?.obligations ?? (obligations === undefined ? undefined : rub(obligations)),
  }, product, amountText ? Math.round(Number(amountText) * 100) : undefined, termText ? Number(termText) : undefined);
  return <form className="agency-dossier-terms-form" onSubmit={event => {
    event.preventDefault();
    const input = new FormData(event.currentTarget);
    const fields = { ...initial };
    const amount = String(input.get("amount") ?? "");
    const term = Number(input.get("term"));
    const purpose = String(input.get("purpose") ?? "") as Schema["PurposeTag"];
    if (amount) fields.amount = { amount_kopecks: Math.round(Number(amount) * 100), currency: "RUB" }; else delete fields.amount;
    if (term) fields.term_months = term; else delete fields.term_months;
    if (purpose) fields.purpose = purpose; else delete fields.purpose;
    onSave(Object.keys(fields).length ? fields : undefined);
  }}>
    <div className="agency-dossier-terms-numbers">
      <Field label="Сумма, ₽" htmlFor="agency-term-amount">
        <input id="agency-term-amount" name="amount" type="number" min="0.01" step="0.01" value={amountText} onChange={e => setAmountText(e.target.value)} />
      </Field>
      <Field label="Срок, месяцев" htmlFor="agency-term-months">
        <input id="agency-term-months" name="term" type="number" min="1" max="120" value={termText} onChange={e => setTermText(e.target.value)} />
      </Field>
    </div>
    <Field label="Цель" htmlFor="agency-term-purpose">
      <Select id="agency-term-purpose" name="purpose" defaultValue={initial?.purpose ?? ""}>
        <option value="">Пока неизвестна</option>
        {Object.entries(purposeLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </Select>
    </Field>
    {(!company?.revenue_12m || !company?.profit_12m || !company?.obligations) && <details>
      <summary>Указать известные показатели для подсказок</summary>
      <p className="field-hint">Эти значения используются только для предварительной оценки на экране.</p>
      {!company?.revenue_12m && <Field label="Выручка за отчётный период, ₽" htmlFor="hint-revenue"><MoneyInput id="hint-revenue" value={revenue} onChange={v => setRevenue(v ?? undefined)} /></Field>}
      {!company?.profit_12m && <Field label="Прибыль за отчётный период, ₽" htmlFor="hint-profit"><MoneyInput id="hint-profit" value={profit} allowNegative onChange={v => setProfit(v ?? undefined)} /></Field>}
      {!company?.obligations && <Field label="Действующие кредиты, ₽" htmlFor="hint-debt"><MoneyInput id="hint-debt" value={obligations} onChange={v => setObligations(v ?? undefined)} /></Field>}
    </details>}
    <HintsPanel hints={hints} />
    <div><button className="btn btn-secondary" disabled={busy}>Сохранить условия заявки</button></div>
  </form>;
}
