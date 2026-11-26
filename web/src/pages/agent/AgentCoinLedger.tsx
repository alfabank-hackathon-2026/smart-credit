import type { components } from "../../api/generated/agent";
import { agentAssignmentApi } from "../../api/http";
import { call } from "../../api/problem";
import { ErrorNote, Loading } from "../../components/ui";
import { caseNumber, dateTime } from "../../lib/format";
import { useCursorPage } from "../../lib/useCursorPage";

type CoinEntry = components["schemas"]["CoinEntry"];

const reasonLabel: Record<CoinEntry["reason"], string> = {
  PREPARED_APPLICATION_SUBMITTED: "Подготовленная заявка отправлена в банк",
  LOAN_DISBURSED: "Кредит выдан",
  APPLICATION_REJECTED: "Банк отказал по заявке",
};

const fetchCoins = (cursor: string | undefined, signal: AbortSignal) =>
  call(agentAssignmentApi.GET("/agent/coins", { params: { query: { cursor, limit: 20 } }, signal }));
const coinKey = (entry: CoinEntry) => entry.id;

export function AgentCoinLedger() {
  const { page, loading, failure, load } = useCursorPage(fetchCoins, coinKey);
  return (
    <details className="panel agent-disclosure">
      <summary>Условные монеты{page && ` · ${page.balance.toLocaleString("ru-RU")}`}</summary>
      <p className="muted">Баланс в условных единицах за сопровождение заявок.</p>
      {failure && <ErrorNote error={failure.error} onRetry={() => void load(failure.cursor)} />}
      {!page && loading && <Loading label="Загружаем начисления…" />}
      {page && <>
        {page.items.length === 0 ? <p>Начислений пока нет.</p> :
          <ul className="agent-ledger">
            {page.items.map(entry => (
              <li key={entry.id}>
                <div>
                  <strong>{reasonLabel[entry.reason]}</strong>
                  <small>Заявка №{caseNumber(entry.application_id)} · сопровождение №{caseNumber(entry.assistance_id)}</small>
                  <small><time dateTime={entry.occurred_at}>{dateTime(entry.occurred_at)}</time></small>
                </div>
                <strong>+{entry.amount}</strong>
              </li>
            ))}
          </ul>}
        {!failure && <div className="agent-buttons">
          {page.next_cursor && <button className="btn btn-secondary" type="button" disabled={loading} onClick={() => void load(page.next_cursor)}>
            {loading ? "Загружаем…" : "Ещё начисления"}
          </button>}
          <button type="button" className="btn btn-quiet" disabled={loading} onClick={() => void load()}>Обновить журнал</button>
        </div>}
      </>}
    </details>
  );
}
