import { useState } from "react";
import type { DocumentType, InfoField, PurposeTag } from "../../api/types";
import type { AssistanceApplication, AssistanceCase, ChangeSet, PackagePatch } from "../../assistance/model";
import { demoAssistance } from "../../assistance/useDemo";
import { MoneyInput } from "../../components/inputs";
import { Badge, ErrorNote, Field, Select, useAction } from "../../components/ui";
import { limitCodePoints, PURPOSE_DESCRIPTION_MAX, validateInfoValue, validatePurposeDescription } from "../../lib/applicationValidation";
import { documentLabel, infoFieldLabel, purposeLabel, purposeOrder } from "../../lib/labels";

const FIELD_KEYS = {
  APPLICATION_AMOUNT: "amountKopecks",
  APPLICATION_TERM_MONTHS: "termMonths",
  APPLICATION_PURPOSE: "purpose",
  COMPANY_REVENUE_12M: "revenueKopecks",
  COMPANY_PROFIT_12M: "profitKopecks",
  COMPANY_OBLIGATIONS: "obligationsKopecks",
} satisfies Record<InfoField, keyof PackagePatch>;

const DRAFT_FIELDS = Object.keys(FIELD_KEYS) as InfoField[];
const ACCEPTED_FILES = ".pdf,.png,.jpg,.jpeg,.xlsx,.xls,.csv,.txt,.doc,.docx";

type FieldValue = PackagePatch[keyof PackagePatch] | null;
type Values = Partial<Record<InfoField, FieldValue>>;

function applicationValues(application: AssistanceApplication): PackagePatch {
  return {
    amountKopecks: application.form?.amount?.amount_kopecks,
    termMonths: application.form?.term_months,
    purpose: application.form?.purpose,
    purposeDescription: application.form?.purpose_description,
    ...application.profile,
  };
}

function currentDraft(item: AssistanceCase, application: AssistanceApplication) {
  const changeSet = item.changeSet;
  if (changeSet?.status !== "DRAFT" || changeSet.applicationVersion !== application.version) return undefined;
  return changeSet;
}

function PackageFiles({ files }: { files: ChangeSet["documents"] }) {
  return files.length > 0 && (
    <ul className="agent-list">
      {files.map((document) => <li key={document.id}>{documentLabel[document.document_type]} · {document.file_name}</li>)}
    </ul>
  );
}

function ProposedField({ name, value, setValue, error, disabled }: {
  name: InfoField;
  value: FieldValue;
  setValue: (value: FieldValue) => void;
  error: string | null;
  disabled: boolean;
}) {
  const id = "agent-package-" + name;
  return (
    <Field label={infoFieldLabel[name]} htmlFor={id} error={error}>
      {name === "APPLICATION_PURPOSE" ? (
        <Select id={id} value={value ?? ""} aria-invalid={Boolean(error)} disabled={disabled} onChange={(event) => setValue(purposeOrder.find((purpose) => purpose === event.target.value))}>
          <option value="">Выберите цель</option>
          {purposeOrder.map((entry) => <option key={entry} value={entry}>{purposeLabel[entry]}</option>)}
        </Select>
      ) : name === "APPLICATION_TERM_MONTHS" ? (
        <input
          id={id}
          type="number"
          min={1}
          max={2147483647}
          step={1}
          value={(value as number) ?? ""}
          disabled={disabled}
          aria-invalid={Boolean(error)}
          onChange={(event) => setValue(event.target.value === "" ? undefined : Number(event.target.value))}
        />
      ) : (
        <MoneyInput id={id} value={typeof value === "number" ? value : undefined} onChange={setValue} allowNegative={name === "COMPANY_PROFIT_12M"} invalid={Boolean(error)} disabled={disabled} />
      )}
    </Field>
  );
}

export function PackageEditor({ item, application, refresh }: { item: AssistanceCase; application: AssistanceApplication; refresh: () => void }) {
  const changeSet = item.changeSet;
  const draft = currentDraft(item, application);
  const waiting = changeSet?.status === "AWAITING_CLIENT" && changeSet.applicationVersion === application.version;
  const stale = changeSet?.status === "STALE" || (changeSet?.status === "AWAITING_CLIENT" && !waiting);
  const request = application.status === "NEEDS_INFO" ? application.infoRequest : undefined;
  const requestedFields = request?.fields ?? DRAFT_FIELDS;
  const types = request?.documentTypes ?? application.documentTypes;
  const before = applicationValues(application);
  const [values, setValues] = useState<Values>(() => {
    const initial = { ...before, ...draft?.patch };
    return Object.fromEntries(requestedFields.map((name) => [name, initial[FIELD_KEYS[name]]]));
  });
  const [description, setDescription] = useState(draft?.patch.purposeDescription ?? before.purposeDescription ?? "");
  const [attempted, setAttempted] = useState(false);
  const [notice, setNotice] = useState("");
  const save = useAction();

  const files = draft?.documents ?? [];
  const includesPurpose = requestedFields.includes("APPLICATION_PURPOSE");
  const purpose = values.APPLICATION_PURPOSE as PurposeTag | undefined;
  const descriptionError = includesPurpose ? validatePurposeDescription(purpose, description) : null;
  const errors = requestedFields.map((name) => {
    const value = values[name];
    return value !== undefined || request ? validateInfoValue(name, value) : null;
  });
  const malformed = errors.some((error, index) => error && values[requestedFields[index]] !== undefined);
  const patch = Object.fromEntries(requestedFields.flatMap((name) => {
    const value = values[name];
    const key = FIELD_KEYS[name];
    return value !== undefined && value !== null && (request || value !== before[key]) ? [[key, value]] : [];
  })) as PackagePatch;
  if (includesPurpose && (request || description !== (before.purposeDescription ?? ""))) patch.purposeDescription = description;
  const missingFiles = (request?.documentTypes ?? []).filter((type) =>
    !files.some((file) => file.document_type === type) && !application.documents.some((file) => file.document_type === type),
  );
  const packageHasContent = Object.keys(patch).length > 0 || files.length > 0;

  async function persist(publish: boolean) {
    setAttempted(publish);
    if (malformed || (publish && (errors.some(Boolean) || descriptionError || missingFiles.length || (!request && !packageHasContent)))) return;
    await save.run(async () => {
      try {
        await demoAssistance.savePackage(item.id, application.version, patch, publish, changeSet?.version);
        setNotice(publish ? "Передано клиенту." : "Черновик сохранён.");
      } finally {
        await refresh();
      }
    });
  }

  async function upload(type: DocumentType, file: File) {
    await save.run(async () => {
      try {
        await demoAssistance.uploadPackageDocument(item.id, application.version, type, file, changeSet?.version);
        setNotice("Файл добавлен в пакет.");
      } finally {
        await refresh();
      }
    });
  }

  async function remove(documentId: string) {
    if (!draft) return;
    await save.run(async () => {
      try {
        await demoAssistance.removePackageDocument(item.id, draft.version, documentId);
        setNotice("Файл удалён из пакета.");
      } finally {
        await refresh();
      }
    });
  }

  return (
    <section className="panel agent-section">
      <div className="agent-case-heading">
        <h2>{request ? "Ответ на запрос банка" : "Изменения к заявке"}</h2>
        {waiting && <Badge tone="progress">Ждёт клиента</Badge>}
      </div>
      {request && <blockquote className="agent-user-text">{request.message}</blockquote>}
      {waiting && changeSet ? (
        <>
          <p>Клиент проверяет предлагаемые изменения и файлы.</p>
          <PackageFiles files={changeSet.documents} />
        </>
      ) : (
        <>
          {stale && <p className="note" role="status">Данные заявки изменились. Проверьте новые значения и соберите пакет заново.</p>}
          {changeSet?.status === "REJECTED" && (
            <p className="note agent-user-text" role="status">Клиент вернул пакет.{changeSet.comment ? " " + changeSet.comment : " Уточните данные."}</p>
          )}
          {changeSet?.status === "APPLIED" && <p className="muted">Клиент подтвердил прошлые изменения.</p>}
          <p className="muted">{request ? "Подготовьте ответ. Клиент проверит его и отправит в банк." : "Предложенные правки появятся в заявке после подтверждения клиента."}</p>
          <form className="agent-section" onSubmit={(event) => { event.preventDefault(); void persist(true); }}>
            {requestedFields.length > 0 && (
              <div className="form-grid">
                {requestedFields.map((name, index) => (
                  <ProposedField
                    key={name}
                    name={name}
                    value={values[name]}
                    setValue={(value) => setValues((previous) => ({ ...previous, [name]: value }))}
                    error={attempted || values[name] !== undefined ? errors[index] : null}
                    disabled={save.busy}
                  />
                ))}
              </div>
            )}
            {includesPurpose && (
              <Field label="На что пойдут деньги" htmlFor="agent-package-description" error={attempted ? descriptionError : null}>
                <textarea
                  id="agent-package-description"
                  rows={3}
                  maxLength={2 * PURPOSE_DESCRIPTION_MAX}
                  value={description}
                  disabled={save.busy}
                  onChange={(event) => setDescription(limitCodePoints(event.target.value, PURPOSE_DESCRIPTION_MAX))}
                />
              </Field>
            )}
            {types.length > 0 && (
              <fieldset className="agent-catalog">
                <legend>Файлы для заявки</legend>
                {types.map((type) => {
                  const file = files.find((entry) => entry.document_type === type);
                  const attached = application.documents.some((entry) => entry.document_type === type);
                  return (
                    <div key={type} className="agent-file">
                      <label>
                        <strong>{documentLabel[type]}</strong>
                        {file ? <small>{file.file_name}</small> : attached && <small>Уже в заявке</small>}
                        <input
                          type="file"
                          accept={ACCEPTED_FILES}
                          disabled={save.busy}
                          aria-label={"Приложить " + documentLabel[type].toLowerCase()}
                          onChange={(event) => {
                            const selected = event.currentTarget.files?.[0];
                            event.currentTarget.value = "";
                            if (selected) void upload(type, selected);
                          }}
                        />
                      </label>
                      {file && <button type="button" className="btn btn-quiet btn-sm" disabled={save.busy} onClick={() => void remove(file.id)}>Убрать файл</button>}
                    </div>
                  );
                })}
              </fieldset>
            )}
            {attempted && missingFiles.length > 0 && (
              <p className="note" role="alert">Приложите: {missingFiles.map((type) => documentLabel[type]).join(", ").toLowerCase()}.</p>
            )}
            {save.error ? <ErrorNote error={save.error} /> : null}
            {notice && <p className="muted" role="status">{notice}</p>}
            <div className="form-actions">
              <button type="button" className="btn btn-secondary" disabled={save.busy || malformed || !packageHasContent} onClick={() => void persist(false)}>Сохранить черновик</button>
              <button type="submit" className="btn btn-primary" disabled={save.busy || (!request && !packageHasContent)}>
                {request ? "Передать ответ клиенту" : "Передать пакет клиенту"}
              </button>
            </div>
          </form>
        </>
      )}
    </section>
  );
}
