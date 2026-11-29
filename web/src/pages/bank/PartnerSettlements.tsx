import { activeScenario } from "../../demo/scenarios";
import { useCallback, useState } from "react";
import { useNavigate } from "react-router-dom";
import type { components } from "../../api/generated/partner-common";
import { isMock, partnerSettlementApi } from "../../api/http";
import { call } from "../../api/problem";
import { ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { ActiveFilters } from "../../components/ActiveFilters";
import { money } from "../../lib/format";
import { currentMoscowMonth, statementLabels } from "../../lib/partnerSettlements";
import { useCursorPage } from "../../lib/useCursorPage";
import { useIntents } from "../../lib/util";
import { StatementList } from "../settlements/SettlementShared";
import "../settlements/settlements.css";

type Schemas = components["schemas"];
const statementKey = (item: Schemas["Statement"]) => item.id;
const partnerKey = (item: Schemas["UnsettledPartner"]) => item.partner_id;

export function BankPartnerSettlementsPage() {
  useTitle("Расчёты с партнёрами");
  return isMock && !activeScenario?.id.startsWith("commission") ? <section className="panel"><h1>Расчёты с партнёрами</h1><p>Закрытие периода и банковские выплаты доступны при подключении к серверу. Автономное демо не проводит рублёвые расчёты.</p></section> : <BankSettlements />;
}

function BankSettlements() {
  const navigate = useNavigate();
  const action = useAction();
  const intent = useIntents();
  const [periodDraft, setPeriodDraft] = useState(currentMoscowMonth);
  const [period, setPeriod] = useState(periodDraft);
  const [partnerDraft, setPartnerDraft] = useState("");
  const [partner, setPartner] = useState("");
  const [statusDraft, setStatusDraft] = useState<Schemas["StatementStatus"] | "">("");
  const [status, setStatus] = useState(statusDraft);
  const readPartners = useCallback((cursor: string | undefined, signal: AbortSignal) => call(partnerSettlementApi.GET("/backoffice/partner-settlements/unsettled-partners", {
    params: { query: { period, limit: 20, cursor } }, signal,
  })), [period]);
  const readStatements = useCallback((cursor: string | undefined, signal: AbortSignal) => call(partnerSettlementApi.GET("/backoffice/partner-settlements/statements", {
    params: { query: { period, partner_id: partner || undefined, status: status || undefined, limit: 20, cursor } }, signal,
  })), [period, partner, status]);
  const partners = useCursorPage(readPartners, partnerKey);
  const statements = useCursorPage(readStatements, statementKey);
  const busy = action.busy || partners.loading || statements.loading;
  const defaultPeriod = currentMoscowMonth();
  function clearPeriod() {
    setPeriodDraft(defaultPeriod);
    setPeriod(defaultPeriod);
  }
  function clearPartner() {
    setPartnerDraft("");
    setPartner("");
  }
  function clearStatus() {
    setStatusDraft("");
    setStatus("");
  }
  function resetFilters() {
    clearPeriod();
    clearPartner();
    clearStatus();
  }
  function filter() {
    if (!/^[0-9]{4}-(0[1-9]|1[0-2])$/.test(periodDraft)) return;
    if (periodDraft === period && partner === partnerDraft.trim() && status === statusDraft) {
      void partners.load(); void statements.load();
    }
    setPeriod(periodDraft); setPartner(partnerDraft.trim()); setStatus(statusDraft);
  }
  async function close(item: Schemas["UnsettledPartner"]) {
    if (busy) return;
    await action.run(async () => {
      const statement = await intent(`close:${item.partner_id}:${item.period}`).send(key => call(partnerSettlementApi.POST("/backoffice/partner-settlements/statements", {
        params: { header: { "Idempotency-Key": key } }, body: { partner_id: item.partner_id, period: item.period },
      })));
      navigate(`/bank/partner-settlements/statements/${statement.id}`);
    });
  }
  return <div className="settlement-page">
    <h1>Расчёты с партнёрами</h1>
    <form className="panel settlement-filters" onSubmit={event => { event.preventDefault(); filter(); }}>
      <Field label="Расчётный период" htmlFor="settlement-period"><input type="month" id="settlement-period" required value={periodDraft} onChange={event => setPeriodDraft(event.target.value)} /></Field>
      <Field label="Партнёр в реестрах" htmlFor="settlement-partner"><input id="settlement-partner" value={partnerDraft} onChange={event => setPartnerDraft(event.target.value)} placeholder="Все партнёры или UUID" /></Field>
      <Field label="Состояние реестра" htmlFor="settlement-status"><Select id="settlement-status" value={statusDraft} onChange={event => setStatusDraft(event.target.value as typeof statusDraft)}><option value="">Все состояния</option>{Object.entries(statementLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</Select></Field>
      <button className="btn btn-secondary" disabled={busy}>Найти / обновить</button>
    </form>
    <ActiveFilters resetControlId="settlement-period" onReset={resetFilters} disabled={action.busy} filters={[
      { key: "period", label: "Период", value: period !== defaultPeriod && period, controlId: "settlement-period", onRemove: clearPeriod },
      { key: "partner", label: "Партнёр", value: partner, controlId: "settlement-partner", onRemove: clearPartner },
      { key: "status", label: "Состояние реестра", value: status && statementLabels[status], controlId: "settlement-status", onRemove: clearStatus },
    ]} />
    <ErrorNote error={action.error} />
    <section className="panel"><h2>Партнёры для закрытия за {period}</h2>
      <p>Закрытие включает ещё не распределённые начисления и входящий перенос. Месяцы закрываются по порядку. После закрытия менеджер партнёра согласует реестр.</p>
      <ErrorNote error={partners.failure?.error} onRetry={() => void partners.load(partners.failure?.cursor)} />
      {!partners.page && partners.loading && <Loading />}
      {partners.page && (!partners.page.items.length ? <p>Нет партнёров с начислениями или переносом для закрытия.</p> : <div className="settlement-table-wrap"><table className="settlement-table"><thead><tr><th>Партнёр</th><th>Записей</th><th>Баланс</th><th>Действие</th></tr></thead><tbody>
        {partners.page.items.map(item => <tr key={item.partner_id}><td><strong>{item.legal_name}</strong><small className="settlement-id">{item.partner_id}</small></td><td>{item.entry_count}</td><td className="settlement-amount">{money(item.balance)}</td><td><button className="btn btn-primary btn-sm" disabled={busy} onClick={() => void close(item)}>Закрыть {item.period}</button></td></tr>)}
      </tbody></table></div>)}
      {partners.page?.next_cursor && <button className="btn btn-secondary" disabled={busy} onClick={() => void partners.load(partners.page?.next_cursor)}>Ещё партнёры</button>}
    </section>
    <section className="panel"><h2>Реестры за {period}</h2>
      <ErrorNote error={statements.failure?.error} onRetry={() => void statements.load(statements.failure?.cursor)} />
      {!statements.page && statements.loading && <Loading />}
      {statements.page && <StatementList items={statements.page.items} bank />}
      {statements.page?.next_cursor && <button className="btn btn-secondary" disabled={busy} onClick={() => void statements.load(statements.page?.next_cursor)}>Ещё реестры</button>}
    </section>
  </div>;
}
