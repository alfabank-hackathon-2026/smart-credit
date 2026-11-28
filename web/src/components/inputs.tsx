import { DocumentViewer } from "./DocumentViewer";
import { useEffect, useRef, useState, type InputHTMLAttributes } from "react";
import { readApplicationDocument } from "../api/documentContent";
import { clientApi, isMock } from "../api/http";
import { ApiError, call } from "../api/problem";
import type { DocumentMetadata, DocumentType, LegalForm, Requirement } from "../api/types";
import { DOCUMENT_ACCEPT, documentMetadataError } from "../assistance/documentUpload";
import { acceptsRawInput, uploadPeriodFits } from "../lib/applicationValidation";
import { date, dateTime, MONEY_INPUT_MAX_LENGTH, parseRubles, readRubles, rublesInput, type MoneyInputIssue } from "../lib/format";
import { documentSource } from "../lib/external";
import { documentHint, documentLabel } from "../lib/labels";
import { makeIntent, type Intent } from "../lib/util";
import { ErrorNote, Select, useAction } from "./ui";

type BoundedInputProps = Omit<InputHTMLAttributes<HTMLInputElement>, "maxLength" | "type"> & {
  limit: number;
  digitsOnly?: boolean;
  limitMessage?: string;
  maxValue?: number;
};

// A native maxlength can silently truncate a pasted number into a different valid number.
// Keep the previous value instead, including for drag/drop and autofill.
export function BoundedInput({ limit, digitsOnly, limitMessage, maxValue, onChange, onPaste, id, "aria-describedby": describedBy, ...props }: BoundedInputProps) {
  const [rejected, setRejected] = useState<string>();
  const note = rejected && props["aria-invalid"] !== true ? `${id}-limit-note` : undefined;
  return <>
    <input {...props} id={id} type="text" aria-describedby={[describedBy, note].filter(Boolean).join(" ") || undefined}
      onPaste={(event) => {
        onPaste?.(event);
        if (!event.defaultPrevented && /[\r\n]/.test(event.clipboardData.getData("text"))) {
          event.preventDefault();
          setRejected("Вставьте значение одной строкой.");
        }
      }}
      onChange={(event) => {
        const value = event.currentTarget.value;
        if (!acceptsRawInput(value, limit, digitsOnly)) {
          if (digitsOnly && /\D/.test(value)) setRejected("Введите только цифры.");
          else setRejected(limitMessage ?? (digitsOnly ? `Введите не более ${limit} цифр.` : `Допустимо не более ${limit} символов.`));
          return;
        }
        if (maxValue !== undefined && Number(value) > maxValue) {
          setRejected(limitMessage ?? `Максимальное значение — ${maxValue}.`);
          return;
        }
        setRejected(undefined);
        onChange?.(event);
      }} />
    {note && <p id={note} className="field-error" role="status">
      {rejected} Значение не изменено.
    </p>}
  </>;
}

export const TERM_INPUT_LIMIT = 10;

type TermInputProps = Omit<BoundedInputProps, "limit" | "digitsOnly" | "limitMessage" | "maxValue"> & {
  maxMonths?: number;
  enforceMax?: boolean;
};

export function TermInput({ maxMonths, enforceMax, ...props }: TermInputProps) {
  return <BoundedInput {...props} inputMode="numeric" digitsOnly
    limit={maxMonths ? String(maxMonths).length : TERM_INPUT_LIMIT}
    maxValue={enforceMax ? maxMonths : undefined}
    limitMessage={maxMonths ? `Максимальный срок — ${maxMonths} мес.` : undefined} />;
}

type MoneyInputProps = {
  id: string;
  value: number | undefined;
  onChange: (kopecks: number | null | undefined, issue?: MoneyInputIssue) => void;
  allowNegative?: boolean;
  disabled?: boolean;
  invalid?: boolean;
  "aria-invalid"?: InputHTMLAttributes<HTMLInputElement>["aria-invalid"];
  "aria-describedby"?: string;
};

export function MoneyInput({ id, value, onChange, allowNegative, disabled, invalid, "aria-invalid": ariaInvalid, "aria-describedby": describedBy }: MoneyInputProps) {
  const [text, setText] = useState(rublesInput(value));
  const [rejected, setRejected] = useState<"limit" | "multiline">();
  const focused = useRef(false);
  useEffect(() => {
    if (!focused.current) {
      setText(rublesInput(value));
      setRejected(undefined);
    }
  }, [value]);
  const pasteHint = rejected && !invalid ? `${id}-paste-note` : undefined;
  const description = [describedBy, pasteHint].filter(Boolean).join(" ") || undefined;
  return (
    <>
      <div className="input-affix">
        <input
          id={id}
          inputMode="decimal"
          autoComplete="off"
          value={text}
          disabled={disabled}
          aria-invalid={invalid || ariaInvalid || undefined}
          aria-describedby={description}
          onPaste={(event) => {
            const { value, selectionStart, selectionEnd } = event.currentTarget;
            const selectedLength = (selectionEnd ?? 0) - (selectionStart ?? 0);
            const pasted = event.clipboardData.getData("text");
            if (/[\r\n]/.test(pasted)) {
              event.preventDefault();
              setRejected("multiline");
            } else if (value.length - selectedLength + pasted.length > MONEY_INPUT_MAX_LENGTH) {
              event.preventDefault();
              setRejected("limit");
            }
          }}
          onFocus={() => (focused.current = true)}
          onBlur={() => {
            focused.current = false;
            const parsed = parseRubles(text, allowNegative);
            if (parsed !== null) setText(rublesInput(parsed));
          }}
          onChange={(e) => {
            if (!acceptsRawInput(e.target.value, MONEY_INPUT_MAX_LENGTH)) {
              setRejected("limit");
              return;
            }
            setRejected(undefined);
            setText(e.target.value);
            const result = e.target.value.trim() === "" ? undefined : readRubles(e.target.value, allowNegative);
            if (typeof result === "string") onChange(null, result);
            else onChange(result);
          }}
        />
        <span aria-hidden>₽</span>
      </div>
      {pasteHint && <p id={pasteHint} className="field-error" role="status">
        {rejected === "multiline" ? "Вставьте сумму одной строкой." : "Сумма слишком большая."} Значение не изменено.
      </p>}
    </>
  );
}

type UploadProps = {
 beforeUpload?: () => Promise<boolean>;
  applicationId: string;
  type?: DocumentType;
  requirement?: Requirement;
  anchorId?: string;
  responseDocuments?: DocumentMetadata[];
  legalForm?: LegalForm;
  documents: DocumentMetadata[];
  enabled: boolean;
  onUploaded: (doc: DocumentMetadata) => void;
};

function periodText(period: { from: string; to: string } | undefined): string | null {
  if (!period) return null;
  return period.from === period.to ? `на ${date(period.from)}` : `за ${date(period.from)} — ${date(period.to)}`;
}

function requirementText(r: Requirement): string {
  const period = periodText(r.period);
  if (!period) return r.reason;
  return r.reason.includes("за указанный период") ? r.reason.replace("за указанный период", period) : `${r.reason}, ${period}`;
}

export function DocumentSlot({ applicationId, type, requirement, anchorId, responseDocuments, legalForm, documents, enabled, onUploaded, beforeUpload }: UploadProps) {
  const input = useRef<HTMLInputElement>(null);
  const upload = useAction();
  const types = requirement ? requirement.accepted_document_types : type ? [type] : [];
  const [chosen, setChosen] = useState<DocumentType>();
  const docType = types.find((type) => type === chosen) ?? types[0];
  const attached = requirement
    ? documents.filter((d) => d.requirement_id === requirement.id || requirement.document_ids.includes(d.id))
    : documents.filter((d) => d.document_type === type);
  const done = responseDocuments ? responseDocuments.length > 0 : requirement ? requirement.status === "PROVIDED" : attached.length > 0;
  const [periodFrom, setPeriodFrom] = useState("");
  const [periodTo, setPeriodTo] = useState("");
  const required = requirement?.period;
  const cumulative = requirement?.code === "CASH_FLOW" && docType === "BANK_STATEMENT";
  const periodValid = !required || uploadPeriodFits(required, periodFrom, periodTo, cumulative);
  const source = docType ? documentSource(docType, legalForm) : null;

  const attempt = useRef<{ file: File; scope: string; intent: Intent } | null>(null);
  const scope = JSON.stringify([applicationId, docType, requirement?.id, required, periodFrom, periodTo]);
  async function send(file: File, retry = false) {
    if (!docType || upload.busy || !periodValid) return;
    if (!retry) attempt.current = null;
    const metadataError = documentMetadataError(file);
    if (metadataError) {
      upload.setError(new ApiError(422, metadataError));
      return;
    }
    if (!retry || !attempt.current || attempt.current.scope !== scope) attempt.current = { file, scope, intent: makeIntent() };
    const intent = attempt.current.intent;
    const doc = await upload.run(async () => {
      if (beforeUpload && !(await beforeUpload())) throw new ApiError(409, "Сначала сохраните изменения заявки.");
      return intent.send((key) => call(clientApi.POST("/client/applications/{application_id}/documents", {
          params: { path: { application_id: applicationId }, header: { "Idempotency-Key": key } },
          body: { document_type: docType, file: file as unknown as string },
          bodySerializer: () => {
            const form = new FormData();
            form.append("document_type", docType);
            if (requirement) {
              form.append("requirement_id", requirement.id);
              if (requirement.period) {
                form.append("coverage_from", periodFrom);
                form.append("coverage_to", periodTo);
              }
            }
            form.append("file", file, file.name);
            return form;
          },
        }),
      ));
    });
    if (doc) { attempt.current = null; setPeriodFrom(""); setPeriodTo(""); onUploaded(doc); }
  }

  return (
    <div id={anchorId ?? (requirement && `help-target-requirement:${requirement.id}`)} className={`doc-slot${done ? " doc-slot-done" : ""}`}>
      <div className="doc-slot-text">
        <strong>{requirement?.label ?? (type ? documentLabel[type] : "Документ")}</strong>
        <span>
          {requirement ? requirementText(requirement) : type ? documentHint[type] : null}
        </span>
        {types.length > 1 && enabled && (
          <label className="doc-type">
            Тип документа
            <Select value={docType} disabled={upload.busy} onChange={(e) => setChosen(e.target.value as DocumentType)}>
              {types.map((t) => (
                <option key={t} value={t}>
                  {documentLabel[t]}
                </option>
              ))}
            </Select>
          </label>
        )}
        {types.length === 1 && requirement && documentLabel[types[0]] !== requirement.label && <span>Подойдёт: {documentLabel[types[0]]}</span>}
        {enabled && required && <fieldset disabled={upload.busy}>
          <legend>Период в загружаемом файле</legend>
          <label>С <input type="date" value={periodFrom} onChange={event => setPeriodFrom(event.target.value)} /></label>
          <label>По <input type="date" min={periodFrom || undefined} value={periodTo} onChange={event => setPeriodTo(event.target.value)} /></label>
          <p>{cumulative ? "Выписки за соседние периоды можно приложить отдельно." : "Документ должен охватывать весь запрошенный период."}</p>
        </fieldset>}
        {source && !done && (
          <span className="doc-source">
            {source.how}
            {source.service && (
              <>
                {" "}
                <a href={source.service.url} target="_blank" rel="noreferrer noopener">
                  {source.service.label} ↗
                </a>
              </>
            )}
          </span>
        )}
        <div className="doc-files" role="status">
          {responseDocuments && requirement?.status === "PROVIDED" && !done && <span>Для ответа банку приложите исправленную версию.</span>}
          {attached.map((d) => (
            <span key={d.id} className="doc-file">
              <DownloadDocument applicationId={applicationId} document={d} /> · {dateTime(d.uploaded_at)}
              {responseDocuments && (responseDocuments.some(doc => doc.id === d.id) ? " · для ответа банку" : " · ранее приложен")}
            </span>
          ))}
        </div>
        {upload.error ? <ErrorNote error={upload.error} onRetry={attempt.current?.scope === scope ? () => { const current = attempt.current; if (current) void send(current.file, true); } : undefined} /> : null}
      </div>
      {enabled && docType && (
        <>
          <input
            ref={input}
            type="file"
            hidden
            accept={DOCUMENT_ACCEPT}
            onChange={(e) => {
              const file = e.target.files?.[0];
              e.target.value = "";
              if (file) void send(file);
            }}
          />
          <button type="button" className="btn btn-secondary btn-sm" disabled={upload.busy || !periodValid} onClick={() => input.current?.click()}>
            {upload.busy ? "Загружаем…" : attached.length && cumulative ? "Добавить выписку" : attached.length ? "Заменить файл" : "Приложить файл"}
          </button>
        </>
      )}
    </div>
  );
}

export function DownloadDocument({ applicationId, document: file, audience = "client" }: {
  applicationId: string;
  document: DocumentMetadata;
  audience?: "bank" | "client";
}) {
  if (isMock && !file.content_type) return <span>{file.file_name}</span>;
  return <DocumentViewer name={file.file_name} load={download => readApplicationDocument(audience, applicationId, file.id, download)} />;
}
