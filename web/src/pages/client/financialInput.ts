import type { components } from "../../api/generated/assessment";
import { parseRubles } from "../../lib/format";

type Schemas = components["schemas"];
export type Financials = Schemas["FinancialInput"];
type Month = Schemas["Month"];
type Balance = Schemas["BalanceSheet"];

export const monthlyFields = {
  operating_receipts_kopecks: "Поступления от клиентов",
  variable_costs_kopecks: "Переменные расходы",
  fixed_costs_kopecks: "Постоянные расходы",
  taxes_kopecks: "Налоги",
  maintenance_capex_kopecks: "Поддерживающие капзатраты",
  owner_drawings_kopecks: "Изъятия собственника",
} as const;
export const balanceFields = {
  assets_kopecks: "Активы",
  liabilities_kopecks: "Обязательства",
  equity_kopecks: "Собственный капитал",
  receivables_kopecks: "Дебиторская задолженность",
  payables_kopecks: "Кредиторская задолженность",
} as const;

export function historyPeriods(asOf: Date) {
  return Array.from({ length: 12 }, (_, i) =>
    new Date(Date.UTC(asOf.getUTCFullYear(), asOf.getUTCMonth() - 12 + i, 1)).toISOString().slice(0, 7));
}

export function readFinancialForm(data: FormData, previous: Financials | undefined, id: string, asOf: Date, periods: string[]): Financials {
  const text = (key: string) => String(data.get(key) ?? "").trim();
  function amount(key: string, label: string, signed = false) {
    const value = text(key);
    if (!value) return null;
    const result = parseRubles(value, signed);
    if (result === null || Math.abs(result) > 1_000_000_000_000) throw new Error(`Проверьте поле «${label}». Допустимая сумма до 10 млрд ₽, с точностью до копеек.`);
    return result;
  }
  const source: Schemas["Provenance"] = { quality: "DECLARED", observed_at: asOf.toISOString(), source_ref: "client:" + id, is_mock: false };
  const months = periods.map(period => {
    const row = { period, provenance: source } as Month;
    const old = previous?.months?.find(item => item.period === period);
    const keys = Object.keys(monthlyFields) as (keyof typeof monthlyFields)[];
    for (const key of keys) row[key] = amount(period + key, `${monthlyFields[key]}, ${period}`);
    if (old && keys.every(key => row[key] === old[key])) row.provenance = old.provenance;
    return row;
  });
  const share = text("share");
  if (share && (!/^\d{1,3}([.,]\d{1,2})?$/.test(share) || Number(share.replace(",", ".")) > 100)) throw new Error("Укажите долю крупнейшего клиента от 0 до 100% с точностью до сотых.");
  const known = text("known");
  const through = text("through");
  const seen = new Set<string>();
  const debtPayments = data.getAll("payment-row").map(key => {
    const obligation_id = text("debt-" + key);
    const period = text("period-" + key);
    const payment = amount("amount-" + key, "Платёж по обязательству");
    if (!obligation_id || !period || payment === null) throw new Error("Для каждого платежа укажите обязательство, месяц и сумму.");
    if (period <= asOf.toISOString().slice(0, 7) || (through && period > through)) throw new Error("Месяц платежа должен быть после текущего месяца и в пределах указанного графика.");
    const identity = period + ":" + obligation_id;
    if (seen.has(identity)) throw new Error("Укажите одну общую сумму платежей по каждому обязательству за месяц.");
    seen.add(identity);
    return { obligation_id, period, amount_kopecks: payment };
  });
  let balance: Balance | undefined;
  if (data.has("include-balance")) {
    balance = { as_of: text("balance-date"), provenance: source } as Balance;
    if (!balance.as_of || balance.as_of > asOf.toISOString().slice(0, 10)) throw new Error("Укажите дату баланса не позднее сегодняшней.");
    for (const field of Object.keys(balanceFields) as (keyof typeof balanceFields)[]) {
      const value = amount(field, balanceFields[field], field === "equity_kopecks");
      if (value === null) throw new Error(`Заполните строку баланса «${balanceFields[field]}».`);
      balance[field] = value;
    }
    if (balance.assets_kopecks - balance.liabilities_kopecks !== balance.equity_kopecks || balance.receivables_kopecks > balance.assets_kopecks || balance.payables_kopecks > balance.liabilities_kopecks) throw new Error("Проверьте баланс: капитал равен активам за вычетом обязательств, задолженность не превышает соответствующую статью.");
    const old = previous?.balance_sheet;
    if (old && balance.as_of === old.as_of && (Object.keys(balanceFields) as (keyof typeof balanceFields)[]).every(key => old[key] === balance![key])) balance.provenance = old.provenance;
  }
  return {
    currency: "RUB", provenance: source, months,
    initial_cash_kopecks: amount("cash", "Денежный резерв"),
    largest_customer_share_bps: share ? Math.round(Number(share.replace(",", ".")) * 100) : null,
    debt_schedule_known: known === "" ? null : known === "yes", debt_schedule_through: through,
    debt_payments: debtPayments, ...(balance && { balance_sheet: balance }),
  };
}

export function financialReplyReady(value: Financials | null | undefined, periods: string[]) {
  return !!value && value.initial_cash_kopecks != null && value.largest_customer_share_bps != null &&
    value.debt_schedule_known === true && !!value.debt_schedule_through && periods.every(period => {
      const row = value.months?.find(row => row.period === period);
      return !!row && (Object.keys(monthlyFields) as (keyof typeof monthlyFields)[]).every(key => row[key] != null);
    });
}
