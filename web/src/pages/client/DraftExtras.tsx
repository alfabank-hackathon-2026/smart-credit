import "./earlyUpload.css";
import { useEffect, useState } from "react";
import type { AssessmentPreferences, DocumentMetadata, LegalForm, Requirement, RequirementsPlan } from "../../api/types";
import { DocumentSlot, MoneyInput, BoundedInput } from "../../components/inputs";
import { Choices, Field } from "../../components/ui";
import { reportingPeriodLabel } from "../../lib/companyDates";
import type { Hint } from "../../lib/hints";
import { planReasonLabel, priorityLabel, requiredAtLabel } from "../../lib/labels";
import { MAX_PREFERENCE_TERM, maximumTerm, preferenceAmountError } from "./clientPreferences";

export function HintsPanel({ hints, onFix }: { hints: Hint[]; onFix?: (fix: NonNullable<Hint["fix"]>) => void }) {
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
            {h.fix && onFix && (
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
  const [purchase, setPurchase] = useState(prefs.purchase_need);
  const term = maximumTerm(termText);
  const purchaseInvalid = purchase !== undefined && (!(purchase.total_kopecks > 0) ||
    (purchase.required_now_kopecks != null && (purchase.required_now_kopecks <= 0 || purchase.required_now_kopecks > purchase.total_kopecks)) ||
    (purchase.own_funds_kopecks != null && (purchase.own_funds_kopecks < 0 || purchase.own_funds_kopecks > purchase.total_kopecks)) ||
    (purchase.mode === "STAGED" && purchase.required_now_kopecks === purchase.total_kopecks));
  const canConfirmPurchase = purchase !== undefined && !purchaseInvalid && !!purchase.mode && purchase.required_now_kopecks != null && purchase.own_funds_kopecks != null;
  function changePurchase(patch: Partial<NonNullable<AssessmentPreferences["purchase_need"]>>) {
    setPurchase(previous => {
      const next = {...previous!, ...patch, confirmed:false};
      if (next.mode === "ALL_NOW") next.required_now_kopecks = next.total_kopecks;
      return next;
    });
  }
  const paymentError = preferenceAmountError(payment);
  const minimumError = preferenceAmountError(minimum, amountKopecks ?? 0);
  const invalid = !!(term.error || paymentError || minimumError || purchaseInvalid);

  useEffect(() => {
    onValidityChange(invalid);
    if (invalid) return;
    if (priority === (prefs.priority ?? "") && (payment ?? undefined) === (prefs.max_payment_kopecks ?? undefined) &&
        (minimum ?? undefined) === (prefs.minimum_useful_amount_kopecks ?? undefined) &&
        term.value === (prefs.max_term_months ?? undefined) && JSON.stringify(purchase) === JSON.stringify(prefs.purchase_need)) return;
    onChange({
      ...prefs,
      purchase_need: purchase,
      priority,
      max_payment_kopecks: payment ?? undefined,
      minimum_useful_amount_kopecks: minimum ?? undefined,
      max_term_months: term.value,
    });
  }, [invalid, minimum, onChange, onValidityChange, payment, prefs, priority, term.value, purchase]);

  return (
    <div className="prefs" id="help-target-purchase-need" data-help-fields>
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
      <details>
        <summary>Расходы бизнеса и достаточность финансирования</summary>
        <label><input type="checkbox" checked={purchase !== undefined} onChange={e => setPurchase(e.target.checked ? {total_kopecks:0,confirmed:false} : undefined)} /> Указать потребность в закупке</label>
        {purchase && <>
          <Field label="Полная стоимость закупки" htmlFor="need-total"><MoneyInput id="need-total" value={purchase.total_kopecks || undefined} onChange={v => changePurchase({total_kopecks:v ?? 0})} /></Field>
          <Field label="Когда нужны расходы" htmlFor="need-mode"><select id="need-mode" value={purchase.mode ?? ""} onChange={e => changePurchase({mode:e.target.value as "" | "STAGED" | "ALL_NOW"})}><option value="">Пока не определено</option><option value="STAGED">Можно закупать по этапам</option><option value="ALL_NOW">Всё требуется одновременно</option></select></Field>
          <Field label="Обязательные расходы сейчас" htmlFor="need-first"><MoneyInput id="need-first" disabled={purchase.mode === "ALL_NOW"} value={purchase.required_now_kopecks ?? undefined} onChange={v => changePurchase({required_now_kopecks:v ?? undefined})} /></Field>
          <Field label="Собственные средства для закупки" htmlFor="need-own" hint="Если средств нет, укажите 0. Пустое поле означает, что сумма неизвестна."><MoneyInput id="need-own" value={purchase.own_funds_kopecks ?? undefined} onChange={v => changePurchase({own_funds_kopecks:v ?? undefined})} /></Field>
          {purchaseInvalid && <p role="alert">Проверьте стоимость и расходы этапа: они должны быть положительными, а собственные средства и расходы сейчас не должны превышать общую стоимость.</p>}
          <label><input type="checkbox" disabled={!canConfirmPurchase} checked={purchase.confirmed} onChange={e => setPurchase({...purchase,confirmed:e.target.checked})} /> Подтверждаю суммы и возможность указанного порядка закупки</label>
          <p className="field-hint">Изменение суммы или этапности снимает подтверждение. Потребность сохраняется вместе с заявкой; решение утверждает аналитик.</p>
        </>}
      </details>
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

const earlyStages = ["ASSESSMENT", "ON_REQUEST"] as const;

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
  const submitDocs = documentsNeeded.filter(r => r.required_at === "SUBMIT");
  const slot = (r: Requirement, earlyUpload = false) => (
    <DocumentSlot key={r.id} applicationId={applicationId} earlyUpload={earlyUpload} requirement={r}
      legalForm={legalForm} documents={documents} enabled={canUpload} onUploaded={onUploaded} />
  );
  const missingFields = plan.items.filter(r =>
    r.kind === "FIELD" && r.status === "MISSING" && r.required_at === "SUBMIT" &&
    r.field_path !== "form.term_months" && r.code !== "FORM_TERM_MONTHS"
  );
  return (
    <div className="requirements" id="requirements">
      {plan.route === "MANUAL_REVIEW" && (
        <p className="note note-attention">
          Заявку проверит специалист банка. {plan.reason_codes.map((code) => planReasonLabel[code]).filter(Boolean).join(". ")}
        </p>
      )}
      {plan.reason_codes.includes("FINANCIAL_PERIOD_UNSUPPORTED") && <p>
        Для автоматической проверки нужны выручка и прибыль за {reportingPeriodLabel(plan.reference_date)}. Уточните их и отчётный период в профиле компании, затем нажмите «Обновить данные из профиля» в черновике.
      </p>}
      {missingFields.length > 0 && (
        <p className="field-hint" role="status">
          Не заполнено: {missingFields.map((r) => r.label.toLowerCase()).join(", ")}.
        </p>
      )}
      {documentsNeeded.length === 0 && <p className="field-hint">{plan.route === "MANUAL_REVIEW" ? "Банк уточнит список документов после проверки сведений о компании." : "Для отправки заявки сейчас не нужно прикладывать документы."}</p>}
      {!!submitDocs.length && <div className="req-group"><h4>{requiredAtLabel.SUBMIT}</h4>{submitDocs.map(r => slot(r))}</div>}
      {documentsNeeded.some(r => r.required_at !== "SUBMIT") && <section className="early-register" aria-label="Приложить заранее">
        <h3>Приложить заранее</h3>
        <p className="field-hint">Банк проверит доступные сведения и сообщит, если понадобится документ.</p>
        {earlyStages.map(stage => {
          const items = documentsNeeded.filter(r => r.required_at === stage);
          if (!items.length) return null;
          return <section key={stage} aria-label={requiredAtLabel[stage]}>
            <h4>{requiredAtLabel[stage]} <span>{items.length}</span></h4>
            <ul>{items.map(r => <li key={r.id}>{slot(r, true)}</li>)}</ul>
          </section>;
        })}
      </section>}
    </div>
  );
}
