import { AttachmentRegister } from "../../components/AttachmentRegister";
import { RepresentationRegistration } from "./Representation";
import { useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { DownloadDocument } from "../../components/inputs";
import { ErrorNote, Loading, useAction } from "../../components/ui";
import type { components } from "../../api/generated/agent-origination";
import { itemName, type Schema, usePartnerRead, usePartnerWrite } from "./api";

export function IntakeQueue() {
  const [cursor, setCursor] = useState("");
  const { search } = useLocation();
  const list = usePartnerRead<components["schemas"]["BankPartnerIntakePage"]>("/backoffice/partner-intakes?limit=30" + (cursor ? "&cursor=" + encodeURIComponent(cursor) : ""), false, true);
  return <><RepresentationRegistration /><section className="panel"><h2>Папки до подачи заявки</h2>
    <ErrorNote error={list.error} onRetry={list.reload} />
    {list.data && !list.data.items.length && <p>Новых папок нет.</p>}
    {list.data?.items.map(v => <p key={v.application_id}><Link to={{ pathname: `/bank/intakes/${v.application_id}`, search }}>Папка {v.application_id}</Link> · Версия {v.dossier_version}</p>)}
    {list.data?.next_cursor && <button className="btn" onClick={() => setCursor(list.data?.next_cursor ?? "")}>Следующая страница</button>}
    {cursor && <button className="btn" onClick={() => setCursor("")}>В начало</button>}
  </section></>;
}

function ExtraRequest({ options, send, busy }: {
  options: Schema["CollectionItemSpec"][];
  send: (item: Schema["CollectionItemSpec"]) => void;
  busy: boolean;
}) {
  const [selected, setSelected] = useState("");
  const current = options.find(option => option.requirement_id === selected) ?? options[0];
  if (!current) return null;
  return <form onSubmit={event => { event.preventDefault(); send(current); }}>
    <label>Дополнительная позиция <select value={current.requirement_id} onChange={event => setSelected(event.target.value)}>
      {options.map(option => <option key={option.requirement_id} value={option.requirement_id}>{itemName(option)}</option>)}
    </select></label>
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
  return <section className="panel"><h2>Папка заёмщика · версия {data.dossier_version}</h2>
    {data.supplied_documents.length ? <AttachmentRegister label="Файлы папки">{data.supplied_documents.map(d => <li key={d.id}><DownloadDocument audience="bank" applicationId={id} document={d} /></li>)}</AttachmentRegister> : <p>Агент передал папку без файлов.</p>}
    {data.request_from_client.map(v => <p key={v.requirement_id}>{itemName(v)} · Только директор
      {!data.tasks.some(t => t.item.requirement_id === v.requirement_id && t.status === "ANSWERED") && <button className="btn" disabled={action.busy} onClick={() => request(v)}>Запросить у директора</button>}</p>)}
    <h3>Дозапросы</h3>{data.tasks.map(t => <article key={t.item.requirement_id}>
      <strong>{itemName(t.item)}</strong><p>{t.recipient === "BORROWER_DIRECT" ? "Директор" : t.recipient === "ASSIGNED_AGENT" ? "Назначенный агент" : "Уточняется получатель"} · {t.status === "ANSWERED" ? "Ответ получен" : "Ожидаем ответ"}</p>
      {t.document && <DownloadDocument audience="bank" applicationId={id} document={t.document} />}
      {t.text && <p>{t.text.value}</p>}
      {t.status === "ANSWERED" && <button className="btn" disabled={action.busy} onClick={() => request(t.item)}>Запросить исправление</button>}
    </article>)}
    {<ExtraRequest options={data.collection_options ?? data.request_from_client} busy={action.busy} send={request} />}<ErrorNote error={action.error} />
  </section>;
}
