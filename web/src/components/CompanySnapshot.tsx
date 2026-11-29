import type { CompanyProfile } from "../api/types";
import { date, money } from "../lib/format";
import { financialBasisLabel, legalFormLabel, taxRegimeLabel, vatStatusLabel } from "../lib/labels";
import { CabinetIcon, type CabinetIconName } from "./CabinetIcon";

type CompanySnapshotField = [label: string, value: string | undefined];

export function CompanySnapshot({ company }: { company: CompanyProfile }) {
  const fields = {
    name: ["Компания", company.name],
    legalForm: company.legal_form ? ["Форма", legalFormLabel[company.legal_form]] : undefined,
    inn: ["ИНН", company.inn],
    taxes: company.tax_periods?.length ? ["Налоговые периоды", company.tax_periods.map(period =>
      `${date(period.from)} — ${period.to ? date(period.to) : "по настоящее время"} · ${period.regimes.map(r => taxRegimeLabel[r]).join(", ")} · НДС: ${vatStatusLabel[period.vat_status]}`).join(" / ")] : undefined,
    financialPeriod: company.financial_period ? ["Отчётный период", `${date(company.financial_period.from)} — ${date(company.financial_period.to)}`] : undefined,
    financialBasis: company.financial_basis ? ["Основание финансовых данных", financialBasisLabel[company.financial_basis]] : undefined,
    obligationsDate: company.obligations_as_of ? ["Обязательства на дату", date(company.obligations_as_of)] : undefined,
    okved: ["Код деятельности (ОКВЭД)", company.okved],
    registered: ["Зарегистрирована", date(company.registered_at)],
    revenue: ["Выручка за 12 мес.", money(company.revenue_12m)],
    profit: ["Прибыль за 12 мес.", money(company.profit_12m)],
    obligations: ["Кредиты и займы", money(company.obligations)],
  } satisfies Record<string, CompanySnapshotField | undefined>;

  return (
    <div className="company-snapshot-cards">
      <dl className="draft-company-grid">
        <CompanySnapshotCard field={fields.name} detail={fields.legalForm} icon="company" />
        <CompanySnapshotCard field={fields.inn} detail={fields.okved} icon="document" />
        {fields.taxes && <CompanySnapshotCard field={fields.taxes} icon="calendar" compact />}
        {fields.financialPeriod && <CompanySnapshotCard field={fields.financialPeriod} icon="calendar" />}
        {fields.financialBasis && <CompanySnapshotCard field={fields.financialBasis} icon="database" />}
        {fields.obligationsDate && <CompanySnapshotCard field={fields.obligationsDate} icon="calendarCheck" />}
      </dl>
      <dl className="draft-company-grid draft-company-metrics">
        <CompanySnapshotCard field={fields.registered} icon="flag" />
        <CompanySnapshotCard field={fields.revenue} icon="chart" />
        <CompanySnapshotCard field={fields.profit} icon="database" />
        <CompanySnapshotCard field={fields.obligations} icon="bank" />
      </dl>
    </div>
  );
}

function CompanySnapshotCard({ field: [label, value], detail, icon, compact }: {
  field: CompanySnapshotField;
  detail?: CompanySnapshotField;
  icon: CabinetIconName;
  compact?: boolean;
}) {
  return (
    <div className="draft-company-card">
      <dt><span className="draft-company-icon"><CabinetIcon icon={icon} /></span>{label}</dt>
      <dd className={compact ? "draft-company-value-compact" : undefined}>{value}</dd>
      {detail && <dd className="draft-company-detail">{detail[0]} <strong>{detail[1]}</strong></dd>}
    </div>
  );
}
