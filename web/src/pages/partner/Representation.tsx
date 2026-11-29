import { type FormEvent, useState } from "react";
import { CabinetIcon } from "../../components/CabinetIcon";
import { FilePicker } from "../../components/FilePicker";
import { ErrorNote, useAction } from "../../components/ui";
import { usePartnerWrite } from "./api";

export function RepresentationRegistration() {
  const [pdf, setPDF] = useState<File>();
  const [saved, setSaved] = useState(false);
  const [documentId] = useState(() => crypto.randomUUID());
  const [verified, setVerified] = useState(false);
  const write = usePartnerWrite();
  const action = useAction();
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!pdf || !verified || saved || action.busy) return;
    const form = new FormData(event.currentTarget);
    void action.run(async () => {
      const bytes = new Uint8Array(await pdf.arrayBuffer());
      let binary = "";
      for (const byte of bytes) binary += String.fromCharCode(byte);
      await write("/backoffice/agent-representations", {
        id: documentId, org_id: form.get("org"), representative_user_id: form.get("representative"), partner_id: form.get("partner"),
        ...(form.get("case") ? { case_id: form.get("case") } : {}), evidence_pdf: btoa(binary), evidence_reference: form.get("reference"),
        expires_at: new Date(String(form.get("expires"))).toISOString(),
        allowed_items: String(form.get("items")).split("\n").map(v => v.trim()).filter(Boolean),
      });
      setSaved(true);
    });
  }

  return <details className="panel representation">
    <summary><span className="representation-icon"><CabinetIcon icon="document" /></span><strong>Полномочия агентства</strong></summary>
    <form className="representation-form" onSubmit={submit}>
      <p className="muted">Укажите, кого представляет агентство и какие действия разрешены подписанным документом. Кредитный договор подписывает клиент.</p>
      <fieldset disabled={saved || action.busy}>
        <legend>Участники и дело</legend>
        <div className="representation-fields">
          <label className="field">Организация заёмщика<input name="org" required placeholder="Идентификатор организации" /></label>
          <label className="field">Проверенный представитель<input name="representative" required placeholder="Идентификатор представителя" /></label>
          <label className="field">Агентство<input name="partner" required placeholder="Идентификатор агентства" /></label>
          <label className="field">Дело (необязательно)<input name="case" placeholder="Идентификатор дела" aria-describedby="representation-case-hint" />
            <small id="representation-case-hint" className="field-hint">Укажите дело, если полномочия ограничены одной заявкой.</small></label>
        </div>
      </fieldset>
      <fieldset disabled={saved || action.busy}>
        <legend>Документ и полномочия</legend>
        <div className="representation-fields">
          <label className="field">Реквизиты документа<input name="reference" required maxLength={1000} placeholder="Название, номер и дата" /></label>
          <label className="field">Действует до<input name="expires" required type="datetime-local" /></label>
          <label className="field">Разрешённые позиции<textarea name="items" rows={2} aria-describedby="representation-items-hint" />
            <small className="field-hint" id="representation-items-hint">Каждая позиция с новой строки.</small></label>
          <div className="field"><label htmlFor="representation-pdf">Подписанный документ (PDF)</label>
            <FilePicker id="representation-pdf" required accept="application/pdf" fileName={pdf?.name}
              onChange={event => setPDF(event.target.files?.[0])} />
          </div>
        </div>
      </fieldset>
      <div className="representation-actions">
        <label className="check"><input type="checkbox" required checked={verified} disabled={saved || action.busy} onChange={event => setVerified(event.target.checked)} />
          <span>Подтверждаю, что подпись, полномочия представителя и перечень разрешённых действий агентства проверены.</span></label>
        <ErrorNote error={action.error} />
        {saved ? <p className="saved" role="status">Документальное основание зарегистрировано.</p> :
          <button className="btn btn-primary" disabled={action.busy || !pdf || !verified}>Зарегистрировать основание</button>}
      </div>
    </form>
  </details>;
}
