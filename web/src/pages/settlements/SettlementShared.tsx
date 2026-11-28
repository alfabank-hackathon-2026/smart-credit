import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { ApiError } from "../../api/problem";
import { date, dateTime, money, rate } from "../../lib/format";
import { entryLabels, statementLabels, type Statement, type WalletEntry } from "../../lib/partnerSettlements";

export function useSettlementRead<T>(read: (signal: AbortSignal) => Promise<T>) {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  const pending = useRef<AbortController | null>(null);
  const load = useCallback(async () => {
    pending.current?.abort();
    const request = new AbortController();
    pending.current = request;
    setLoading(true);
    setError(null);
    try {
      const next = await read(request.signal);
      if (!request.signal.aborted) setData(next);
    } catch (failure) {
      if (!request.signal.aborted) {
        setError(failure);
        // A stale or incomplete financial snapshot must never remain actionable.
        setData(null);
      }
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }, [read]);
  useEffect(() => {
    setData(null);
    void load();
    return () => pending.current?.abort();
  }, [load]);
  return { data, loading, error, load, refresh: () => void load() };
}

export function UnsupportedSettlements() {
  return <section className="panel"><h1>Рублёвые расчёты</h1>
    <p>В автономном демо рублёвые начисления и банковские выплаты не поддерживаются. Откройте кабинет с подключённым сервером.</p>
    <Link to="/agent/coins">История монет прежней программы</Link>
  </section>;
}

export function StatementList({ items, bank = false }: { items: Statement[]; bank?: boolean }) {
  if (!items.length) return <p className="muted">Реестров пока нет.</p>;
  return <div className="settlement-table-wrap"><table className="settlement-table"><caption className="visually-hidden">Месячные реестры</caption>
    <thead><tr><th>Период</th>{bank && <th>Партнёр</th>}<th>Состояние</th><th>Итого</th><th>Версия</th></tr></thead>
    <tbody>{items.map(item => <tr key={item.id}>
      <td><Link to={`${bank ? "/bank/partner-settlements" : "/agent/wallet"}/statements/${item.id}`}>Реестр за {item.period}</Link></td>
      {bank && <td className="settlement-id">{item.partner_id}</td>}<td>{statementLabels[item.status]}</td><td className="settlement-amount">{money(item.total)}</td><td>{item.version}</td>
    </tr>)}</tbody>
  </table></div>;
}

export function EntryTable({ entries, bank = false }: { entries: WalletEntry[]; bank?: boolean }) {
  if (!entries.length) return <p className="muted">Начислений нет.</p>;
  return <div className="settlement-table-wrap"><table className="settlement-table">
    <caption className="visually-hidden">Состав начислений</caption><thead><tr><th>Дата и проводка</th><th>Дело и основание</th><th>Расчёт</th><th>Сумма</th></tr></thead>
    <tbody>{entries.map(entry => <tr key={entry.id}>
      <td>{entry.posted_on ? date(entry.posted_on) : dateTime(entry.recorded_at)}<small className="settlement-id">Проводка: {entry.posting_id ?? "—"}</small><small className="settlement-id">Запись: {entry.id}</small></td>
      <td><strong>{entryLabels[entry.kind]}</strong><small>{bank ? <span className="settlement-id">Дело {entry.case_id}</span> : <Link to={`/agent/wallet/cases/${entry.case_id}`}>Квитанция по сделке</Link>}</small>
        <small className="settlement-id">Заявка {entry.application_id}</small>{entry.loan_id && <small>{bank ? <Link to={`/bank/loans/${entry.loan_id}`}>Открыть кредит</Link> : <span className="settlement-id">Кредит {entry.loan_id}</span>}</small>}
        {entry.reason && <small>{entry.reason}</small>}{entry.original_entry_id && <small className="settlement-id">Исходная запись: {entry.original_entry_id}</small>}
      </td>
      <td>{entry.basis_amount && <span>Выдача {money(entry.basis_amount)}</span>}
        {entry.tariff && <><small>Тариф v{entry.tariff.rule_version} · {rate(entry.tariff.rate_bps)}</small>
          {entry.tariff.incentive && <small>Снимок {entry.tariff.incentive.qualifying_period}: {entry.tariff.incentive.financed_companies} компаний / порог {entry.tariff.incentive.tier_threshold}. Бонус {money(entry.tariff.incentive.bonus)} от {money(entry.tariff.incentive.minimum_funded)}.</small>}</>}
        {entry.statement_id && <small className="settlement-id">Реестр {entry.statement_id}</small>}
      </td><td className="settlement-amount"><strong>{money(entry.amount)}</strong></td>
    </tr>)}</tbody>
  </table></div>;
}

export function assertSettlementId(id: string) {
  if (!id) throw new ApiError(400, "Не указан идентификатор реестра.");
}
