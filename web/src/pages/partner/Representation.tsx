import { useState } from "react";
import { ErrorNote, useAction } from "../../components/ui";
import { usePartnerWrite } from "./api";

export function RepresentationRegistration() {
  const [pdf, setPDF] = useState<File>();
  const [saved, setSaved] = useState(false);
  const [documentId] = useState(() => crypto.randomUUID());
  const [verified, setVerified] = useState(false);
  const write = usePartnerWrite();
  const action = useAction();
  return <details className="panel"><summary>Документальное представительство агентства</summary>
    <p>Зарегистрируйте проверенный подписанный документ, который разрешает агентству подготовить и отправить заявку, отвечать банку и принимать или отклонять предложения. Подпись кредитных документов остаётся за клиентом.</p>
    <form onSubmit={event => {event.preventDefault(); const form = new FormData(event.currentTarget); void action.run(async () => {
      if (!pdf || !verified) return;
      const bytes = new Uint8Array(await pdf.arrayBuffer());
      let binary = ""; for (const byte of bytes) binary += String.fromCharCode(byte);
      await write("/backoffice/agent-representations", {
        id: documentId, org_id: form.get("org"), representative_user_id: form.get("representative"), partner_id: form.get("partner"),
        ...(form.get("case") ? {case_id: form.get("case")} : {}), evidence_pdf: btoa(binary), evidence_reference: form.get("reference"),
        expires_at: new Date(String(form.get("expires"))).toISOString(),
        allowed_items: String(form.get("items")).split("\n").map(v => v.trim()).filter(Boolean),
      }); setSaved(true);
    }); }}>
      <label>Организация заёмщика<input name="org" required placeholder="Идентификатор организации" /></label>
      <label>Проверенный представитель<input name="representative" required placeholder="Идентификатор представителя" /></label>
      <label>Агентство<input name="partner" required placeholder="Идентификатор агентства" /></label>
      <label>Ограничить одним делом<input name="case" placeholder="Идентификатор дела (необязательно)" /></label>
      <label>Реквизиты документа<input name="reference" required maxLength={1000} /></label>
      <label>Действует до<input name="expires" required type="datetime-local" /></label>
      <label>Разрешённые позиции, по одной в строке<textarea name="items" /></label>
      <label>Подписанный документ PDF<input type="file" required accept="application/pdf" onChange={event => setPDF(event.target.files?.[0])} /></label>
      <label><input type="checkbox" required checked={verified} onChange={event => setVerified(event.target.checked)} />Проверены подпись, полномочия представителя и перечисленный объём действий агентства</label>
      <button className="btn btn-primary" disabled={action.busy || !pdf || !verified || saved}>Зарегистрировать основание</button>
    </form>
    {saved && <p role="status">Документальное основание зарегистрировано.</p>}
    <ErrorNote error={action.error} />
  </details>;
}
