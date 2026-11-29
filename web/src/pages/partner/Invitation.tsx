import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { money, months } from "../../lib/format";
import { purposeLabel } from "../../lib/labels";
import { DocumentViewer } from "../../components/DocumentViewer";
import { ErrorNote, Loading, useAction } from "../../components/ui";
import { itemName, partnerFile, type Schema, usePartnerRead, usePartnerWrite } from "./api";

export function Invitation() {
  const { id } = useParams();
  const navigate = useNavigate();
  const [token] = useState(() => window.location.hash.slice(1));
  const [allowed, setAllowed] = useState<string[]>([]);
  const [comment, setComment] = useState("");
  const action = useAction();
  const write = usePartnerWrite();
  const path = "/client/partner-invitations/" + id;
  const review = usePartnerRead<Schema["BorrowerReview"]>(id ? path : undefined, false, !!id);
  const draft = review.data?.dossier.draft;
  const product = usePartnerRead<{ name: string }>(draft?.product_id ? "/client/products/" + draft.product_id : undefined);
  if (!id) return <section className="panel"><h1>Приглашение от агентства</h1>
    {token ? <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(async () => {
      const v = await write<Schema["BorrowerReview"]>("/client/partner-invitations/resolve", { invitation_token: token });
      navigate("/cabinet/partner-invitation/" + v.invitation.id, { replace: true });
    })}>Проверить приглашение</button> : <p>Откройте полную ссылку, полученную от агента.</p>}
    <ErrorNote error={action.error} /></section>;
  const data = review.data;
  if (!data) return review.error ? <ErrorNote error={review.error} /> : <Loading />;
  const direct = data.dossier.draft.request_from_client ?? [];
  const inv = data.invitation;
  async function decide(kind: "REQUEST_CHANGES" | "CONFIRM" | "DECLINE") {
    await write(path + "/decision", { action: kind, dossier_version: inv.dossier_version, ...(kind === "CONFIRM" ? { consent_version: data!.consent_version, agent_allowed_items: allowed } : kind === "REQUEST_CHANGES" ? {comment} : {}) }, inv.version);
    await review.reload();
  }
  return <section className="panel"><h1>Папка для {data.company_name}</h1>
    <p>ИНН {data.inn} · {data.partner_name} · {data.originator_name} · Версия {inv.dossier_version}</p>
    <dl><dt>Выбранный продукт</dt><dd>{product.data?.name ?? draft?.product_id} · версия {draft?.product_version}</dd>
      {draft?.fields?.amount && <><dt>Запрашиваемая сумма</dt><dd>{money(draft.fields.amount)}</dd></>}
      {draft?.fields?.term_months && <><dt>Срок</dt><dd>{months(draft.fields.term_months)}</dd></>}
      {draft?.fields?.purpose && <><dt>Цель</dt><dd>{purposeLabel[draft.fields.purpose]}</dd></>}
      {draft?.fields?.purpose_description && <><dt>Описание цели</dt><dd>{draft.fields.purpose_description}</dd></>}
    </dl>
    {data.dossier.documents.map(d => <div key={d.id}><DocumentViewer name={d.file_name} contentType={d.content_type} load={download => partnerFile(path + "/documents/" + d.id, download)} /></div>)}
    <h2>Только для банка</h2>{direct.length ? direct.map(v => <p key={v.requirement_id}>{itemName(v)}</p>) : <p>Отдельные позиции не указаны.</p>}
    {inv.status === "PENDING" && <>
      <fieldset><legend>По каким позициям агент может помочь</legend>
        {data.dossier.collection_options.filter(o => !direct.some(d => d.requirement_id === o.item.requirement_id)).map(({item,label}) =>
          <label key={item.requirement_id}><input type="checkbox" checked={allowed.includes(item.requirement_id)} onChange={e => setAllowed(e.target.checked ? [...allowed,item.requirement_id] : allowed.filter(v => v !== item.requirement_id))} /> {label}</label>)}
      </fieldset><p>{data.consent_text}</p>
      <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(() => decide("CONFIRM"))}>Подтвердить и передать папку банку</button>
      <details><summary>Вернуть агенту или отклонить</summary>
        <label>Что исправить <textarea maxLength={1000} value={comment} onChange={e => setComment(e.target.value)} /></label>
        <button className="btn" disabled={!comment.trim() || action.busy} onClick={() => void action.run(() => decide("REQUEST_CHANGES"))}>Вернуть на исправление</button>
        <button className="btn" disabled={action.busy} onClick={() => void action.run(() => decide("DECLINE"))}>Отклонить приглашение</button>
      </details></>}
    {inv.status === "LINKING" && <p role="status">Создаём заявку в вашем кабинете…</p>}
    {inv.link && <Link to={"/cabinet/applications/" + inv.link.application_id}>Открыть заявку и запросы банка</Link>}
    {["DECLINED","CHANGES_REQUESTED","REVOKED","EXPIRED"].includes(inv.status) && <p>Приглашение закрыто. {inv.comment}</p>}
    <ErrorNote error={action.error} /></section>;
}
