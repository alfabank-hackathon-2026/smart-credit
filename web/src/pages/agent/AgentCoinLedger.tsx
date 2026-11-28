import { useId, useRef, type ReactNode } from "react";
import type { components } from "../../api/generated/agent";
import { agentAssignmentApi } from "../../api/http";
import { call } from "../../api/problem";
import coinIcon from "../../assets/agent/coin.png";
import type { useAssistanceCases } from "../../assistance/useDemo";
import { ErrorNote, Loading } from "../../components/ui";
import { dateTime } from "../../lib/format";
import { useCursorPage } from "../../lib/useCursorPage";
import "./agentCoins.css";

type CoinEntry = components["schemas"]["CoinEntry"];

const reasonLabel: Record<CoinEntry["reason"], string> = {
  PREPARED_APPLICATION_SUBMITTED: "Подготовленная заявка отправлена в банк",
  LOAN_DISBURSED: "Кредит выдан",
  APPLICATION_REJECTED: "Банк отказал по заявке",
};

const fetchCoins = (cursor: string | undefined, signal: AbortSignal) =>
  call(agentAssignmentApi.GET("/agent/coins", { params: { query: { cursor, limit: 20 } }, signal }));
const coinKey = (entry: CoinEntry) => entry.id;
const signedAmount = new Intl.NumberFormat("ru-RU", { signDisplay: "exceptZero" });

type CoinRow = { id: string; reason: string; at: string; amount: number };

function CoinHistory({ balance, children }: { balance?: number; children: ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const balanceText = balance?.toLocaleString("ru-RU");

  return (
    <>
      <button type="button" className="btn btn-secondary agent-coin-button"
        aria-label={balanceText === undefined ? "Исторические монеты" : `Исторические монеты · ${balanceText}`}
        aria-haspopup="dialog" onClick={(event) => {
          event.currentTarget.focus();
          dialog.current?.showModal();
        }}>
        <img src={coinIcon} alt="" width={24} height={24} />
        <span>{balanceText ?? "—"}</span>
      </button>
      <dialog ref={dialog} className="coin-history" aria-labelledby={titleId}>
        <div className="coin-history-header">
          <h2 id={titleId}>Исторические начисления монет</h2>
          <button type="button" className="btn btn-quiet coin-history-close" aria-label="Закрыть"
            onClick={() => dialog.current?.close()}>
            ×
          </button>
        </div>
        <div className="coin-history-body" role="region" aria-label="Начисления" tabIndex={0}>
          {children}
        </div>
      </dialog>
    </>
  );
}

function CoinHistoryRows({ entries }: { entries: CoinRow[] }) {
  if (!entries.length) return <p className="muted">Начислений пока нет.</p>;

  return (
    <ul className="coin-history-list">
      {entries.map(entry => (
        <li key={entry.id}>
          <div>
            <strong>{entry.reason}</strong>
            <time dateTime={entry.at}>{dateTime(entry.at)}</time>
          </div>
          <strong className="coin-history-amount">
            {signedAmount.format(entry.amount)}
            <img src={coinIcon} alt="" width={16} height={16} />
          </strong>
        </li>
      ))}
    </ul>
  );
}

export function AgentCoinLedger() {
  const { page, loading, failure, load } = useCursorPage(fetchCoins, coinKey);
  return (
    <CoinHistory balance={page?.balance}>
      {failure && <ErrorNote error={failure.error} onRetry={() => void load(failure.cursor)} />}
      {!page && loading && <Loading label="Загружаем начисления…" />}
      {page && <>
        <CoinHistoryRows entries={page.items.map(entry => ({
          id: entry.id, reason: reasonLabel[entry.reason], at: entry.occurred_at, amount: entry.amount,
        }))} />
        {!failure && <div className="coin-history-actions">
          {page.next_cursor && <button className="btn btn-secondary" type="button" disabled={loading} onClick={() => void load(page.next_cursor)}>
            {loading ? "Загружаем…" : "Ещё начисления"}
          </button>}
          <button type="button" className="btn btn-quiet" disabled={loading} onClick={() => void load()}>Обновить журнал</button>
        </div>}
      </>}
    </CoinHistory>
  );
}

export function DemoAgentCoinLedger({ cases, loading, error, refresh }: ReturnType<typeof useAssistanceCases>) {
  const entries = cases.flatMap(item => item.coins.map((entry, index) => ({
    id: `${item.id}:${index}`, reason: entry.text, at: entry.at, amount: entry.amount,
  }))).sort((a, b) => b.at.localeCompare(a.at));
  const balance = loading || error ? undefined : entries.reduce((total, entry) => total + entry.amount, 0);

  return (
    <CoinHistory balance={balance}>
      {loading && <Loading label="Загружаем начисления…" />}
      <ErrorNote error={error} onRetry={refresh} />
      {balance !== undefined && <CoinHistoryRows entries={entries} />}
    </CoinHistory>
  );
}
