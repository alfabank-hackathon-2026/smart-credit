import type { BankStatus, ClientStatus } from "../api/types";
import { bankStatusLabel, clientStatusLabel, type Tone } from "../lib/labels";

type Props = {
  title?: string;
  stations: string[];
  current: number;
  currentLabel?: string;
  tone: Tone;
  waiting?: boolean;
  stopped?: boolean;
};

const stateText = { done: ", пройден", current: ", текущий этап", todo: ", впереди", skipped: ", не будет пройден" };

export function Pipeline({ title = "Этапы заявки", stations, current, currentLabel, tone, waiting, stopped }: Props) {
  return (
    <section className="panel application-progress">
      <h2>{title}</h2>
      <ol className={`track track-${tone}`} aria-label={title}>
        {stations.map((label, i) => {
          const state = i < current ? "done" : i === current ? "current" : stopped ? "skipped" : "todo";
          return (
            <li key={label} className={`station station-${state}${state === "current" && waiting ? " station-waiting" : ""}`} aria-current={state === "current" ? "step" : undefined}>
              <span className="station-dot" aria-hidden />
              <span className="station-label">{state === "current" && currentLabel ? currentLabel : label}</span>
              <span className="visually-hidden">{stateText[state]}</span>
            </li>
          );
        })}
      </ol>
    </section>
  );
}

const clientStations = ["Черновик", "Отправлена", "Рассмотрение", "Решение банка", "Оформление", "Деньги на счёте"];

const clientIndex: Record<ClientStatus, number> = {
  DRAFT: 0,
  SUBMITTED: 1,
  UNDER_REVIEW: 2,
  NEEDS_INFO: 2,
  TERMS_NEGOTIATION: 3,
  OFFER_AVAILABLE: 3,
  REJECTED: 3,
  CLOSED: 3,
  FORMALIZING: 4,
  DISBURSED: 5,
};

const clientTone: Record<ClientStatus, Tone> = {
  DRAFT: "neutral",
  SUBMITTED: "progress",
  UNDER_REVIEW: "progress",
  NEEDS_INFO: "attention",
  TERMS_NEGOTIATION: "progress",
  OFFER_AVAILABLE: "success",
  FORMALIZING: "success",
  DISBURSED: "success",
  REJECTED: "danger",
  CLOSED: "muted",
};

export function ClientPipeline({ status, waiting, creditLine, lineOpened }: { status: ClientStatus; waiting: boolean; creditLine?: boolean; lineOpened?: boolean }) {
  return (
    <Pipeline
      stations={creditLine ? [...clientStations.slice(0, -1), "Открытие линии"] : clientStations}
      current={lineOpened ? clientIndex.DISBURSED : clientIndex[status]}
      currentLabel={lineOpened ? "Линия открыта" : clientStatusLabel[status]}
      tone={clientTone[status]}
      waiting={waiting && !lineOpened}
      stopped={status === "REJECTED" || status === "CLOSED"}
    />
  );
}

const bankStations = ["Получена", "Полнота", "Источники", "Скоринг", "Решение", "Оформление", "Выдача"];

const bankIndex: Record<BankStatus, number> = {
  SUBMITTED: 0,
  VALIDATION: 1,
  NEEDS_INFO: 1,
  ENRICHMENT: 2,
  SCORING: 3,
  DECISION: 4,
  MANUAL_REVIEW: 4,
  OFFER: 4,
  COUNTER_OFFER: 4,
  AGENT_NEGOTIATION: 4,
  REJECTED: 4,
  CANCELLED: 4,
  EXPIRED: 4,
  OFFER_ACCEPTED: 5,
  SIGNING: 5,
  DISBURSED: 6,
};

const bankTone: Record<BankStatus, Tone> = {
  SUBMITTED: "progress",
  VALIDATION: "progress",
  NEEDS_INFO: "attention",
  ENRICHMENT: "progress",
  SCORING: "progress",
  DECISION: "progress",
  MANUAL_REVIEW: "attention",
  OFFER: "success",
  COUNTER_OFFER: "success",
  AGENT_NEGOTIATION: "progress",
  OFFER_ACCEPTED: "success",
  SIGNING: "success",
  DISBURSED: "success",
  REJECTED: "danger",
  CANCELLED: "muted",
  EXPIRED: "muted",
};

const automatic: BankStatus[] = ["SUBMITTED", "VALIDATION", "ENRICHMENT", "SCORING", "DECISION", "SIGNING"];

export function BankPipeline({ status, lineOpened }: { status: BankStatus; lineOpened?: boolean }) {
  return (
    <Pipeline
      stations={bankStations}
      current={lineOpened ? bankIndex.DISBURSED : bankIndex[status]}
      currentLabel={lineOpened ? "Линия открыта" : bankStatusLabel[status]}
      tone={bankTone[status]}
      waiting={!lineOpened && automatic.includes(status)}
      stopped={status === "REJECTED" || status === "CANCELLED" || status === "EXPIRED"}
    />
  );
}
