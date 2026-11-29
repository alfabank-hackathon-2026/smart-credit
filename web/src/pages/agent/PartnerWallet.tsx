import { PayoutDocuments } from "../settlements/PayoutDocuments";
import { useCallback, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import type { components } from "../../api/generated/partner-common";
import { partnerOriginationApi, partnerSettlementApi } from "../../api/http";
import { call } from "../../api/problem";
import { CabinetIcon } from "../../components/CabinetIcon";
import { Dl, ErrorNote, Field, Loading, useTitle } from "../../components/ui";
import { dateTime, money, rate } from "../../lib/format";
import { useCursorPage } from "../../lib/useCursorPage";
import { isUuid } from "../../lib/util";
import { EntryTable, StatementList, useSettlementRead } from "../settlements/SettlementShared";
import "../settlements/settlements.css";

type Schemas = components["schemas"];
const receiptMonth = new Intl.DateTimeFormat("ru-RU", { month: "long", year: "numeric", timeZone: "UTC" });
const entryKey = (entry: Schemas["WalletEntry"]) => entry.id;
const statementKey = (statement: Schemas["Statement"]) => statement.id;
const readAccount = (signal: AbortSignal) => call(partnerOriginationApi.GET("/agent/partner", { signal }));
const readWallet = (signal: AbortSignal) => call(partnerSettlementApi.GET("/agent/wallet", { signal }));
const readEntries = (cursor: string | undefined, signal: AbortSignal) => call(partnerSettlementApi.GET("/agent/wallet/entries", { params: { query: { cursor, limit: 20 } }, signal }));
const readStatements = (cursor: string | undefined, signal: AbortSignal) => call(partnerSettlementApi.GET("/agent/wallet/statements", { params: { query: { cursor, limit: 20 } }, signal }));

function ReceiptLookup() {
  const [id, setId] = useState("");
  const navigate = useNavigate();
  return <section className="panel receipt-lookup">
    <h2>Квитанция по привлечённой сделке</h2>
    <p className="muted">Сотрудник видит своё вознаграждение независимо от доступа к документам заёмщика.</p>
    <form className="receipt-lookup-form" onSubmit={event => { event.preventDefault(); if (isUuid(id.trim())) navigate(`/agent/wallet/cases/${id.trim()}`); }}>
      <Field label="Идентификатор дела" htmlFor="commission-case"><input id="commission-case" value={id} onChange={event => setId(event.target.value)} placeholder="UUID дела" /></Field>
      <button className="btn btn-secondary" disabled={!isUuid(id.trim())}>Открыть квитанцию</button>
    </form>
  </section>;
}

export function PartnerWalletPage() {
  useTitle("Рублёвый кошелёк");
  return <PartnerWalletAccess />;
}

function PartnerWalletAccess() {
  const account = useSettlementRead(readAccount);
  return <div className="settlement-page">
    <h1>Рублёвый кошелёк</h1>
    <ErrorNote error={account.error} onRetry={account.refresh} />
    {account.loading && !account.data && <Loading />}
    {account.data && <>
      <p>{account.data.legal_name} · Получатель по партнёрскому договору</p>
      {account.data.membership.active && account.data.membership.role === "MANAGER"
        ? <ManagerWallet />
        : <p className="muted">Полный кошелёк и согласование реестров доступны менеджеру агентства. Вы можете открыть квитанцию по своей привлечённой сделке.</p>}
    </>}
    <ReceiptLookup />
  </div>;
}

function ManagerWallet() {
  const summary = useSettlementRead(readWallet);
  const entries = useCursorPage(readEntries, entryKey);
  const statements = useCursorPage(readStatements, statementKey);
  const refresh = () => { summary.refresh(); void entries.load(); void statements.load(); };
  const wallet = summary.data;
  return <>
    <button className="btn btn-secondary" disabled={summary.loading || entries.loading || statements.loading} onClick={refresh}>Обновить кошелёк</button>
    <ErrorNote error={summary.error} onRetry={summary.refresh} />
    {summary.loading && !wallet && <Loading />}
    {wallet && <>
      <div className="wallet-balances">
        {([
          ["Прогноз", wallet.forecast, "Оставшаяся ожидаемая комиссия по открытым сделкам. Это ещё не начисление."],
          ["Не включено в реестр", wallet.unsettled, "Проведённые начисления и корректировки, ожидающие закрытия периода."],
          ["К выплате", wallet.payable, "Сумма к перечислению; переводы в обработке сюда не входят."],
          ["В переводе", wallet.in_transfer, "Передано банку, окончательного результата ещё нет."],
          ["Выплачено", wallet.paid, "Только подтверждённые банком выплаты за всё время."],
        ] as const).map(([label, amount, hint]) => <section className="panel wallet-balance" key={label}><h2>{label}</h2><strong>{money(amount)}</strong><p>{hint}</p></section>)}
      </div>
      <p className="muted">Состояние на {dateTime(wallet.as_of)}. Рублёвые суммы показаны отдельно по состояниям и не дублируются между ними.</p>
      {wallet.tier_progress && <section className="panel">
        <h2>Компании за {wallet.tier_progress.period}</h2>
        <p><strong>{wallet.tier_progress.financed_companies} из {wallet.tier_progress.target_companies}</strong> впервые профинансированных компаний. Ставка новых сделок в следующем месяце — {rate(wallet.tier_progress.next_rate_bps)} при достижении порога.</p>
        <progress aria-label="Прогресс тарифа" max={wallet.tier_progress.target_companies} value={Math.min(wallet.tier_progress.financed_companies, wallet.tier_progress.target_companies)} />
        <p className="muted">Несколько траншей одной компании не увеличивают счётчик. Зафиксированные тарифы ранее подтверждённых сделок сохраняются.</p>
      </section>}
    </>}
    <section className="panel"><h2>Месячные реестры</h2>
      <ErrorNote error={statements.failure?.error} onRetry={() => void statements.load(statements.failure?.cursor)} />
      {statements.loading && !statements.page && <Loading />}
      {statements.page && <StatementList items={statements.page.items} />}
      {statements.page?.next_cursor && <button className="btn btn-secondary" disabled={statements.loading} onClick={() => void statements.load(statements.page?.next_cursor)}>Ещё реестры</button>}
    </section>
    <PayoutDocuments bank={false} />
    <section className="panel"><h2>Журнал рублёвых начислений</h2>
      <p>Процент начисляется по проведённым выдачам. Бонус нового клиента отражается отдельной строкой.</p>
      <ErrorNote error={entries.failure?.error} onRetry={() => void entries.load(entries.failure?.cursor)} />
      {entries.loading && !entries.page && <Loading />}
      {entries.page && <EntryTable entries={entries.page.items} />}
      {entries.page?.next_cursor && <button className="btn btn-secondary" disabled={entries.loading} onClick={() => void entries.load(entries.page?.next_cursor)}>Ещё начисления</button>}
    </section>
  </>;
}

export function CaseCommissionPage() {
  const { id = "" } = useParams();
  useTitle("Квитанция по сделке");
  return <CaseReceipt key={id} id={id} />;
}

function ReceiptCaseNumber({ id }: { id: string }) {
  const [copyState, setCopyState] = useState<"idle" | "copied" | "manual">("idle");
  async function copy() {
    try {
      await navigator.clipboard.writeText(id);
      setCopyState("copied");
    } catch {
      setCopyState("manual");
    }
  }
  return <div className="receipt-case-number">
    <span title={id}>Дело {isUuid(id) && copyState !== "manual" ? `${id.slice(0, 8)}…${id.slice(-4)}` : id}</span>
    <button className="btn btn-quiet btn-sm" onClick={copy} aria-label="Скопировать номер дела" title="Скопировать номер дела"><CabinetIcon icon="copy" /></button>
    <span role="status">{copyState === "copied" && "Скопировано"}{copyState === "manual" && "Выделите и скопируйте номер вручную"}</span>
  </div>;
}

function CaseReceipt({ id }: { id: string }) {
  const read = useCallback((signal: AbortSignal) => call(partnerSettlementApi.GET("/agent/wallet/cases/{case_id}", { params: { path: { case_id: id } }, signal })), [id]);
  const receipt = useSettlementRead(read);
  const item = receipt.data;
  const bonusLabels = { PENDING_BANK: "Ожидаем решение банка", INELIGIBLE: "Не предусмотрен", BELOW_THRESHOLD: "Порог выдачи ещё не достигнут", EARNED: "Начислен", REVERSED: "Сторнирован" };
  return <div className="settlement-page case-receipt">
    <Link className="receipt-back" to="/agent/wallet"><CabinetIcon icon="arrowLeft" />К кошельку</Link>
    <header>
      <div className="receipt-title"><h1>Квитанция по сделке</h1>
        {item && <button className="btn btn-secondary btn-sm" disabled={receipt.loading} onClick={receipt.refresh}><CabinetIcon icon="refresh" />Обновить</button>}
      </div>
      <ReceiptCaseNumber id={id} />
    </header>
    <ErrorNote error={receipt.error} onRetry={receipt.refresh} />
    {receipt.loading && !item && <Loading />}
    {item && <>
      <div className="receipt-balances">
        {([["earned", "Начислено"], ["paid", "Выплачено"], ["forecast", "Оставшийся прогноз"]] as const).map(([field, label]) =>
          <section key={field} className="panel wallet-balance receipt-balance">
            <div><h2>{label}</h2><strong>{money(item[field])}</strong></div>
            {field === "forecast" && <span className="receipt-icon receipt-icon-red"><CabinetIcon icon="trend" /></span>}
          </section>)}
      </div>
      <div className="receipt-terms">
        {item.tariff && <ReceiptTariff tariff={item.tariff} />}
        <section className="panel">
          <div className="receipt-card-heading"><span className="receipt-icon"><CabinetIcon icon="gift" /></span><h2>Бонус нового клиента</h2></div>
          <p className="receipt-card-value">{item.new_customer_bonus_status ? bonusLabels[item.new_customer_bonus_status] : "Не определён"}</p>
        </section>
      </div>
      {item.attribution && <details className="panel receipt-details">
        <summary><span className="receipt-icon receipt-icon-blue"><CabinetIcon icon="folder" /></span>
          <span><strong>Детали сделки</strong><small>Заявка, сотрудник и дата подтверждения</small></span>
        </summary>
        <Dl items={[["Заявка", item.attribution.application_id], ["Сотрудник привлечения", item.attribution.originating_agent_id], ["Атрибуция подтверждена", dateTime(item.attribution.fixed_at)]]} />
      </details>}
    </>}
  </div>;
}

function ReceiptTariff({ tariff }: { tariff: Schemas["Tariff"] }) {
  const incentive = tariff.incentive;
  const periodStart = Date.parse(incentive?.qualifying_period + "-01T00:00:00Z");
  return <section className="panel">
    <div className="receipt-card-heading"><span className="receipt-icon receipt-icon-red"><CabinetIcon icon="percent" /></span>
      <h2>Тариф <small>v{tariff.rule_version}</small></h2>
    </div>
    <p className="receipt-card-value"><strong>{rate(tariff.rate_bps)}</strong> от проведённой выдачи</p>
    {incentive && <details className="receipt-conditions">
      <summary>Условия тарифа</summary>
      <Dl items={[["Расчётный месяц", Number.isFinite(periodStart) ? receiptMonth.format(periodStart) : incentive.qualifying_period], ["Компаний за месяц", `${incentive.financed_companies} из ${incentive.tier_threshold}`],
        ["Бонус нового клиента", money(incentive.bonus)], ["Минимальная сумма выдачи для бонуса", money(incentive.minimum_funded)]]} />
    </details>}
  </section>;
}
