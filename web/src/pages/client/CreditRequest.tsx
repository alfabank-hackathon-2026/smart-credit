import { useState } from "react";
import type { components } from "../../api/generated/client";
import { DocumentSlot, MoneyInput } from "../../components/inputs";
import { Field, Select } from "../../components/ui";
import { securityKindLabel } from "./CreditTerms";

type Schemas = components["schemas"];
type Request = Schemas["CreditRequest"];
type Security = Schemas["SecuritySubmission"];
const documentTypes = { GUARANTEE: "GUARANTEE_AGREEMENT", COLLATERAL: "COLLATERAL_DOCUMENT" } as const;

export function CreditRequestEditor({ product, request, documents, applicationId, onChange, onUploaded, beforeUpload }: {
  product: Schemas["Product"] | null;
  request?: Request;
  documents: Schemas["DocumentMetadata"][];
  applicationId: string;
  onChange: (request: Request) => void;
  onUploaded: (document: Schemas["DocumentMetadata"]) => void;
  beforeUpload: () => Promise<boolean>;
}) {
  const [value, setValue] = useState<Request>(() => request ?? { financing_mode: "SINGLE", securities: [] });
  function update(next: Request) { setValue(next); onChange(next); }
  function security(index: number, patch: Partial<Security>) {
    update({ ...value, securities: value.securities.map((item, i) => i === index ? { ...item, ...patch } : item) });
  }
  const modes = product?.financing_modes ?? ["SINGLE"];
  const kinds = product?.security_kinds ?? [];
  return <fieldset className="draft-step"><legend>Режим финансирования и обеспечение</legend>
    <Field label="Режим" htmlFor="financing-mode"><Select id="financing-mode" value={value.financing_mode} onChange={(e) => update({ ...value, financing_mode: e.target.value as Request["financing_mode"] })}>
      {modes.map((mode) => <option key={mode} value={mode}>{mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия"}</option>)}
    </Select></Field>
    {value.financing_mode === "NON_REVOLVING_LINE" && <p>Банк утверждает окончательный лимит и срок выборки в предложении. Погашение не восстанавливает лимит.</p>}
    {value.securities.map((item, index) => <div className="panel" key={index}>
      <h3>{securityKindLabel[item.kind]}</h3>
      <Field label="Обеспечивающая сторона" htmlFor={`security-provider-${index}`}><input id={`security-provider-${index}`} value={item.provider_name} maxLength={300} onChange={(e) => security(index, { provider_name: e.target.value })} /></Field>
      <Field label="ИНН, при наличии" htmlFor={`security-inn-${index}`}><input id={`security-inn-${index}`} value={item.provider_inn ?? ""} inputMode="numeric" onChange={(e) => security(index, { provider_inn: e.target.value || undefined })} /></Field>
      <Field label="Описание обеспечения" htmlFor={`security-description-${index}`}><textarea id={`security-description-${index}`} value={item.description} maxLength={2000} onChange={(e) => security(index, { description: e.target.value })} /></Field>
      <Field label="Сумма покрытия, ₽ (необязательно)" htmlFor={`security-coverage-${index}`}><MoneyInput id={`security-coverage-${index}`} value={item.coverage_amount?.amount_kopecks} onChange={(amount) => security(index, { coverage_amount: amount == null ? undefined : { amount_kopecks: amount, currency: "RUB" } })} /></Field>
      <fieldset className="field"><legend>Документы обеспечения</legend>{documents.filter((d) => d.document_type === documentTypes[item.kind]).map((document) => <label className="check" key={document.id}><input type="checkbox" checked={item.document_ids.includes(document.id)} onChange={(e) => security(index, { document_ids: e.target.checked ? [...item.document_ids, document.id] : item.document_ids.filter((id) => id !== document.id) })} />{document.file_name}</label>)}</fieldset>
      <DocumentSlot documents={documents} enabled applicationId={applicationId} type={documentTypes[item.kind]} beforeUpload={beforeUpload} onUploaded={(document) => { onUploaded(document); security(index, { document_ids: [...item.document_ids, document.id] }); }} />
      <button type="button" className="btn btn-quiet" onClick={() => update({ ...value, securities: value.securities.filter((_, i) => i !== index) })}>Убрать обеспечение</button>
    </div>)}
    <div className="form-actions">{kinds.map((kind) => <button key={kind} type="button" className="btn btn-secondary" onClick={() => update({ ...value, securities: [...value.securities, { kind, provider_name: "", description: "", document_ids: [] }] })}>Добавить: {securityKindLabel[kind]}</button>)}</div>
    <p>Проверку обеспечения выполняет банк. Наличие документа само по себе не означает одобрение.</p>
  </fieldset>;
}
