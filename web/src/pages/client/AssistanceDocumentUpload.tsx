import { uploadPeriodFits } from "../../lib/applicationValidation";
import { useRef, useState } from "react";
import { workflowApi } from "../../api/http";
import type { components } from "../../api/generated/assistance-workflow";
import { ApiError, call } from "../../api/problem";
import { DOCUMENT_ACCEPT, documentMetadataError } from "../../assistance/documentUpload";
import { ErrorNote, Field, Select, useAction } from "../../components/ui";
import { FilePicker } from "../../components/FilePicker";
import { documentLabel } from "../../lib/labels";
import { useIntents, uuid } from "../../lib/util";

type S = components["schemas"];
type Workspace = S["Workspace"];

export function AssistanceDocumentUpload({ id, workspace: w, reload, disabled }: { id: string; workspace: Workspace; reload: () => Promise<void>; disabled: boolean }) {
  const app = w.application!;
  const product = w.products.find(product => product.id === app.product_id);
  const requirements = (app.status === "NEEDS_INFO" ? app.info_request?.requirements : app.requirements_plan?.items)
    ?.filter(item => item.kind === "DOCUMENT") ?? [];
  const securityTypes = (product?.security_kinds ?? []).map(kind => kind === "GUARANTEE" ? "GUARANTEE_AGREEMENT" as const : "COLLATERAL_DOCUMENT" as const);
  const plainTypes = [...new Set([...(product?.required_document_types ?? []), ...(app.info_request?.required_document_types ?? []), ...securityTypes])];
  const [choice, setChoice] = useState(requirements[0]?.id ?? "");
  const requirement = requirements.find(item => item.id === choice) ?? (choice || !plainTypes.length ? requirements[0] : undefined);
  const types = requirement?.accepted_document_types ?? plainTypes;
  if (!requirements.length && !plainTypes.length) return null;

  return <section><h3>Подготовить документ для пакета</h3>
    <p>Неподтверждённый документ хранится 24 часа.</p>
    {!!requirements.length && <Field label="Требование" htmlFor="agent-document-requirement">
      <Select id="agent-document-requirement" value={requirement?.id ?? ""} onChange={event => setChoice(event.target.value)}>
        {requirements.map(item => <option key={item.id} value={item.id}>{item.label}</option>)}
        {plainTypes.length > 0 && <option value="">Документ без периода</option>}
      </Select>
    </Field>}
    <StageDocumentForm key={JSON.stringify([requirement?.id, requirement?.period])}
      id={id} types={types} requirement={requirement} disabled={disabled} reload={reload} />
  </section>;
}

function StageDocumentForm({ id, types, requirement, disabled, reload }: {
  id: string; types: S["DocumentType"][]; requirement?: S["Requirement"]; disabled: boolean; reload: () => Promise<void>;
}) {
  const upload = useAction();
  const intents = useIntents();
  const input = useRef<HTMLInputElement>(null);
  const [chosen, setChosen] = useState(types[0]);
  const kind = types.includes(chosen) ? chosen : types[0];
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [selected, setSelected] = useState<{ file: File; key: string }>();
  const cumulative = requirement?.code === "CASH_FLOW" && kind === "BANK_STATEMENT";
  const badPeriod = !!requirement && (!from || !to || from > to || (!!requirement.period && !uploadPeriodFits(requirement.period, from, to, cumulative)));
  const enabled = !disabled && !upload.busy && !!kind && !badPeriod && !!selected;
  return <form onSubmit={event => {
    event.preventDefault();
    if (!enabled || !selected) return;
    void upload.run(async () => {
      const invalid = documentMetadataError(selected.file);
      if (invalid) throw new ApiError(422, invalid);
      const form = new FormData();
      form.append("document_type", kind);
      if (requirement) {
        form.append("requirement_id", requirement.id);
        form.append("coverage_from", from);
        form.append("coverage_to", to);
      }
      form.append("file", selected.file);
      await intents(JSON.stringify([selected.key, kind, requirement?.id, from, to])).send(key =>
        call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/documents", {
          params: { path: { assignment_id: id }, header: { "Idempotency-Key": key } },
          body: { document_type: kind, file: selected.file as unknown as string }, bodySerializer: () => form,
        })));
      setSelected(undefined);
      setFrom("");
      setTo("");
      if (input.current) input.current.value = "";
      await reload();
    });
  }}>
    <fieldset disabled={disabled || upload.busy} className="assistance-fields">
      <Field label="Тип документа" htmlFor="agent-document-type"><Select id="agent-document-type" value={kind ?? ""} onChange={e => setChosen(e.target.value as typeof chosen)}>
        {types.map(type => <option key={type} value={type}>{documentLabel[type]}</option>)}
      </Select></Field>
      {requirement && <>
        <Field label="Период с" htmlFor="agent-document-from"><input type="date" id="agent-document-from" value={from} max={to || undefined} required onChange={e => setFrom(e.target.value)} /></Field>
        <Field label="Период по" htmlFor="agent-document-to"><input type="date" id="agent-document-to" value={to} min={from || undefined} required onChange={e => setTo(e.target.value)} /></Field>
        {requirement.period && <p className="field-hint">Укажите фактические даты файла. Банк запросил период {requirement.period.from} — {requirement.period.to}.{cumulative && " Можно приложить несколько выписок за соседние периоды."}</p>}
      </>}
      <Field label="Файл документа" htmlFor="agent-document-file" hint="До 5 МиБ">
        <FilePicker ref={input} id="agent-document-file" fileName={selected?.file.name} accept={DOCUMENT_ACCEPT} onChange={event => {
          const file = event.target.files?.[0];
          setSelected(file ? { file, key: uuid() } : undefined);
          upload.setError(null);
        }} />
      </Field>
      <ErrorNote error={upload.error} />
      <button className="btn btn-secondary" disabled={!enabled}>Загрузить для подтверждения клиентом</button>
    </fieldset>
  </form>;
}
