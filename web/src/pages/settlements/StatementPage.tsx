import { PayoutDocuments } from "./PayoutDocuments";
import { activeScenario } from "../../demo/scenarios";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { isMock, partnerSettlementApi } from "../../api/http";
import { call } from "../../api/problem";
import { readStatement, versioned } from "../../api/partnerSettlements";
import { Dl, ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { dateTime, money } from "../../lib/format";
import { canStartPayout, payoutLabels, payoutUnresolved, statementLabels } from "../../lib/partnerSettlements";
import { useIntents, usePolling } from "../../lib/util";
import { assertSettlementId, EntryTable, UnsupportedSettlements, useSettlementRead } from "./SettlementShared";
import "./settlements.css";

export function PartnerStatementPage({ bank = false }: { bank?: boolean }) {
  const { id = "" } = useParams();
  useTitle("Месячный реестр");
  return isMock && !activeScenario?.id.startsWith("commission") ? <UnsupportedSettlements /> : <StatementDetail key={`${bank}:${id}`} id={id} bank={bank} />;
}

function StatementDetail({ id, bank }: { id: string; bank: boolean }) {
  const read = useCallback((signal: AbortSignal) => { assertSettlementId(id); return readStatement(id, bank, signal); }, [id, bank]);
  const card = useSettlementRead(read);
  const action = useAction();
  const intent = useIntents();
  const [startedPayout, setStartedPayout] = useState<string>();
  const [disputedEntry, setDisputedEntry] = useState("");
  const [reason, setReason] = useState("");
  const statement = card.data?.data;
  const etag = card.data?.etag;
  const disabled = card.loading || action.busy;
  async function approve() {
    if (!statement || !etag || disabled || statement.status !== "REVIEW") return;
    await action.run(async () => {
      await intent(`approve:${id}:${etag}`).send(key => call(partnerSettlementApi.POST("/agent/wallet/statements/{statement_id}/approve", {
        params: { path: { statement_id: id }, header: { "Idempotency-Key": key, "If-Match": etag } },
      })));
      await card.load();
    });
  }
  async function dispute() {
    if (!statement || !etag || disabled || !reason.trim() || !disputedEntry) return;
    await action.run(async () => {
      await intent(`dispute:${id}:${etag}:${disputedEntry}:${reason.trim()}`).send(key => call(partnerSettlementApi.POST("/agent/wallet/statements/{statement_id}/dispute", {
        params: { path: { statement_id: id }, header: { "Idempotency-Key": key, "If-Match": etag } }, body: { entry_id: disputedEntry, reason: reason.trim() },
      })));
      setReason("");
      await card.load();
    });
  }
  async function startPayout() {
    if (!statement || !etag || disabled || !canStartPayout(statement)) return;
    await action.run(async () => {
      const payout = await intent(`payout:${id}:${etag}`).send(key => call(partnerSettlementApi.POST("/backoffice/partner-settlements/statements/{statement_id}/payout", {
        params: { path: { statement_id: id }, header: { "Idempotency-Key": key, "If-Match": etag } },
      })));
      setStartedPayout(payout.id);
      await card.load();
    });
  }
  async function resolve() {
    if (!statement || !etag || disabled || !reason.trim()) return;
    await action.run(async () => {
      await intent(`resolve:${id}:${etag}:${reason.trim()}`).send(key => call(partnerSettlementApi.POST("/backoffice/partner-settlements/statements/{statement_id}/resolve-dispute", {
        params: { path: { statement_id: id }, header: { "Idempotency-Key": key, "If-Match": etag } }, body: { reason: reason.trim() },
      })));
      setReason("");
      await card.load();
    });
  }
  const payoutId = statement?.payout_id ?? startedPayout;
  return <div className="settlement-page">
    <Link to={bank ? "/bank/partner-settlements" : "/agent/wallet"}>{bank ? "К расчётам с партнёрами" : "К кошельку"}</Link>
    <div className="settlement-heading"><h1>Реестр{statement && ` за ${statement.period}`}</h1><button className="btn btn-secondary" disabled={disabled} onClick={card.refresh}>Обновить реестр</button></div>
    <ErrorNote error={card.error} onRetry={card.refresh} /><ErrorNote error={action.error} />
    {card.loading && !statement && <Loading />}
    {statement && card.data && <>
      <section className="panel">
        <h2>{statementLabels[statement.status]}</h2>
        <Dl items={[["Итого по реестру", money(statement.total)], ["Входящий перенос", money(statement.opening_carry)], ["Версия", statement.version], ["Получатель", statement.partner_id], ["Сформирован", dateTime(statement.opened_at)], ...(statement.approved_at ? [["Согласован", dateTime(statement.approved_at)] as [string, string]] : [])]} />
        <p className="settlement-id">Реестр {id}</p>
        {statement.dispute_reason && <p className="note">Возражение: {statement.dispute_reason}</p>}
        {statement.resolution && <p>Ответ банка: {statement.resolution}</p>}
        {statement.status === "REVIEW" && !bank && <>
          <p>Проверьте все {card.data.entries.length} записей ниже и входящий перенос. Согласование относится к показанной версии {statement.version}.</p>
          {statement.total.amount_kopecks <= 0 && <p>После согласования неположительный остаток будет перенесён в следующий период.</p>}
          <button className="btn btn-primary" disabled={disabled} onClick={() => void approve()}>Согласовать реестр</button>
          {card.data.entries.length > 0 && <details className="archive"><summary>Возразить по записи</summary>
            <div className="archive-items">
              <Field label="Запись реестра" htmlFor="dispute-entry"><Select id="dispute-entry" value={disputedEntry} onChange={event => setDisputedEntry(event.target.value)} disabled={action.busy}>
                <option value="">Выберите запись</option>{card.data.entries.map(entry => <option key={entry.id} value={entry.id}>{entry.id} · {money(entry.amount)}</option>)}
              </Select></Field>
              <Field label="Причина возражения" htmlFor="dispute-reason"><textarea id="dispute-reason" maxLength={1000} value={reason} onChange={event => setReason(event.target.value)} disabled={action.busy} /></Field>
              <button className="btn btn-secondary" disabled={disabled || !disputedEntry || !reason.trim()} onClick={() => void dispute()}>Отправить возражение</button>
            </div>
          </details>}
        </>}
        {bank && statement.status === "REVIEW" && <p>Ожидается согласование менеджером партнёра в его кошельке.</p>}
        {bank && statement.status === "DISPUTED" && <>
          <Field label="Ответ на возражение" htmlFor="resolve-reason"><textarea id="resolve-reason" value={reason} maxLength={1000} disabled={action.busy} onChange={event => setReason(event.target.value)} /></Field>
          <button className="btn btn-secondary" disabled={disabled || !reason.trim()} onClick={() => void resolve()}>Вернуть на согласование</button>
        </>}
        {bank && canStartPayout(statement) && <>
          <p>Согласовано к перечислению {money(statement.total)}. {isMock ? "После запуска откройте историю заявок на выплату." : "Результат мок-перевода подтвердит банк."}</p>
          <button className="btn btn-primary" disabled={disabled} onClick={() => void startPayout()}>Начать банковскую выплату</button>
        </>}
        {payoutId && <PayoutDocuments bank={bank} payoutId={payoutId} />}
        {payoutId && <PayoutPanel key={payoutId} id={payoutId} bank={bank} onChange={card.load} />}
      </section>
      <section className="panel"><h2>Точный состав реестра</h2><p>Все включённые записи: {card.data.entries.length}. Итог равен сумме записей и входящего переноса.</p><EntryTable entries={card.data.entries} bank={bank} /></section>
    </>}
  </div>;
}

function PayoutPanel({ id, bank, onChange }: { id: string; bank: boolean; onChange: () => Promise<void> }) {
  const read = useCallback((signal: AbortSignal) => versioned(partnerSettlementApi.GET(bank ? "/backoffice/partner-settlements/payouts/{payout_id}" : "/agent/wallet/payouts/{payout_id}", { params: { path: { payout_id: id } }, signal })), [id, bank]);
  const payout = useSettlementRead(read);
  const action = useAction();
  const intent = useIntents();
  const item = payout.data?.data;
  const unresolved = !isMock && !!item && payoutUnresolved(item);
  const observedStatus = useRef<string | undefined>(undefined);
  // Refresh the statement after the server confirms a changed outcome.
  usePolling(async () => {
    if (action.busy) return;
    await payout.load();
  }, 3000, unresolved);
  useEffect(() => {
    if (!item || item.status === observedStatus.current) return;
    const previous = observedStatus.current;
    observedStatus.current = item.status;
    if (previous !== undefined || item.status === "PAID") void onChange();
  }, [item?.status, onChange]);
  async function command(kind: "retry" | "reconcile") {
    if (!item || !payout.data || action.busy || payout.loading) return;
    const etag = payout.data.etag;
    await action.run(async () => {
      await intent(`${kind}:${id}:${etag}`).send(key => call(partnerSettlementApi.POST(kind === "retry" ? "/backoffice/partner-settlements/payouts/{payout_id}/retry" : "/backoffice/partner-settlements/payouts/{payout_id}/reconcile", {
        params: { path: { payout_id: id }, header: { "Idempotency-Key": key, "If-Match": etag } },
      })));
      await payout.load();
      await onChange();
    });
  }
  return <div className="settlement-payout">
    <h3>Банковский перевод</h3><ErrorNote error={payout.error} onRetry={payout.refresh} /><ErrorNote error={action.error} />
    {!item && payout.loading && <Loading />}
    {item && <>
      <p role="status"><strong>{payoutLabels[item.status]}</strong> · {money(item.amount)}</p>
      <p className="settlement-id">Перевод {item.id}<br />Попытка {item.attempt_id}{item.mock_transfer_id && <><br />Банковская операция {item.mock_transfer_id}</>}</p>
      {item.confirmed_at && <p>Подтверждён {dateTime(item.confirmed_at)}</p>}{item.reason && <p>{item.reason}</p>}
      {unresolved && <p>Проверяем результат каждые 3 секунды. До подтверждения сумма остаётся в переводе.</p>}
      {item.status === "FAILED" && <p>Сумма вернулась к выплате. Повтор создаст новую попытку того же перевода.</p>}
      <div className="settlement-actions">
        <button className="btn btn-secondary" disabled={payout.loading || action.busy} onClick={payout.refresh}>Проверить перевод</button>
        {bank && unresolved && <button className="btn btn-secondary" disabled={payout.loading || action.busy} onClick={() => void command("reconcile")}>Сверить с банком</button>}
        {bank && item.status === "FAILED" && <button className="btn btn-primary" disabled={payout.loading || action.busy} onClick={() => void command("retry")}>Повторить выплату</button>}
      </div>
    </>}
  </div>;
}
