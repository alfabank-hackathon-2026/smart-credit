import { AttachmentRegister } from "../../components/AttachmentRegister";
import { RepresentationRegistration } from "./Representation";
import { useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { DownloadDocument } from "../../components/inputs";
import { Badge, ErrorNote, Loading, Select, useAction } from "../../components/ui";
import { dateTime } from "../../lib/format";
import { productName } from "../../lib/presentation";
import type { components } from "../../api/generated/agent-origination";
import { itemName, type Schema, usePartnerRead, usePartnerWrite } from "./api";
import "./bankPanels.css";

export function IntakeQueue() {
  const [cursor, setCursor] = useState("");
  const { search } = useLocation();
  const list = usePartnerRead<components["schemas"]["BankPartnerIntakePage"]>("/backoffice/partner-intakes?limit=30" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""), false, true);
  return <div className="bank-intakes"><RepresentationRegistration /><section className="panel intake-list" aria-labelledby="intakes-title">
    <header><h2 id="intakes-title">Папки от агентов</h2>
      <p>Материалы заёмщиков, переданные агентами до подачи кредитной заявки.</p>
    </header>
    <ErrorNote error={list.error} onRetry={list.reload} />
    {!list.data && !list.error && <Loading />}
    {list.data && !list.data.items.length && <p className="muted">Новых папок нет.</p>}
    {!!list.data?.items.length && <>
      <div className="intake-columns" aria-hidden="true"><span>Заёмщик</span><span>Кредитный продукт</span><span>Получена</span></div>
      <ul>{list.data.items.map(item => <li key={item.application_id}>
        <Link className="intake-row" to={{ pathname: `/bank/intakes/${item.application_id}`, search }}>
          <span className="intake-borrower"><strong>{item.company_name || (item.company_inn ? `ИНН ${item.company_inn}` : "Название не указано")}</strong>
            {item.company_name && item.company_inn && <small>ИНН {item.company_inn}</small>}
          </span>
          <span>{item.product_name ? productName(item.product_name) : "Продукт не указан"}</span>
          <time dateTime={item.received_at}>{dateTime(item.received_at)}</time>
        </Link>
      </li>)}</ul>
    </>}
    {(list.data?.next_cursor || cursor) && <div className="form-actions">
      {list.data?.next_cursor && <button className="btn btn-secondary" onClick={() => setCursor(list.data?.next_cursor ?? "")}>Следующая страница</button>}
      {cursor && <button className="btn btn-quiet" onClick={() => setCursor("")}>В начало</button>}
    </div>}
  </section></div>;
}

function ExtraRequest({ options, send, busy }: {
  options: Schema["CollectionItemSpec"][];
  send: (item: Schema["CollectionItemSpec"]) => void;
  busy: boolean;
}) {
  const [selected, setSelected] = useState("");
  const current = options.find(option => option.requirement_id === selected) ?? options[0];
  if (!current) return null;
  return <form className="agency-bank-answer-form collection-extra-request" onSubmit={event => { event.preventDefault(); send(current); }}>
    <label>Дополнительная позиция <Select value={current.requirement_id} onChange={event => setSelected(event.target.value)}>
      {options.map(option => <option key={option.requirement_id} value={option.requirement_id}>{itemName(option)}</option>)}
    </Select></label>
    <button className="btn btn-secondary" disabled={busy}>Запросить позицию</button>
  </form>;
}

export function BankCollection({ id, early = false }: { id: string; early?: boolean }) {
  const base = "/backoffice/applications/" + id + "/partner-collection";
  const view = usePartnerRead<Schema["BankCollection"]>(base, !early, true);
  const write = usePartnerWrite();
  const action = useAction();
  const data = view.data;
  if (!data) return view.error ? <ErrorNote error={view.error} onRetry={view.reload} /> : early ? <Loading /> : null;
  const request = (item: Schema["CollectionItemSpec"]) => void action.run(async () => { await write(base + "/requests", item); await view.reload(); });
  return <section className="panel agency-bank-panel"><h2>Папка заёмщика</h2>
    {early && data.supplied_fields?.company && <p className="muted">{[data.supplied_fields.company.name, data.supplied_fields.company.inn && `ИНН ${data.supplied_fields.company.inn}`].filter(Boolean).join(" · ")}</p>}
    {data.supplied_documents.length ? <AttachmentRegister label="Файлы папки">{data.supplied_documents.map(d => <li key={d.id}><DownloadDocument audience="bank" applicationId={id} document={d} /></li>)}</AttachmentRegister> : <p className="muted">Агент передал папку без файлов.</p>}
    {data.request_from_client.map(item => <article className="agency-bank-answer" key={item.requirement_id}>
      <div className="collection-task-heading"><strong>{itemName(item)}</strong><Badge tone="neutral">Только директор</Badge></div>
      {!data.tasks.some(t => t.item.requirement_id === item.requirement_id && t.status === "ANSWERED") &&
        <button className="btn btn-secondary" disabled={action.busy} onClick={() => request(item)}>Запросить у директора</button>}
    </article>)}
    {data.tasks.length > 0 && <div className="collection-requests"><h3>Дозапросы</h3>
      {data.tasks.map(task => <article className="agency-bank-answer" key={task.item.requirement_id}>
        <header className="collection-task-heading"><strong>{itemName(task.item)}</strong>
          <Badge tone={task.status === "ANSWERED" ? "success" : "attention"}>{task.status === "ANSWERED" ? "Ответ получен" : "Ожидаем ответ"}</Badge>
        </header>
        <p className="muted">{task.recipient === "BORROWER_DIRECT" ? "Директор" : task.recipient === "ASSIGNED_AGENT" ? "Назначенный агент" : "Уточняется получатель"}</p>
        {task.document && <DownloadDocument audience="bank" applicationId={id} document={task.document} />}
        {task.text && <p>{task.text.value}</p>}
        {task.status === "ANSWERED" && <button className="btn btn-secondary" disabled={action.busy} onClick={() => request(task.item)}>Запросить исправление</button>}
      </article>)}
    </div>}
    <ExtraRequest options={data.collection_options ?? data.request_from_client} busy={action.busy} send={request} />
    <ErrorNote error={action.error} />
  </section>;
}
