import { AttachmentRow } from "../../components/AttachmentRow";
import { uploadPeriodFits } from "../../lib/applicationValidation";
import { useState } from "react";
import type { components } from "../../api/generated/assistance-workflow";
import { workflowApi } from "../../api/http";
import { requestedPDFError } from "../../assistance/requestedDocuments";
import { call } from "../../api/problem";
import { ErrorNote, Field, Select, useAction } from "../../components/ui";
import { FilePicker } from "../../components/FilePicker";
import { documentLabel } from "../../lib/labels";
import { etag, useIntents, uuid } from "../../lib/util";

type S = components["schemas"];
export type DocumentMutation = (operation: "document-requests" | "document-review", version: number, body: S["DocumentRequestInput"] | S["DocumentReview"]) => Promise<void>;
const stateLabel = { REQUESTED: "Ожидается документ", UPLOADED: "Ожидает проверки агента", ACCEPTED: "Принят агентом", REJECTED: "Нужна замена", EXPIRED: "Срок хранения истёк — загрузите файл заново", CANCELLED: "Запрос отменён", STALE: "Запрос банка изменился" };

export function DocumentRequests({ workspace: w, agent, id, busy, mutate, reload }: { workspace: S["Workspace"]; agent: boolean; id: string; busy: boolean; mutate: DocumentMutation; reload: () => Promise<void> }) {
  return <section className="panel"><h2>Запросы документов</h2>
    <p>Загрузка и проверка агентом не отправляют файл в банк. Передачу подтверждает клиент в составе пакета.</p>
    {agent && <RequestForm workspace={w} busy={busy} mutate={mutate} />}
    {!(w.document_requests ?? []).length && <p>Запросов пока нет.</p>}
    {(w.document_requests ?? []).map(request => <article key={request.id}>
      {request.bank_request_id && <p>Документы для ответа на запрос банка</p>}
      {request.items.map(item => <RequestItem key={item.id} request={request} item={item} id={id} agent={agent} busy={busy} mutate={mutate} reload={reload} />)}
    </article>)}
  </section>;
}

function RequestForm({ workspace: w, busy, mutate }: { workspace: S["Workspace"]; busy: boolean; mutate: DocumentMutation }) {
  const [items, setItems] = useState<S["DocumentRequirementInput"][]>([{ document_type: "BANK_STATEMENT", description: "" }]);
  const [bank, setBank] = useState(false);
  function update(index: number, change: Partial<S["DocumentRequirementInput"]>) { setItems(previous => previous.map((item, i) => i === index ? { ...item, ...change } : item)); }
  const requirements = w.application?.info_request?.requirements?.filter(item => item.kind === "DOCUMENT") ?? [];
  return <details><summary>Запросить документы у клиента</summary><form onSubmit={event => {
    event.preventDefault();
    void mutate("document-requests", w.assistance.request_version, { items, ...(bank && { bank_request_id: w.application?.info_request?.id }) });
  }}><fieldset disabled={busy}>
    {w.application?.info_request && <label className="check"><input type="checkbox" checked={bank} onChange={event => { setBank(event.target.checked); setItems([{ document_type: "BANK_STATEMENT", description: "" }]); }} />Собрать ответ на текущий запрос банка</label>}
    {items.map((item, index) => <div className="panel" key={index}>
      {bank && requirements.length > 0 && <Field label="Требование банка" htmlFor={`request-requirement-${index}`}><Select id={`request-requirement-${index}`} value={item.requirement_id ?? ""} required onChange={event => {
        const requirement = requirements.find(r => r.id === event.target.value);
        if (requirement) update(index, { requirement_id: requirement.id, document_type: requirement.accepted_document_types[0], description: requirement.label, coverage_period: requirement.period });
      }}><option value="">Выберите требование</option>{requirements.map(r => <option key={r.id} value={r.id}>{r.label}</option>)}</Select></Field>}
      <Field label="Тип документа" htmlFor={`request-type-${index}`}><Select id={`request-type-${index}`} value={item.document_type} onChange={event => update(index, { document_type: event.target.value as S["DocumentType"] })}>{Object.entries(documentLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</Select></Field>
      <Field label="Что нужно предоставить" htmlFor={`request-description-${index}`}><textarea id={`request-description-${index}`} required maxLength={2000} value={item.description} onChange={event => update(index, { description: event.target.value })} /></Field>
      <Field label="Период с" htmlFor={`request-from-${index}`}><input id={`request-from-${index}`} type="date" value={item.coverage_period?.from ?? ""} onChange={event => update(index, { coverage_period: { from: event.target.value, to: item.coverage_period?.to ?? "" } })} /></Field>
      <Field label="Период по" htmlFor={`request-to-${index}`}><input id={`request-to-${index}`} type="date" required={!!item.coverage_period?.from} min={item.coverage_period?.from} value={item.coverage_period?.to ?? ""} onChange={event => update(index, { coverage_period: { from: item.coverage_period?.from ?? "", to: event.target.value } })} /></Field>
      {items.length > 1 && <button type="button" className="btn btn-quiet" onClick={() => setItems(items.filter((_, i) => i !== index))}>Убрать требование</button>}
    </div>)}
    <button type="button" className="btn btn-secondary" disabled={items.length >= 100} onClick={() => setItems([...items, { document_type: "BANK_STATEMENT", description: "" }])}>Добавить документ в запрос</button>
    <button className="btn btn-primary" disabled={items.some(item => !item.description.trim() || !!item.coverage_period && (!item.coverage_period.from || !item.coverage_period.to))}>Отправить запрос клиенту</button>
  </fieldset></form></details>;
}

function RequestItem({ request, item, id, agent, busy, mutate, reload }: { request: S["DocumentRequest"]; item: S["DocumentRequirement"]; id: string; agent: boolean; busy: boolean; mutate: DocumentMutation; reload: () => Promise<void> }) {
  const upload = useAction();
  const intents = useIntents();
  const [selected, setSelected] = useState<{ file: File; key: string }>();
  const [reason, setReason] = useState("");
  const current = item.documents.at(-1);
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const periodValid = !item.coverage_period || uploadPeriodFits(item.coverage_period, from, to, false);
  return <div className="panel"><h3>{documentLabel[item.document_type]}</h3><p>{item.description}</p>
    {item.coverage_period && <p>Период: {item.coverage_period.from} — {item.coverage_period.to}</p>}
    <p role="status">{stateLabel[item.status]}</p>{item.reason && <p>Причина возврата: {item.reason}</p>}
    {current && <AttachmentRow name={current.file_name} detail={`Текущий файл · Версий: ${item.documents.length}`} />}
    {!agent && ["REQUESTED", "REJECTED", "EXPIRED"].includes(item.status) && <form onSubmit={event => {
      event.preventDefault(); if (!selected || !periodValid) return;
      void upload.run(async () => {
        const issue = await requestedPDFError(selected.file);
        if (issue) throw new Error(issue);
        const form = new FormData(); form.append("file", selected.file); form.append("document_type", item.document_type);
        if (item.requirement_id) form.append("requirement_id", item.requirement_id);
        if (item.coverage_period) { form.append("coverage_from", from); form.append("coverage_to", to); }
        await intents(`${selected.key}:${request.version}:${from}:${to}`).send(key => call(workflowApi.POST("/client/assistances/{assistance_id}/workspace/document-requests/{request_id}/items/{item_id}/documents", {
          params: { path: { assistance_id: id, request_id: request.id, item_id: item.id }, header: { "Idempotency-Key": key, "If-Match": etag(request.version) } },
          body: { document_type: item.document_type, file: selected.file as unknown as string }, bodySerializer: () => form,
        })));
        setSelected(undefined);
        setFrom("");
        setTo("");
      }).finally(() => { void reload(); });
    }}><Field label="PDF для требования" htmlFor={`requested-file-${item.id}`} hint="До 5 МиБ. Неподтверждённый файл хранится 24 часа."><FilePicker id={`requested-file-${item.id}`} disabled={busy || upload.busy} accept=".pdf,application/pdf" fileName={selected?.file.name} onChange={event => { const file = event.target.files?.[0]; setSelected(file ? { file, key: uuid() } : undefined); }} /></Field>
      {item.coverage_period && <fieldset disabled={busy || upload.busy}><legend>Период в файле</legend>
        <label>С <input type="date" value={from} onChange={event => setFrom(event.target.value)} /></label>
        <label>По <input type="date" min={from || undefined} value={to} onChange={event => setTo(event.target.value)} /></label>
      </fieldset>}
      <button className="btn btn-secondary" disabled={!selected || !periodValid || busy || upload.busy}>Загрузить PDF</button><ErrorNote error={upload.error} />
    </form>}
    {agent && current && item.status === "UPLOADED" && <div>
      <button type="button" className="btn btn-secondary" disabled={busy} onClick={() => void mutate("document-review", request.version, { request_id: request.id, item_id: item.id, document_id: current.id, decision: "ACCEPTED" })}>Принять документ</button>
      <Field label="Причина замены" htmlFor={`reject-${item.id}`}><textarea id={`reject-${item.id}`} maxLength={2000} value={reason} onChange={event => setReason(event.target.value)} /></Field>
      <button type="button" className="btn btn-quiet" disabled={busy || !reason.trim()} onClick={() => void mutate("document-review", request.version, { request_id: request.id, item_id: item.id, document_id: current.id, decision: "REJECTED", reason })}>Запросить замену</button>
    </div>}
  </div>;
}
