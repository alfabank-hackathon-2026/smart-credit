import type { LegalForm, TaxPeriod, TaxRegime } from "../../api/types";
import { Select } from "../../components/ui";
import { COMPANY_DATE_MIN } from "../../lib/companyDates";
import { taxRegimeLabel, taxRegimesFor, vatStatusLabel } from "../../lib/labels";

export function selectedRegimes(values: TaxRegime[], choice: TaxRegime): TaxRegime[] {
  if (values.includes(choice)) return values.filter(value => value !== choice);
  return choice === "UNKNOWN" ? ["UNKNOWN"] : [...values.filter(value => value !== "UNKNOWN"), choice];
}

export function regimeError(form: LegalForm | undefined, regimes: TaxRegime[]) {
  if (!regimes.length) return "Укажите налоговый режим или выберите «Не знаю».";
  if (form && regimes.some(regime => !taxRegimesFor[form].includes(regime))) return "Налоговый режим не подходит выбранной форме бизнеса.";
  if (regimes.length === 1) return;
  if (form === "IP" && regimes.length === 2 && regimes.includes("PSN") && regimes.some(regime => ["OSNO", "USN_INCOME", "USN_INCOME_EXPENSE"].includes(regime))) return;
  return "Совмещать можно патент с ОСНО или одним из вариантов УСН у ИП.";
}

export function taxHistoryError(periods: TaxPeriod[], form: LegalForm | undefined, registered: string, today: string) {
  let previousEnd = "";
  for (const [i, period] of periods.entries()) {
    const message = regimeError(form, period.regimes);
    if (message) return `Период ${i + 1}. ${message}`;
    if (!period.from || !period.to || period.from < registered || period.from < COMPANY_DATE_MIN || period.to < period.from || period.to > today || period.from <= previousEnd)
      return `Период ${i + 1}. Укажите даты после регистрации в хронологическом порядке, без пересечений.`;
    previousEnd = period.to;
  }
}

export function CompanyTaxHistory({ periods, onChange, form, registered, today, error }: {
  periods: TaxPeriod[]; onChange: (value: TaxPeriod[]) => void; form: LegalForm; registered: string; today: string; error?: string;
}) {
  function patch(index: number, value: Partial<TaxPeriod>) {
    onChange(periods.map((row, i) => index === i ? { ...row, ...value } : row));
  }
  return <details className="draft-disclosure form-grid-wide" open={error ? true : undefined}>
    <summary>Предыдущие налоговые периоды{periods.length > 0 ? ` (${periods.length})` : ""}</summary>
    {periods.map((row, index) => <fieldset className="form-grid" key={index}>
      <legend>Период {index + 1}</legend>
      <label className="field">С<input type="date" min={registered || COMPANY_DATE_MIN} max={today}
        value={row.from} onChange={e => patch(index, { from: e.target.value })} /></label>
      <label className="field">По<input type="date" min={row.from || registered || COMPANY_DATE_MIN} max={today}
        value={row.to ?? ""} onChange={e => patch(index, { to: e.target.value })} /></label>
      <div className="regimes form-grid-wide">{taxRegimesFor[form].map(regime =>
        <label className="check regime" key={regime}><input type="checkbox" checked={row.regimes.includes(regime)}
          onChange={() => patch(index, { regimes: selectedRegimes(row.regimes, regime) })} />{taxRegimeLabel[regime]}</label>)}</div>
      <label className="field">НДС в этом периоде<Select value={row.vat_status} onChange={e => patch(index, { vat_status: e.target.value as TaxPeriod["vat_status"] })}>
        {Object.entries(vatStatusLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </Select></label>
      <button type="button" className="btn btn-quiet btn-sm" onClick={() => onChange(periods.filter((_, i) => i !== index))}>Убрать период {index + 1}</button>
    </fieldset>)}
    <button type="button" className="btn btn-secondary btn-sm" disabled={periods.length >= 23}
      onClick={() => onChange([...periods, { from: "", regimes: [], vat_status: "UNKNOWN" }])}>Добавить предыдущий период</button>
    {error && <p className="field-error" role="alert">{error}</p>}
  </details>;
}
