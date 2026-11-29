import "./bankPanels.css";
import { AttachmentRegister } from "../../components/AttachmentRegister";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import { money, months } from "../../lib/format";
import { purposeLabel } from "../../lib/labels";
import { DocumentViewer } from "../../components/DocumentViewer";
import { Dl, ErrorNote, Loading, useAction } from "../../components/ui";
import { itemName, partnerFile, type Schema, usePartnerRead, usePartnerWrite } from "./api";

export function Invitation() {
  const { id } = useParams();
  const navigate = useNavigate();
  const [token] = useState(() => window.location.hash.slice(1));
  const action = useAction();
  const write = usePartnerWrite();
  const path = "/client/partner-invitations/" + id;
  const review = usePartnerRead<Schema["BorrowerReview"]>(id ? path : undefined, false, !!id);
  const draft = review.data?.dossier.draft;
  const product = usePartnerRead<{ name: string }>(draft?.product_id ? "/client/products/" + draft.product_id : undefined);
  if (!id) return <section className="panel agency-bank-panel"><h1>Приглашение от агентства</h1>
    {token ? <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(async () => {
      const v = await write<Schema["BorrowerReview"]>("/client/partner-invitations/resolve", { invitation_token: token });
      navigate("/cabinet/partner-invitation/" + v.invitation.id, { replace: true });
    })}>Проверить приглашение</button> : <p>Откройте полную ссылку, полученную от агента.</p>}
    <ErrorNote error={action.error} /></section>;
  const data = review.data;
  if (!data) return review.error ? <ErrorNote error={review.error} /> : <Loading />;
  const direct = data.dossier.draft.request_from_client ?? [];
  const inv = data.invitation;
  const fields = data.dossier.draft.fields;
  const terms: [string, string][] = [
    ["Выбранный продукт", `${product.data?.name ?? draft?.product_id ?? "—"} · версия ${draft?.product_version ?? "—"}`],
  ];
  if (fields?.amount) terms.push(["Запрашиваемая сумма", money(fields.amount)]);
  if (fields?.term_months) terms.push(["Срок", months(fields.term_months)]);
  if (fields?.purpose) terms.push(["Цель", purposeLabel[fields.purpose]]);
  if (fields?.purpose_description) terms.push(["На что потратить", fields.purpose_description]);
  return <section className="panel agency-bank-panel"><h1>Папка для {data.company_name}</h1>
    <p>ИНН {data.inn} · {data.partner_name} · {data.originator_name} · Версия {inv.dossier_version}</p>
    <Dl items={terms} />
    <AttachmentRegister label="Файлы папки">{data.dossier.documents.map(d => <li key={d.id}><DocumentViewer name={d.file_name} contentType={d.content_type} load={download => partnerFile(path + "/documents/" + d.id, download)} /></li>)}</AttachmentRegister>
    <h2>Только для банка</h2>{direct.length ? direct.map(v => <p key={v.requirement_id}>{itemName(v)}</p>) : <p>Отдельные позиции не указаны.</p>}
    {inv.status === "PENDING" && <p>Заявку готовит и отправляет уполномоченный агент. Подтверждать передачу папки не требуется. После отправки здесь появится переход к заявке, приватным запросам банка и документам.</p>}
    {inv.status === "LINKING" && <p role="status">Создаём заявку в вашем кабинете…</p>}
    {inv.link && <Link to={"/cabinet/applications/" + inv.link.application_id}>Открыть заявку и запросы банка</Link>}
    {["DECLINED","CHANGES_REQUESTED","REVOKED","EXPIRED"].includes(inv.status) && <p>Приглашение закрыто. {inv.comment}</p>}
    <ErrorNote error={action.error} /></section>;
}
