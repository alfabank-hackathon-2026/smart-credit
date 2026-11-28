import { useRef, useState } from "react";
import type { components } from "../../api/generated/client";
import { BoundedInput, DocumentSlot, MoneyInput } from "../../components/inputs";
import { Field, Select } from "../../components/ui";
import { isBoundedText, limitCodePoints } from "../../lib/applicationValidation";
import { moneyInputIssueMessage, type MoneyInputIssue } from "../../lib/format";
import { securityKindLabel } from "./CreditTerms";

type Schemas = components["schemas"];
type Request = Schemas["CreditRequest"];
type Security = Schemas["SecuritySubmission"];
type SecurityRow = { key: number; item: Security; coverageIssue?: MoneyInputIssue };
type Editor = { mode: Request["financing_mode"]; rows: SecurityRow[] };
const documentTypes = { GUARANTEE: "GUARANTEE_AGREEMENT", COLLATERAL: "COLLATERAL_DOCUMENT" } as const;
const nameLimit = 300;
const descriptionLimit = 1000;

function fieldErrors({ item, coverageIssue }: SecurityRow) {
  return {
    provider: !item.provider_name.trim() ? "Укажите обеспечивающую сторону." : !isBoundedText(item.provider_name, nameLimit) ? "Проверьте название стороны." : null,
    inn: item.provider_inn && !/^(?:\d{10}|\d{12})$/.test(item.provider_inn) ? "ИНН должен содержать 10 или 12 цифр." : null,
    description: !item.description.trim() ? "Опишите обеспечение." : !isBoundedText(item.description, descriptionLimit) ? "Проверьте описание обеспечения." : null,
    coverage: coverageIssue ? moneyInputIssueMessage(coverageIssue) : null,
  };
}

export function securitySubmitHint(request: Request | undefined, fieldsValid = true) {
  if (!fieldsValid) return "Проверьте поля обеспечения.";
  if (request?.securities.some(item => !item.document_ids.length)) return "Приложите документ по каждому обеспечению.";
  return null;
}

type UploadProps = { applicationId: string; onUploaded: (document: Schemas["DocumentMetadata"]) => void; beforeUpload: () => Promise<boolean> }
  | { applicationId?: never; onUploaded?: never; beforeUpload?: never };

export function CreditRequestEditor({ product, request, documents, applicationId, onChange, onUploaded, beforeUpload }: {
  product: Schemas["Product"] | null;
  request?: Request;
  documents: Schemas["DocumentMetadata"][];
  onChange: (request: Request, valid: boolean) => void;
} & UploadProps) {
  const [editor, setEditor] = useState<Editor>(() => ({
    mode: request?.financing_mode ?? product?.financing_modes?.[0] ?? "SINGLE",
    rows: (request?.securities ?? []).map((item, key) => ({ key, item })),
  }));
  const latest = useRef(editor);
  const nextKey = useRef(editor.rows.length);

  function update(next: Editor) {
    latest.current = next;
    setEditor(next);
    const valid = next.rows.every(row => !Object.values(fieldErrors(row)).some(Boolean));
    onChange({ financing_mode: next.mode, securities: next.rows.map(row => row.item) }, valid);
  }
  function edit(key: number, change: (row: SecurityRow) => SecurityRow) {
    const current = latest.current;
    if (current.rows.some(row => row.key === key)) {
      update({ ...current, rows: current.rows.map(row => row.key === key ? change(row) : row) });
    }
  }
  const modes = product?.financing_modes?.length ? product.financing_modes : ["SINGLE" as const];
  const activeMode = modes.includes(editor.mode) ? editor.mode : modes[0];
  const kinds = product?.security_kinds ?? [];
  return <fieldset className="draft-step" id="credit-security" data-help-fields><legend>Режим финансирования и обеспечение</legend>
    <Field label="Режим" htmlFor="financing-mode"><Select id="financing-mode" value={activeMode} onChange={(e) => update({ ...editor, mode: e.target.value as Request["financing_mode"] })}>
      {modes.map((mode) => <option key={mode} value={mode}>{mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия"}</option>)}
    </Select></Field>
    {editor.mode === "NON_REVOLVING_LINE" && <p>Банк утверждает окончательный лимит и срок выборки в предложении. Погашение не восстанавливает лимит.</p>}
    {editor.rows.map(row => {
      const { key, item } = row;
      const errors = fieldErrors(row);
      function patch(fields: Partial<Security>) { edit(key, old => ({ ...old, item: { ...old.item, ...fields } })); }
      return <div className="panel" key={key}>
        <h3>{securityKindLabel[item.kind]}</h3>
        <Field label="Обеспечивающая сторона" htmlFor={`security-provider-${key}`} error={errors.provider}>
          <input id={`security-provider-${key}`} value={item.provider_name} maxLength={nameLimit * 2} onChange={e => patch({ provider_name: limitCodePoints(e.target.value, nameLimit) })} />
        </Field>
        <Field label="ИНН, при наличии" htmlFor={`security-inn-${key}`} error={errors.inn}>
          <BoundedInput id={`security-inn-${key}`} value={item.provider_inn ?? ""} inputMode="numeric" digitsOnly limit={12} onChange={e => patch({ provider_inn: e.target.value || undefined })} />
        </Field>
        <Field label="Описание обеспечения" htmlFor={`security-description-${key}`} error={errors.description} hint={`${[...item.description].length} из ${descriptionLimit} символов`}>
          <textarea id={`security-description-${key}`} value={item.description} maxLength={descriptionLimit * 2} onChange={e => patch({ description: limitCodePoints(e.target.value, descriptionLimit) })} />
        </Field>
        <Field label="Сумма покрытия, ₽ (необязательно)" htmlFor={`security-coverage-${key}`} error={errors.coverage}>
          <MoneyInput id={`security-coverage-${key}`} value={item.coverage_amount?.amount_kopecks} invalid={!!errors.coverage}
            onChange={(amount, coverageIssue) => edit(key, old => ({
              ...old, coverageIssue, item: amount === null ? old.item : { ...old.item, coverage_amount: amount === undefined ? undefined : { amount_kopecks: amount, currency: "RUB" } },
            }))} />
        </Field>
        <fieldset className="field"><legend>Документы обеспечения</legend>{documents.filter(d => d.document_type === documentTypes[item.kind]).map(document =>
          <label className="check" key={document.id}><input type="checkbox" checked={item.document_ids.includes(document.id)} onChange={e => patch({
            document_ids: e.target.checked ? [...item.document_ids, document.id] : item.document_ids.filter(id => id !== document.id),
          })} />{document.file_name}</label>)}
          {item.document_ids.some(id => !documents.some(document => document.id === id)) &&
            <button type="button" className="btn btn-quiet" onClick={() => patch({
              document_ids: item.document_ids.filter(id => documents.some(document => document.id === id)),
            })}>Убрать недоступные документы обеспечения</button>}
        </fieldset>
        {applicationId && <DocumentSlot documents={documents} enabled applicationId={applicationId} type={documentTypes[item.kind]} beforeUpload={beforeUpload} onUploaded={document => {
          onUploaded(document);
          edit(key, old => ({ ...old, item: { ...old.item, document_ids: [...new Set([...old.item.document_ids, document.id])] } }));
        }} />}
        <button type="button" className="btn btn-quiet" onClick={() => update({ ...editor, rows: editor.rows.filter(r => r.key !== key) })}>Убрать обеспечение</button>
      </div>;
    })}
    <div className="form-actions">{kinds.map(kind => <button key={kind} type="button" className="btn btn-secondary" onClick={() => update({
      ...editor, rows: [...editor.rows, { key: nextKey.current++, item: { kind, provider_name: "", description: "", document_ids: [] } }],
    })}>Добавить: {securityKindLabel[kind]}</button>)}</div>
    <p>Обеспечение проверит банк.</p>
  </fieldset>;
}
