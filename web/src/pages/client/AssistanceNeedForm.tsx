import { useState, type ReactNode } from "react";
import type { NeedFields } from "../../assistance/model";
import { MoneyInput } from "../../components/inputs";
import { Dl, Field, Select } from "../../components/ui";
import { caseNumber, money, months, rub } from "../../lib/format";
import { purposeLabel, purposeOrder } from "../../lib/labels";
import { needInput, normalizeNeed } from "./clientAssistanceState";

export function NeedSummary({ need }: { need: NeedFields }) {
  const sum = (value?: number) => value === undefined ? "Пока неизвестно" : money(rub(value), true);
  const items: [string, string][] = [
    ["Цель", need.purpose ? purposeLabel[need.purpose] : "Пока неизвестна"],
    ["Сумма", sum(need.requested_amount_kopecks)],
    ["Срок", need.requested_term_months === undefined ? "Пока неизвестен" : months(need.requested_term_months)],
  ];
  if (need.purpose_description) items.push(["На что пойдут деньги", need.purpose_description]);
  if (need.max_payment_kopecks !== undefined) items.push(["Удобный платёж в месяц", sum(need.max_payment_kopecks)]);
  if (need.minimum_useful_amount_kopecks !== undefined) items.push(["Минимальная сумма", sum(need.minimum_useful_amount_kopecks)]);
  return <Dl items={items} />;
}

type NeedFormProps = {
  initial: NeedFields;
  busy: boolean;
  disabled?: boolean;
  button: string;
  onSubmit: (need: NeedFields) => void;
  children?: ReactNode;
};

export function AssistanceNeedForm({ initial, busy, disabled, button, onSubmit, children }: NeedFormProps) {
  const [input, setInput] = useState(() => needInput(initial));
  const { fields, errors } = normalizeNeed(input);
  const hasErrors = Object.keys(errors).length > 0;
  function change(changes: Partial<typeof input>) {
    setInput((prev) => ({ ...prev, ...changes }));
  }

  return (
    <form className="assistance-form" noValidate onSubmit={(event) => {
      event.preventDefault();
      if (!disabled && !busy && !hasErrors) onSubmit(fields);
    }}>
      <fieldset className="assistance-fields" disabled={busy}>
        <div className="form-grid">
          <Field label="Цель кредита" htmlFor="help-purpose">
            <Select id="help-purpose" value={input.purpose ?? ""} onChange={(e) => change({ purpose: purposeOrder.find((p) => p === e.target.value) })}>
              <option value="">Пока не знаю</option>
              {purposeOrder.map((p) => <option key={p} value={p}>{purposeLabel[p]}</option>)}
            </Select>
          </Field>
          <Field label="Желаемая сумма" htmlFor="help-amount" error={errors.amount}>
            <MoneyInput id="help-amount" value={input.amount ?? undefined} invalid={!!errors.amount} onChange={(amount) => change({ amount })} />
          </Field>
          <Field label="Срок, месяцев" htmlFor="help-term" error={errors.term}>
            <input id="help-term" inputMode="numeric" maxLength={10} aria-invalid={!!errors.term} value={input.term} onChange={(e) => change({ term: e.target.value })} />
          </Field>
        </div>
        <Field label="На что пойдут деньги" htmlFor="help-description" error={errors.description}>
          <textarea id="help-description" rows={2} maxLength={1000} aria-invalid={!!errors.description} value={input.description ?? ""}
            onChange={(e) => change({ description: e.target.value })} placeholder="Например, закупка оборудования" />
        </Field>
        <details className="assistance-detail" open={initial.max_payment_kopecks !== undefined || initial.minimum_useful_amount_kopecks !== undefined || undefined}>
          <summary>Удобный платёж и минимальная сумма</summary>
          <div className="form-grid">
            <Field label="Удобный платёж в месяц" htmlFor="help-payment" error={errors.payment}>
              <MoneyInput id="help-payment" value={input.payment ?? undefined} invalid={!!errors.payment} onChange={(payment) => change({ payment })} />
            </Field>
            <Field label="Минимальная сумма" htmlFor="help-minimum" error={errors.minimum}>
              <MoneyInput id="help-minimum" value={input.minimum ?? undefined} invalid={!!errors.minimum} onChange={(minimum) => change({ minimum })} />
            </Field>
          </div>
        </details>
        {children}
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={disabled || hasErrors}>{busy ? "Сохраняем…" : button}</button>
        </div>
      </fieldset>
    </form>
  );
}

export function ConsentScope({ applicationId, company, productName, closed }: { applicationId?: string; company?: string; productName?: string; closed?: boolean }) {
  return (
    <div className="assistance-consent">
      <h2>{closed ? "К чему был открыт доступ" : "Что увидит агент"}</h2>
      {company && <p className="muted">{company}</p>}
      <p>
        {applicationId ? <strong>Заявка №{caseNumber(applicationId)}{productName ? ` · ${productName}` : ""}.</strong> : <strong>Запрос на подбор кредита.</strong>}{" "}
        Параметры кредита и сведения о компании, нужные для подбора.
        {applicationId ? " Данные и файлы этой заявки." : " После выбора продукта помощь можно продолжить в созданном черновике."}
      </p>
      {closed ? <p>Доступ по этому запросу закрыт.</p> : (
        <>
          <p>Агент может предложить правки и подготовить файлы. Вы сами подтверждаете изменения, отправляете заявку и подписываете договор.</p>
          <p>Доступ можно отозвать в любое время.</p>
        </>
      )}
    </div>
  );
}
