import type { ClientStatus } from "../../api/types";
import { Pipeline } from "../../components/Pipeline";
import { clientStatusTone, type Tone } from "../../lib/labels";
import type { Schema } from "./api";

const stations = ["Новое дело", "Подготовка заявки", "Передача в банк", "Рассмотрение", "Условия банка", "Подписание", "Выдача"];

const caseSteps: Record<Exclude<Schema["CaseStatus"], "CLOSED">, { current: number; tone: Tone; currentLabel?: string; waiting?: boolean }> = {
  AVAILABLE: { current: 0, tone: "neutral" },
  IN_PROGRESS: { current: 1, tone: "progress" },
  AWAITING_CLIENT: { current: 1, tone: "attention", currentLabel: "Подготовлено к подаче" },
  LINKING: { current: 2, tone: "progress", waiting: true },
  LINKED: { current: 2, tone: "progress" },
};

const bankSteps: Record<ClientStatus, { current: number; currentLabel?: string; waiting?: boolean; stopped?: boolean }> = {
  DRAFT: { current: 2, currentLabel: "Подготовка к отправке" },
  SUBMITTED: { current: 2, currentLabel: "Передано в банк", waiting: true },
  UNDER_REVIEW: { current: 3, waiting: true },
  NEEDS_INFO: { current: 3, currentLabel: "Банк запросил данные" },
  TERMS_NEGOTIATION: { current: 4, currentLabel: "Согласование условий" },
  OFFER_AVAILABLE: { current: 4, currentLabel: "Предложение банка" },
  FORMALIZING: { current: 5 },
  DISBURSED: { current: 6, currentLabel: "Деньги выданы" },
  REJECTED: { current: 4, currentLabel: "Банк отказал", stopped: true },
  CLOSED: { current: 4, currentLabel: "Заявка закрыта", stopped: true },
};

export function CaseProgress({ status, applicationStatus }: { status: Schema["CaseStatus"]; applicationStatus?: string }) {
  if (status === "CLOSED") return null;
  const bankStatus = applicationStatus as ClientStatus | undefined;
  const step = status === "LINKED" && bankStatus && Object.hasOwn(bankSteps, bankStatus)
    ? { ...bankSteps[bankStatus], tone: clientStatusTone[bankStatus] }
    : caseSteps[status];
  return <Pipeline title="Этапы дела" stations={stations} {...step} />;
}
