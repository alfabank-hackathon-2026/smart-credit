import type { AnalystDecisionRequest, BankCase, Product } from "../../api/types";
import { MoneyInput } from "../../components/inputs";
import { Field, Select } from "../../components/ui";
import { limitCodePoints } from "../../lib/applicationValidation";
import { moneyInputIssueMessage, type MoneyInputIssue } from "../../lib/format";
import { uuid } from "../../lib/util";
import { securityKindLabel } from "../client/CreditTerms";

type Terms = NonNullable<NonNullable<AnalystDecisionRequest["offer"]>["credit_terms"]>;
type Row = Terms["security_requirements"][number] & { key: string; coverageIssue?: MoneyInputIssue };
type Draft = { mode: Terms["financing_mode"]; deadline: string; rows: Row[] };

export function initialTerms(kase: BankCase): Draft {
  const request = kase.application.credit_request;
  return {
    mode: request?.financing_mode ?? "SINGLE",
    deadline: "",
    rows: (request?.securities ?? []).map(({ kind, description, coverage_amount }) => ({ key: uuid(), kind, description, coverage_amount })),
  };
}

export function reviseTerms(terms: Terms): Draft {
  return {
    mode: terms.financing_mode,
    deadline: terms.drawdown_deadline ?? "",
    rows: terms.security_requirements.map(requirement => ({ ...requirement, key: uuid() })),
  };
}

function lastDrawdownDate(months: number) {
  if (!Number.isInteger(months) || months < 1 || months > 60) return undefined;
  const today = new Date();
  const last = new Date(Date.UTC(today.getUTCFullYear(), today.getUTCMonth() + months + 1, 0));
  last.setUTCDate(Math.min(today.getUTCDate(), last.getUTCDate()));
  return last.toISOString().slice(0, 10);
}

export function offerTermsProblem(draft: Draft, product: Product | undefined, months: number) {
  if (!product) return "Для проверки условий нужен выбранный продукт из каталога банка.";
  if (!(product.financing_modes ?? ["SINGLE"]).includes(draft.mode)) return "Выберите доступный для продукта режим финансирования.";
  if (draft.mode === "NON_REVOLVING_LINE") {
    const last = lastDrawdownDate(months);
    if (!draft.deadline || draft.deadline < new Date().toISOString().slice(0, 10) || (last && draft.deadline > last)) return "Укажите дату окончания выборки в пределах срока кредита.";
  }
  const kinds = product.security_kinds ?? [];
  for (const row of draft.rows) {
    if (!kinds.includes(row.kind)) return "Уберите обеспечение, которое выбранный продукт не поддерживает.";
    if (!row.description.trim()) return "Опишите каждое требование к обеспечению.";
    if (row.coverageIssue) return moneyInputIssueMessage(row.coverageIssue);
  }
  return undefined;
}

export function toOfferTerms(draft: Draft): Terms {
  return {
    financing_mode: draft.mode,
    ...(draft.mode === "NON_REVOLVING_LINE" ? { drawdown_deadline: draft.deadline } : {}),
    repayment_method: "DIFFERENTIATED",
    interest_day_count: "ACT_365_FIXED",
    security_requirements: draft.rows.map(({ kind, description, coverage_amount }) => ({
      kind, description: description.trim(), ...(coverage_amount ? { coverage_amount } : {}),
    })),
  };
}

export function OfferCreditTerms({ draft, product, months, error, onChange, idPrefix = "d" }: {
  draft: Draft; product?: Product; months: number; error?: string; onChange: (draft: Draft) => void; idPrefix?: string;
}) {
  const modes = product?.financing_modes ?? ["SINGLE"];
  const kinds = product?.security_kinds ?? [];
  function patchRow(key: string, change: Partial<Row>) {
    onChange({ ...draft, rows: draft.rows.map(row => row.key === key ? { ...row, ...change } : row) });
  }
  return <fieldset id={`${idPrefix}-credit-terms`} tabIndex={-1} className="sub-form">
    <legend>Выдача и обеспечение</legend>
    <Field label="Режим финансирования" htmlFor={`${idPrefix}-mode`}>
      <Select id={`${idPrefix}-mode`} value={draft.mode} onChange={e => onChange({ ...draft, mode: e.target.value as Terms["financing_mode"] })}>
        {Array.from(new Set([...modes, draft.mode])).map(mode =>
          <option key={mode} value={mode} disabled={!modes.includes(mode)}>{mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия"}</option>)}
      </Select>
    </Field>
    {draft.mode === "NON_REVOLVING_LINE" && <Field label="Последний день выборки транша" htmlFor={`${idPrefix}-deadline`}>
      <input type="date" id={`${idPrefix}-deadline`} required min={new Date().toISOString().slice(0, 10)} max={lastDrawdownDate(months)} value={draft.deadline}
        onChange={e => onChange({ ...draft, deadline: e.target.value })} />
    </Field>}
    {draft.rows.map(row => <fieldset key={row.key} className="sub-form">
      <legend>{securityKindLabel[row.kind]}</legend>
      <Field label="Требование к обеспечению" htmlFor={`description-${row.key}`}>
        <textarea id={`description-${row.key}`} value={row.description} required onChange={e => patchRow(row.key, { description: limitCodePoints(e.target.value.replaceAll("\0", ""), 1000) })} />
      </Field>
      <Field label="Сумма покрытия, ₽ (необязательно)" htmlFor={`coverage-${row.key}`} error={row.coverageIssue && moneyInputIssueMessage(row.coverageIssue)}>
        <MoneyInput id={`coverage-${row.key}`} value={row.coverage_amount?.amount_kopecks} invalid={!!row.coverageIssue}
          onChange={(value, coverageIssue) => patchRow(row.key, {
            coverageIssue, coverage_amount: value === null ? row.coverage_amount : value === undefined ? undefined : { amount_kopecks: value, currency: "RUB" },
          })} />
      </Field>
      <button type="button" className="btn btn-quiet btn-sm" onClick={() => onChange({ ...draft, rows: draft.rows.filter(r => r.key !== row.key) })}>Убрать требование</button>
    </fieldset>)}
    <div className="form-actions">{kinds.map(kind => <button key={kind} type="button" className="btn btn-secondary btn-sm"
      onClick={() => onChange({ ...draft, rows: [...draft.rows, { key: uuid(), kind, description: "" }] })}>
      Добавить {kind === "GUARANTEE" ? "поручительство" : "залог"}
    </button>)}</div>
    {error && <p className="field-error">{error}</p>}
  </fieldset>;
}
