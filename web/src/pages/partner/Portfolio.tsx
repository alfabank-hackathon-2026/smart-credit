import { useState } from "react";
import { demoBase } from "../../demo/scenarios";
import { Link, useNavigate, useParams } from "react-router-dom";
import { ErrorNote, Loading, useAction } from "../../components/ui";
import { DocumentViewer } from "../../components/DocumentViewer";
import { documentLabel, purposeLabel } from "../../lib/labels";
import { AgentCollection } from "./Collection";
import { type Schema, usePartnerRead, usePartnerWrite, partnerFile } from "./api";

const caseStatus: Record<Schema["CaseStatus"], string> = {
  AVAILABLE: "Свободно", IN_PROGRESS: "В работе", AWAITING_CLIENT: "У директора",
  LINKING: "Передаётся", LINKED: "Передано в банк", CLOSED: "Закрыто"
};

export function Portfolio() {
  const [company, setCompany] = useState("");
  const [inn, setInn] = useState("");
  const [cursor, setCursor] = useState("");
  const list = usePartnerRead<Schema["CasePage"]>("/agent/partner-cases?limit=30" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""));
  const write = usePartnerWrite();
  const action = useAction();
  const navigate = useNavigate();
  const prospects = usePartnerRead<Schema["ProspectPage"]>(inn.length >= 10 ? "/agent/prospects?search=" + encodeURIComponent(inn) : undefined);
  const match = prospects.data?.items.find(p => p.details.inn === inn);
  async function open() {
    const prospect = match ?? await write<Schema["Prospect"]>("/agent/prospects", { company_name: company.trim(), inn });
    const created = await write<Schema["PartnerCase"]>("/agent/partner-cases", { prospect_id: prospect.id });
    navigate("/agent/portfolio/" + created.id);
  }
  return <><h1>Дела агентства</h1><section className="panel"><h2>Новое дело</h2>
    <form onSubmit={e => { e.preventDefault(); void action.run(open); }}>
      <label>ИНН компании <input required pattern="[0-9]{10}([0-9]{2})?" value={inn} onChange={e => setInn(e.target.value)} /></label>
      <label>Название компании <input required maxLength={256} value={match?.details.company_name ?? company} readOnly={!!match} onChange={e => setCompany(e.target.value)} /></label>
      <button className="btn btn-primary" disabled={action.busy}>Создать дело</button>
    </form><ErrorNote error={action.error} /></section>
    <section className="panel"><h2>Портфель</h2><ErrorNote error={list.error} onRetry={list.reload} />
      {list.data?.items.map(c => <p key={c.id}><Link to={"/agent/portfolio/" + c.id}>{c.company_name}</Link> · {caseStatus[c.status]}</p>)}
      {list.data?.next_cursor && <button className="btn" onClick={() => setCursor(list.data?.next_cursor ?? "")}>Следующая страница</button>}
      {cursor && <button className="btn" onClick={() => setCursor("")}>В начало</button>}
    </section></>;
}

function CaseAssignment({ item, after }: { item: Schema["PartnerCase"]; after: () => Promise<void> }) {
  const [cursor, setCursor] = useState("");
  const [agent, setAgent] = useState("");
  const members = usePartnerRead<Schema["PartnerMemberPage"]>("/agent/partner/members?limit=100" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""));
  const action = useAction();
  const write = usePartnerWrite();
  return <details><summary>Назначить сотрудника</summary>
    <form onSubmit={event => { event.preventDefault(); void action.run(async () => {
      await write("/agent/partner-cases/" + item.id + "/assign", { agent_id: agent }, item.version);
      setAgent(""); await after();
    }); }}>
      <label>Ответственный сотрудник <select required value={agent} onChange={event => setAgent(event.target.value)}>
        <option value="">Выберите сотрудника</option>
        {members.data?.items.filter(member => member.active && member.agent_id !== item.assigned_agent_id).map(member =>
          <option key={member.agent_id} value={member.agent_id}>{member.display_name}</option>)}
      </select></label>
      {members.data?.next_cursor && <button type="button" onClick={() => { setAgent(""); setCursor(members.data?.next_cursor ?? ""); }}>Ещё сотрудники</button>}
      {cursor && <button type="button" onClick={() => { setAgent(""); setCursor(""); }}>В начало</button>}
      <button className="btn btn-secondary" disabled={!agent || action.busy}>Передать дело</button>
    </form><ErrorNote error={members.error ?? action.error} /></details>;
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
  if (!item) return record.error ? <ErrorNote error={record.error} onRetry={record.reload} /> : <Loading />;
  const membership = account.data?.membership;
  const assignedToMe = !!membership && item.assigned_agent_id === membership.agent_id;
  const isManager = membership?.role === "MANAGER";
  return <><Link to="/agent/portfolio">К портфелю</Link><h1>{item.company_name}</h1><p>{caseStatus[item.status]}</p>
    {item.link && (isManager || membership?.agent_id === item.originating_agent_id) &&
      <p><Link to={"/agent/wallet/cases/" + item.id}>Вознаграждение по делу</Link></p>}
    {item.status === "AVAILABLE" && <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(async () => { await write(path + "/claim", undefined, item.version); await record.reload(); })}>Взять в работу</button>}
    {["IN_PROGRESS", "AWAITING_CLIENT", "LINKING", "LINKED"].includes(item.status) &&
      <DossierEditor key={item.id} item={item} after={record.reload} />}
    {item.link && item.status === "LINKED" && assignedToMe && <AgentCollection id={item.id} />}
    {(assignedToMe || isManager) && item.status !== "LINKING" && item.status !== "CLOSED" && <section className="panel"><h2>Управление делом</h2>
      {isManager && <CaseAssignment item={item} after={record.reload} />}
      {confirmClose ? <><p>Закрыть дело и отозвать доступ сотрудника к заявке?</p>
          <button className="btn btn-danger" disabled={action.busy} onClick={() => void action.run(async () => {
            await write(path + "/close", undefined, item.version); await record.reload(); setConfirmClose(false);
          })}>Подтвердить закрытие</button>
          <button className="btn btn-quiet" onClick={() => setConfirmClose(false)}>Отмена</button></> :
          <button className="btn btn-quiet" onClick={() => setConfirmClose(true)}>Закрыть дело</button>}
    </section>}
    <ErrorNote error={action.error} /></>;
}

function DossierEditor({ item, after }: { item: Schema["PartnerCase"]; after: () => Promise<void> }) {
  const path = "/agent/partner-cases/" + item.id;
  const dossier = usePartnerRead<Schema["Dossier"]>(path + "/dossier");
  const catalog = usePartnerRead<Schema["PartnerCatalog"]>("/agent/partner-products");
  const [file, setFile] = useState<File>();
  const [fileType, setFileType] = useState<Schema["DocumentType"]>("BUSINESS_PLAN");
  const [link, setLink] = useState("");
  const [from,setFrom] = useState("");
  const [to,setTo] = useState("");
  const write = usePartnerWrite();
  const action = useAction();
  const data = dossier.data;
  if (!data) return dossier.error ? <ErrorNote error={dossier.error} onRetry={dossier.reload} /> : <Loading />;
  const editable = ["IN_PROGRESS", "AWAITING_CLIENT"].includes(item.status);
  async function save(draft: Schema["DossierDraft"]) {
    await write(path + "/dossier", draft, data!.version, "PUT");
    setLink(""); await dossier.reload(); await after();
  }
  const requested = data.draft.request_from_client ?? [];
  return <section className="panel"><h2>Папка для банка</h2>
    {editable && <label>Кредитный продукт <select disabled={action.busy} value={data.draft.product_id ?? ""} onChange={e => {
      const product = catalog.data?.items.find(p => p.id === e.target.value);
      if (product) void action.run(() => save({ ...data.draft, product_id: product.id, product_version: product.version, request_from_client: [] }));
    }}><option value="">Выберите продукт</option>{catalog.data?.items.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}</select></label>}
    <ErrorNote error={catalog.error} />
    {editable && <details><summary>Заполнить известные условия заявки</summary>
      <form key={data.version} onSubmit={e => {
        e.preventDefault();
        const input = new FormData(e.currentTarget);
        const fields = { ...data.draft.fields };
        const amount = String(input.get("amount") ?? ""), term = Number(input.get("term"));
        const purpose = String(input.get("purpose") ?? "") as Schema["PurposeTag"];
        if (amount) fields.amount = { amount_kopecks: Math.round(Number(amount) * 100), currency: "RUB" }; else delete fields.amount;
        if (term) fields.term_months = term; else delete fields.term_months;
        if (purpose) fields.purpose = purpose; else delete fields.purpose;
        void action.run(() => save({ ...data.draft, fields: Object.keys(fields).length ? fields : undefined }));
      }}>
        <label>Сумма, ₽ <input name="amount" type="number" min="0.01" step="0.01" defaultValue={data.draft.fields?.amount ? data.draft.fields.amount.amount_kopecks / 100 : ""} /></label>
        <label>Срок, месяцев <input name="term" type="number" min="1" max="120" defaultValue={data.draft.fields?.term_months} /></label>
        <label>Цель <select name="purpose" defaultValue={data.draft.fields?.purpose ?? ""}><option value="">Пока неизвестна</option>{Object.entries(purposeLabel).map(([k,v]) => <option key={k} value={k}>{v}</option>)}</select></label>
        <button className="btn" disabled={action.busy}>Сохранить условия заявки</button>
      </form></details>}
    {data.documents.map(d => <div key={d.id}><DocumentViewer name={d.file_name} contentType={d.content_type} load={download => partnerFile(path + "/dossier/documents/" + d.id, download)} /></div>)}
    {editable && <><form onSubmit={e => { e.preventDefault(); if (file) void action.run(async () => {
      const body = new FormData(); body.set("document_type", fileType); body.set("file", file);
      if (from && to) { body.set("coverage_from", from); body.set("coverage_to", to); }
      await write(path + "/dossier/documents", body, data.version); setLink(""); setFile(undefined); await dossier.reload(); await after();
    }); }}>
      <label>Тип документа <select value={fileType} onChange={e => setFileType(e.target.value as Schema["DocumentType"])}>
        {Object.entries(documentLabel).map(([v,label]) => <option key={v} value={v}>{label}</option>)}
      </select></label>
      <label>Период с <input type="date" value={from} required={!!to} max={to || undefined} onChange={e => setFrom(e.target.value)} /></label>
      <label>по <input type="date" value={to} required={!!from} min={from || undefined} onChange={e => setTo(e.target.value)} /></label>
      <label>Файл PDF <input key={data.documents.length} type="file" accept="application/pdf" onChange={e => setFile(e.target.files?.[0])} /></label>
      <button className="btn btn-secondary" disabled={!file || action.busy}>Приложить документ</button>
    </form><fieldset><legend>Банк запросит у клиента</legend>{data.collection_options.map(({item: spec,label}) => {
      const checked = requested.some(r => r.requirement_id === spec.requirement_id);
      return <label key={spec.requirement_id}><input type="checkbox" checked={checked} disabled={action.busy} onChange={() => void action.run(() => save({
        ...data.draft, request_from_client: checked ? requested.filter(r => r.requirement_id !== spec.requirement_id) : [...requested,spec]
      }))} /> {label}</label>;
    })}</fieldset>
      <button className="btn btn-primary" disabled={!data.draft.product_id || action.busy} onClick={() => void action.run(async () => {
        const out = await write<Schema["IssuedInvitation"]>(path + "/invitations", undefined, data.version);
        setLink(window.location.origin + demoBase + "/cabinet/partner-invitation#" + encodeURIComponent(out.invitation_token));
        await after();
      })}>Создать приглашение директору</button></>}
    {link && editable && <label>Ссылка для директора <input readOnly value={link} onFocus={e => e.target.select()} /></label>}
    {data.issues.map((v,i) => <p key={i}>{v.message}</p>)}<ErrorNote error={action.error} />
  </section>;
}
