import type { components } from "../api/generated/partner-common";

type Schemas = components["schemas"];
export type Statement = Schemas["Statement"];
export type WalletEntry = Schemas["WalletEntry"];
export type Payout = Schemas["Payout"];

export const statementLabels: Record<Statement["status"], string> = {
  REVIEW: "На согласовании", DISPUTED: "Есть возражение", APPROVED: "Согласован", PAYING: "Перевод выполняется", PAID: "Оплачен", CARRIED_FORWARD: "Остаток перенесён",
};
export const payoutLabels: Record<Payout["status"], string> = {
  PENDING: "Ожидаем подтверждение банка", UNKNOWN: "Результат уточняется", FAILED: "Перевод отклонён", PAID: "Оплата подтверждена банком",
};
export const entryLabels: Record<WalletEntry["kind"], string> = {
  ACCRUAL: "Комиссия за выдачу", NEW_CUSTOMER_BONUS: "Бонус за нового клиента", REVERSAL: "Техническое сторно", ADJUSTMENT: "Корректировка",
};

export function canStartPayout(statement: Statement): boolean {
  return statement.status === "APPROVED" && statement.total.amount_kopecks > 0 && !statement.payout_id;
}
export function payoutUnresolved(payout: Payout): boolean {
  return payout.status === "PENDING" || payout.status === "UNKNOWN";
}
export function statementBalances(statement: Statement, entries: WalletEntry[]): boolean {
  const ids = new Set(entries.map(entry => entry.id));
  if (ids.size !== entries.length || entries.some(entry => entry.statement_id !== statement.id)) return false;
  const total = entries.reduce((sum, entry) => sum + entry.amount.amount_kopecks, statement.opening_carry.amount_kopecks);
  return Number.isSafeInteger(total) && total === statement.total.amount_kopecks;
}
export function currentMoscowMonth(now = new Date()): string {
  const parts = new Intl.DateTimeFormat("en", { timeZone: "Europe/Moscow", year: "numeric", month: "2-digit" }).formatToParts(now);
  return `${parts.find(part => part.type === "year")!.value}-${parts.find(part => part.type === "month")!.value}`;
}
