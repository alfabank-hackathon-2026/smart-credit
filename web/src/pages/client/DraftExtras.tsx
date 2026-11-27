import { useEffect, useState } from "react";
import type { AssessmentPreferences, DocumentMetadata, LegalForm, Requirement, RequirementsPlan } from "../../api/types";
import { DocumentSlot, MoneyInput, BoundedInput } from "../../components/inputs";
import { Choices, Field } from "../../components/ui";
import type { Hint } from "../../lib/hints";
import { planReasonLabel, priorityLabel, requiredAtLabel } from "../../lib/labels";
import { MAX_PREFERENCE_TERM, maximumTerm, preferenceAmountError } from "./clientPreferences";

export function HintsPanel({ hints, onFix }: { hints: Hint[]; onFix: (fix: NonNullable<Hint["fix"]>) => void }) {
  if (!hints.length) return null;
  const worst = hints[0].level;
  return (
    <details className={`hints hints-${worst}`}>
      <summary>Подсказки по заявке</summary>
      <ul>
        {hints.map((h) => (
          <li key={h.id} className={`hint hint-${h.level}`}>
            <span className="hint-dot" aria-hidden />
            <div className="hint-body">
              <strong>{h.title}</strong>
              <p>{h.text}</p>
            </div>
            {h.fix && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => onFix(h.fix!)}>
                {h.fix.label}
              </button>
            )}
          </li>
        ))}
      </ul>
    </details>
  );
}

export function PreferencesSection({ prefs, onChange, amountKopecks, onValidityChange }: {
  prefs: AssessmentPreferences;
  onChange: (p: AssessmentPreferences) => void;
  amountKopecks: number | undefined;
  onValidityChange: (invalid: boolean) => void;
}) {
  type Priority = "KEEP_AMOUNT" | "LOW_PAYMENT" | "LOW_TOTAL_COST";
  const [priority, setPriority] = useState(prefs.priority ?? "");
  const [payment, setPayment] = useState<number | null | undefined>(prefs.max_payment_kopecks ?? undefined);
  const [minimum, setMinimum] = useState<number | null | undefined>(prefs.minimum_useful_amount_kopecks ?? undefined);
  const [termText, setTermText] = useState(prefs.max_term_months?.toString() ?? "");
  const term = maximumTerm(termText);
  const paymentError = preferenceAmountError(payment);
  const minimumError = preferenceAmountError(minimum, amountKopecks ?? 0);
  const invalid = !!(term.error || paymentError || minimumError);

  useEffect(() => {
    onValidityChange(invalid);
    if (invalid) return;
    if (priority === (prefs.priority ?? "") && (payment ?? undefined) === (prefs.max_payment_kopecks ?? undefined) &&
        (minimum ?? undefined) === (prefs.minimum_useful_amount_kopecks ?? undefined) &&
        term.value === (prefs.max_term_months ?? undefined)) return;
    onChange({
      priority,
      max_payment_kopecks: payment ?? undefined,
      minimum_useful_amount_kopecks: minimum ?? undefined,
      max_term_months: term.value,
    });
  }, [invalid, minimum, onChange, onValidityChange, payment, prefs, priority, term.value]);

  return (
    <div className="prefs">
      <p className="field-hint">
        Укажите, какие условия вам подойдут. Все поля необязательные.
      </p>
      <Field label="Что для вас важнее" group>
        <Choices
          name="priority"
          className="outcomes prefs-priority"
          value={priority || "KEEP_AMOUNT"}
          onChange={setPriority}
          options={(["KEEP_AMOUNT", "LOW_PAYMENT", "LOW_TOTAL_COST"] as Priority[]).map((k) => ({ value: k, label: priorityLabel[k].title, hint: priorityLabel[k].hint }))}
          optionClassName={(_, on) => `outcome-opt${on ? " on" : ""}`}
        />
      </Field>
      <div className="form-grid">
        <Field label="Максимальный платёж в месяц" htmlFor="pref-payment" hint="Банк не предложит вариант с платежом выше" error={paymentError}>
          <MoneyInput id="pref-payment" value={payment ?? undefined} invalid={!!paymentError} onChange={setPayment} />
        </Field>
        <Field label="Минимальная сумма" htmlFor="pref-min" hint="Без неё банк не станет уменьшать сумму" error={minimumError}>
          <MoneyInput id="pref-min" value={minimum ?? undefined} invalid={!!minimumError} onChange={setMinimum} />
        </Field>
        <Field label="Срок не больше, месяцев" htmlFor="pref-term" error={term.error}>
          <BoundedInput
            id="pref-term"
            inputMode="numeric"
            digitsOnly
            limit={String(MAX_PREFERENCE_TERM).length}
            value={termText}
            aria-invalid={!!term.error}
            onChange={(e) => setTermText(e.target.value)}
          />
        </Field>
      </div>
    </div>
  );
}

const stageOrder = ["SUBMIT", "ASSESSMENT", "ON_REQUEST"] as const;

export function RequirementsSection({
  applicationId,
  plan,
  legalForm,
  documents,
  canUpload,
  onUploaded,
}: {
  applicationId: string;
  plan: RequirementsPlan;
  legalForm: LegalForm | undefined;
  documents: DocumentMetadata[];
  canUpload: boolean;
  onUploaded: (doc: DocumentMetadata) => void;
}) {
  const documentsNeeded = plan.items.filter((r) => r.kind === "DOCUMENT");
  const fields = plan.items.filter((r) => r.kind === "FIELD");
  const missingFields = fields.filter(r => r.status === "MISSING" && r.required_at === "SUBMIT");
  return (
    <div className="requirements" id="requirements">
      {plan.route === "MANUAL_REVIEW" && (
        <p className="note note-attention">
          Заявку проверит специалист банка. {plan.reason_codes.map((code) => planReasonLabel[code]).filter(Boolean).join(". ")}
        </p>
      )}
      {missingFields.length > 0 && (
        <p className="field-hint" role="status">
          Не заполнено: {missingFields.map((r) => r.label.toLowerCase()).join(", ")}.
        </p>
      )}
      {documentsNeeded.length === 0 && <p className="field-hint">Пока документы не нужны.</p>}
      {documentsNeeded.some(r => r.required_at !== "SUBMIT") &&
        <p className="field-hint">Банк проверит доступные сведения и сообщит, если понадобится документ.</p>}
      {stageOrder.map((stage) => {
        const items = documentsNeeded.filter((r) => r.required_at === stage);
        if (!items.length) return null;
        const slots = items.map((r: Requirement) => (
          <DocumentSlot key={r.id} applicationId={applicationId} requirement={r} legalForm={legalForm} documents={documents} enabled={canUpload} onUploaded={onUploaded} />
        ));
        if (stage !== "SUBMIT") return (
          <details key={stage} className="draft-disclosure">
            <summary>{requiredAtLabel[stage]} · приложить заранее</summary>
            {slots}
          </details>
        );
        return (
          <div key={stage} className="req-group">
            <h4>{requiredAtLabel[stage]}</h4>
            {slots}
          </div>
        );
      })}
    </div>
  );
}
