import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { creditApi } from "../../api/http";
import type { components } from "../../api/generated/client-credit";
import { ApiError, assertPage, call, toApiError } from "../../api/problem";
import { Archive, Badge, Dl, ErrorNote, Field, Loading, Select, useTitle } from "../../components/ui";
import { date, dateTime, money, rate } from "../../lib/format";
import { BankLoanDecision } from "../bank/LoanDecision";
import { CabinetIcon } from "../../components/CabinetIcon";
import { ClientLoanOverview, ClientLoanEvents } from "./ClientLoanOverview";
import { LoanOperations, repaymentKinds } from "./LoanOperations";
import { usePolling } from "../../lib/util";
import { useCursorPage } from "../../lib/useCursorPage";
import { CreditTermsView, SecuritiesView } from "./CreditTerms";
import { ActiveFilters } from "../../components/ActiveFilters";

type Schemas = components["schemas"];
type Loan = Schemas["Loan"];
type Histories = { schedule: Schemas["ScheduleEntry"][]; tranches: Schemas["TrancheRequest"][]; repayments: Schemas["Repayment"][]; transactions: Schemas["LoanTransaction"][] };
const historyPaths = { schedule: "schedule", tranches: "tranche-requests", repayments: "repayments", transactions: "transactions" } as const;
type HistoryKey = keyof Histories;
type PageState = { cursor?: string; seen: string[] };
type Card = Histories & { loan: Loan; etag: string; pages: Record<HistoryKey, PageState> };
const loanStatus = { ACTIVE: "Действует", OVERDUE: "Есть просрочка", REPAID: "Задолженность погашена", CLOSED: "Закрыт" };
const loanStatusTone = { ACTIVE: "success", OVERDUE: "danger", REPAID: "muted", CLOSED: "muted" } as const;
const operationStatus = { PENDING: "Ожидает решения банка", DISBURSED: "Выдан", POSTED: "Проведён", REJECTED: "Отклонён" };
const scheduleStatus = { PLANNED: "По графику", PARTIALLY_PAID: "Оплачен частично", PAID: "Оплачен", OVERDUE: "Просрочен" };
const transactionKinds = { DISBURSEMENT: "Выдача", INTEREST_ACCRUAL: "Начисление процентов", REPAYMENT: "Погашение" };

type Transaction = Schemas["LoanTransaction"];
const postingColumns = [
  { label: "Бизнес-дата", value: (row: Transaction) => date(row.business_date) },
  { label: "Время проведения", value: (row: Transaction) => dateTime(row.posted_at) },
  { label: "Операция", value: (row: Transaction) => transactionKinds[row.kind] },
  { label: "Сумма", value: (row: Transaction) => money(row.amount, true) },
  { label: "Основной долг", value: (row: Transaction) => money(row.principal_component, true) },
  { label: "Проценты", value: (row: Transaction) => money(row.interest_component, true) },
];

function loanTitle(loan: Loan) {
  const kind = loan.terms.financing_mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия";
  return `${kind} на ${money(loan.limit_amount, true)}`;
}
const loanKey = (loan: Loan) => loan.id;

type ViewProps = { bank?: boolean };

export function LoansPage({ bank = false }: ViewProps) {
  return <LoanList bank={bank} />;
}

function LoanList({ bank }: ViewProps) {
  const title = bank ? "Кредиты" : "Мои кредиты";
  const base = bank ? "/bank" : "/cabinet";
  useTitle(title);
  const [status, setStatus] = useState<Loan["status"] | "">("");
  const fetchPage = useCallback((cursor: string | undefined, signal: AbortSignal) =>
    call(creditApi.GET(bank ? "/backoffice/loans" : "/client/loans", {
      params: { query: { limit: 20, cursor, status: status || undefined } }, signal,
    })), [bank, status]);
  const { page, position, loading: busy, failure, load } = useCursorPage(fetchPage, loanKey, bank ? "replace" : "append");
  const items = page?.items ?? [];
  const cursor = page?.next_cursor;
  const inArchive = (loan: Loan) => !status && (loan.status === "CLOSED" || (loan.status === "REPAID" && (loan.terms.financing_mode === "SINGLE" || loan.available_limit.amount_kopecks === 0)));
  const working = bank ? [] : items.filter(loan => !inArchive(loan));
  const history = bank ? [] : items.filter(inArchive);
  function loanCard(loan: Loan) {
    return <section className="panel loan-summary" key={loan.id}>
      <h2><Link to={`${base}/loans/${loan.id}`}>{loanTitle(loan)}</Link></h2>
      <p>{loanStatus[loan.status]}{loan.opened_at && ` · Открыт ${date(loan.opened_at)}`}</p>
      <Dl items={[["Выдано", money(loan.total_disbursed, true)], ["Основной долг", money(loan.principal_outstanding, true)], ["Начисленные неоплаченные проценты", money(loan.accrued_interest, true)], ["Расчёт на дату", date(loan.as_of_date)]]} />
      {loan.terms.financing_mode === "NON_REVOLVING_LINE" && <>
        <p>Доступно для траншей: <strong>{money(loan.available_limit, true)}</strong>{loan.terms.drawdown_deadline && ` · по ${date(loan.terms.drawdown_deadline)} включительно`}</p>
        <Link to={`${base}/loans/${loan.id}#tranches`}>Перейти к траншам</Link>
      </>}
    </section>;
  }

  return <div className="loan-list">
    <h1>{title}</h1>
    <div className={bank ? "loan-filters loan-registry-filters" : "loan-filters"}>
      <Field label="Статус" htmlFor="loan-status"><Select id="loan-status" value={status} onChange={(e) => setStatus(e.target.value as typeof status)}>
        <option value="">Все кредиты</option>{Object.entries(loanStatus).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
      </Select></Field>
      <button type="button" className="btn btn-secondary" disabled={busy} onClick={() => void load(position.cursor)}>Обновить</button>
      {bank && page && (position.number > 1 || cursor) && (
        <nav className="loan-registry-pagination" aria-label="Страницы реестра кредитов">
          <span role="status">Страница {position.number}</span>
          <button type="button" className="btn btn-secondary" disabled={busy || position.number === 1} onClick={() => void load(position.previousCursor)}>Назад</button>
          <button type="button" className="btn btn-secondary" disabled={busy || !cursor} onClick={() => void load(cursor ?? undefined)}>Дальше</button>
        </nav>
      )}
    </div>
    <ActiveFilters
      filters={[{ key: "status", label: "Статус", value: status && loanStatus[status], controlId: "loan-status", onRemove: () => setStatus("") }]}
      onReset={() => setStatus("")} resetControlId="loan-status"
    />
    <ErrorNote error={failure?.error} onRetry={() => void load(failure?.cursor)} />
    {busy && !items.length && <Loading />}
    {!busy && !failure && !items.length && !cursor && <p>{status ? "Кредитов с таким статусом нет." : "Кредитов пока нет."} <Link to={base}>{bank ? "К очереди дел" : "Перейти к заявкам"}</Link></p>}
    {bank ? items.length > 0 && <BankLoanRegistry items={items} busy={busy} /> : <>
      {working.map(loanCard)}
      {history.length > 0 && <Archive label="Погашенные и закрытые кредиты">{history.map(loanCard)}</Archive>}
      {cursor && <button className="btn btn-secondary" disabled={busy} onClick={() => void load(cursor)}>Ещё кредиты</button>}
    </>}
  </div>;
}

function BankLoanRegistry({ items, busy }: { items: Loan[]; busy: boolean }) {
  return <div className="table-wrap panel loan-registry" role="region" aria-label="Таблица кредитов" tabIndex={0}>
    <table className="cases" aria-label="Реестр кредитов" aria-busy={busy}>
      <thead><tr>
        <th scope="col">Заёмщик</th>
        <th scope="col">Кредит</th>
        <th scope="col">Статус</th>
        <th scope="col" className="num">Основной долг</th>
        <th scope="col" className="num">Просрочка</th>
        <th scope="col">Ближайший платёж</th>
        <th scope="col">Заявка</th>
      </tr></thead>
      <tbody>
        {items.map(loan => {
          const href = `/bank/loans/${loan.id}`;
          return <tr key={loan.id}>
            <td><strong>{loan.borrower_name || "—"}</strong>{loan.opened_at && <small>Открыт {date(loan.opened_at)}</small>}</td>
            <td>
              <Link className="loan-registry-loan" to={href}>{loanTitle(loan)}</Link>
              {loan.terms.financing_mode === "NON_REVOLVING_LINE" && <small><Link to={`${href}#tranches`}>К траншам</Link></small>}
            </td>
            <td><Badge tone={loanStatusTone[loan.status]}>{loanStatus[loan.status]}</Badge></td>
            <td className="num">{money(loan.principal_outstanding, true)}</td>
            <td className="num">
              {money(loan.overdue_principal, true)}
              {loan.overdue_interest.amount_kopecks > 0 && <small>Проценты {money(loan.overdue_interest, true)}</small>}
            </td>
            <td>{date(loan.next_payment?.due_date)}</td>
            <td><Link className="loan-registry-application" to={`/bank/cases/${loan.application_id}`}>К заявке</Link></td>
          </tr>;
        })}
      </tbody>
    </table>
  </div>;
}

type LoanPath = "/client/loans/{loan_id}" | "/backoffice/loans/{loan_id}";

async function historyPage<K extends HistoryKey>(path: LoanPath, id: string, etag: string, key: K, signal: AbortSignal, state: PageState = { seen: [] }) {
  const endpoint: `${LoanPath}/${typeof historyPaths[HistoryKey]}` = `${path}/${historyPaths[key]}`;
  const page = await creditApi.GET(endpoint, {
    params: { path: { loan_id: id }, query: { limit: 100, cursor: state.cursor } }, signal,
  });
  if (!page.response.ok || !page.data) throw toApiError(page.error, page.response);
  if (page.response.headers.get("ETag") !== etag) throw new ApiError(409, "Данные кредита обновились.");
  assertPage(page.data);
  const cursor = page.data.next_cursor;
  const seen = state.cursor ? [...state.seen, state.cursor] : [];
  if (cursor && seen.includes(cursor)) throw new ApiError(502, "Не удалось получить продолжение истории кредита.");
  return { items: page.data.items as Histories[K], page: { cursor, seen } };
}

function needsServicingSchedule(loan: Loan, path: LoanPath) {
  return path === "/backoffice/loans/{loan_id}" || !loan.terms.payment_schedule?.length;
}

async function loadCard(id: string, path: LoanPath, signal: AbortSignal, cached: Card | null): Promise<Card> {
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      const result = await creditApi.GET(path, { params: { path: { loan_id: id } }, signal });
      if (!result.response.ok || !result.data) throw toApiError(result.error, result.response);
      const loan = result.data;
      const etag = result.response.headers.get("ETag");
      if (!etag) throw new ApiError(503, "Сервер не вернул версию кредита. Повторите обновление.");
      if (cached && cached.etag === etag) return cached;
      const [schedule, tranches, repayments, transactions] = await Promise.all([
        needsServicingSchedule(loan, path) ? historyPage(path, id, etag, "schedule", signal) : { items: [], page: { seen: [] } },
        historyPage(path, id, etag, "tranches", signal),
        historyPage(path, id, etag, "repayments", signal), historyPage(path, id, etag, "transactions", signal),
      ]);
      return { loan, etag, schedule: schedule.items, tranches: tranches.items, repayments: repayments.items, transactions: transactions.items,
        pages: { schedule: schedule.page, tranches: tranches.page, repayments: repayments.page, transactions: transactions.page } };
    } catch (e) { if (!(e instanceof ApiError) || e.status !== 409 || attempt === 2) throw e; }
  }
  throw new ApiError(409, "Данные обновляются. Повторите запрос.");
}

export function LoanPage({ bank = false }: ViewProps) {
  const { id = "" } = useParams();
  return <LoanDetails key={id + bank} bank={bank} id={id} />;
}

function LoanDetails({ id, bank }: { id: string; bank: boolean }) {
  const [card, setCard] = useState<Card | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [readingMore, setReadingMore] = useState(false);
  const latest = useRef<Card | null>(null);
  const path: LoanPath = bank ? "/backoffice/loans/{loan_id}" : "/client/loans/{loan_id}";
  function showCard(next: Card | null) {
    latest.current = next;
    setCard(next);
  }
  const active = useRef<AbortController | null>(null);
  const mounted = useRef(false);
  useTitle("Обслуживание кредита");
  const load = useCallback(async (background = false) => {
    if (!mounted.current || (background && active.current)) return;
    active.current?.abort();
    setReadingMore(false);
    const request = new AbortController();
    active.current = request;
    try {
      const next = await loadCard(id, path, request.signal, background ? latest.current : null);
      if (request.signal.aborted) return;
      if (!latest.current || latest.current.loan.version <= next.loan.version) {
        showCard(next);
      }
      setError(null);
    } catch (e) {
      if (request.signal.aborted) return;
      if (e instanceof ApiError && [401, 403, 404].includes(e.status)) {
        showCard(null);
      }
      setError(e);
    } finally {
      if (active.current === request) active.current = null;
    }
  }, [path, id]);
  useEffect(() => {
    mounted.current = true;
    void load();
    return () => { mounted.current = false; active.current?.abort(); };
  }, [load]);
  usePolling(() => load(true), 5000, !!card && card.loan.status !== "CLOSED");
  async function readMore(key: HistoryKey) {
    const current = latest.current;
    if (!current || !current.pages[key].cursor || readingMore) return;
    active.current?.abort();
    const request = new AbortController();
    active.current = request;
    setReadingMore(true);
    try {
      const { items, page } = await historyPage(path, id, current.etag, key, request.signal, current.pages[key]);
      if (request.signal.aborted) return;
      showCard({ ...current, [key]: [...current[key], ...items], pages: { ...current.pages, [key]: page } });
      setError(null);
    } catch (e) {
      if (request.signal.aborted) return;
      if (e instanceof ApiError && [401, 403, 404].includes(e.status)) showCard(null);
      if (e instanceof ApiError && e.status === 409) await load();
      else setError(e);
    } finally {
      if (active.current === request) { active.current = null; setReadingMore(false); }
    }
  }
  function more(key: HistoryKey, label: string) {
    return card?.pages[key].cursor && <button className="btn btn-secondary" disabled={readingMore} onClick={() => void readMore(key)}>{label}</button>;
  }

  const back = <Link className="back" to={bank ? "/bank/loans" : "/cabinet/loans"}>Все кредиты</Link>;
  if (!card) return <div>{back}<h1>Обслуживание кредита</h1>{error ? <ErrorNote error={error} onRetry={() => void load()} /> : <Loading />}</div>;
  const { loan } = card;
  const postedPayments = new Map(card.transactions.filter(row => row.kind === "REPAYMENT" && row.request_id).map(row => [row.request_id, row]));
  const applicationLink = <Link to={bank ? `/bank/cases/${loan.application_id}` : `/cabinet/applications/${loan.application_id}`}>Открыть заявку</Link>;
  const refresh = <button className="btn btn-secondary" aria-label="Обновить данные" title="Обновить данные" onClick={() => void load()}>
    {!bank && <CabinetIcon icon="refresh" />}<span>Обновить данные</span>
  </button>;
  const terms = <><CreditTermsView terms={loan.terms} /><SecuritiesView securities={loan.securities} /></>;
  const single = loan.terms.financing_mode === "SINGLE";
  return <div className={bank ? "application-page loan-details" : "application-page loan-details client-loan"}>
    {bank ? <>
      {back}
      <h1>{loanTitle(loan)}</h1>
      <p>{loan.borrower_name} · {loanStatus[loan.status]} · {applicationLink}</p>
    </> : <header className="loan-heading">
      {back}
      <h1>{loanTitle(loan)}</h1>
      <div className="loan-heading-links"><Badge tone={loanStatusTone[loan.status]}>{loanStatus[loan.status]}</Badge>{applicationLink}</div>
      {refresh}
    </header>}
    <ErrorNote error={error} onRetry={() => void load()} />
    {bank && refresh}
    <LoanOperations loan={loan} etag={card.etag} tranches={card.tranches} bank={bank} reload={load} more={more("tranches", "Ещё транши")}
      renderOverview={form => <ClientLoanOverview loan={loan} form={form}
        events={<ClientLoanEvents repayments={card.repayments} issues={single ? card.tranches : []}
          more={<>{more("repayments", "Ещё погашения")}{single && more("tranches", "Ещё выдачи")}</>} />} />}
    />
    {!bank && <details className="panel loan-terms">
      <summary><span><strong>Условия и обеспечение</strong><small>{single ? "Разовый кредит" : "Кредитная линия"} · Дифференцированные платежи</small></span></summary>
      <div className="loan-terms-body">{terms}</div>
    </details>}
    {bank && <section className="panel"><h2>Состояние на {date(loan.as_of_date)}</h2>
      <Dl items={[["Совокупный лимит выдач", money(loan.limit_amount, true)], ["Выдано за всё время", money(loan.total_disbursed, true)], ["Доступный лимит по данным банка", money(loan.available_limit, true)], ["Основной долг, включая просроченную часть", money(loan.principal_outstanding, true)], ["Начисленные неоплаченные проценты, включая просроченные", money(loan.accrued_interest, true)], ["Из основного долга просрочено", money(loan.overdue_principal, true)], ["Из процентов просрочено", money(loan.overdue_interest, true)], ["Ставка годовых", rate(loan.rate_bps)], ["Погашение до", date(loan.maturity_date)]]} />
      {loan.next_payment && <p>Ближайший платёж: {date(loan.next_payment.due_date)}. Основной долг {money(loan.next_payment.principal_due, true)}, проценты {money(loan.next_payment.interest_due, true)}.</p>}
    </section>}
    {bank && <section className="panel"><h2>Условия и обеспечение</h2>{terms}</section>}
    {needsServicingSchedule(loan, path) && <section className="panel"><h2>График платежей</h2>
      <p>Проценты будущих строк — прогноз. Фактически начисленные неоплаченные проценты указаны в состоянии кредита на дату расчёта.</p>
      <div className="table-wrap"><table><thead><tr><th>Дата</th><th>Основной долг</th><th>Проценты</th><th>Оплачено долга</th><th>Оплачено процентов</th><th>Статус</th></tr></thead><tbody>
        {card.schedule.map((row) => <tr key={row.id}><td>{date(row.due_date)}</td><td>{money(row.principal_due, true)}</td><td>{money(row.interest_due, true)}</td><td>{money(row.principal_paid, true)}</td><td>{money(row.interest_paid, true)}</td><td>{scheduleStatus[row.status]}</td></tr>)}
      </tbody></table></div>{!card.schedule.length && <p>График пока пуст.</p>}{more("schedule", "Ещё строки графика")}
    </section>}
    {bank && <section className="panel"><h2>Погашения</h2>{!card.repayments.length && <p>Запросов погашения нет.</p>}
      {bank && card.repayments.some(row => row.status === "PENDING") && <Dl items={[
        ["Остаток долга", money(loan.principal_outstanding, true)], ["Начисленные проценты", money(loan.accrued_interest, true)],
        ["Просроченный основной долг", money(loan.overdue_principal, true)], ["Просроченные проценты", money(loan.overdue_interest, true)],
        ["Данные на", date(loan.as_of_date)],
      ]} />}
      {card.repayments.map((row) => {
        const posting = postedPayments.get(row.id);
        return <article key={row.id}>
          <h3>{money(row.amount, true)} · {operationStatus[row.status]}</h3>
          <p>{repaymentKinds[row.kind]} · {dateTime(row.requested_at)}</p>
          {row.processed_at && <p>Обработан {dateTime(row.processed_at)}</p>}
          {row.status === "POSTED" && <p>Погашено по основному долгу {money(row.principal_applied, true)}, по процентам {money(row.interest_applied, true)}.</p>}
          {bank && posting && <Archive label="Реквизиты проводки"><Dl items={[
            ["Номер операции", posting.id], ["Проведена", dateTime(posting.posted_at)],
          ]} /></Archive>}
          {bank && row.status === "POSTED" && !posting && card.pages.transactions.cursor && <a href="#loan-transactions">Найти проводку в журнале</a>}
          {bank && row.status === "PENDING" && <BankLoanDecision kind="REPAYMENT" loanId={loan.id} requestId={row.id} etag={card.etag} reload={load} />}
          {row.public_reason && <p role="status">{row.public_reason}</p>}
        </article>;
      })}
      {more("repayments", "Ещё погашения")}
    </section>}
    <section className="panel loan-postings" id="loan-transactions">
      <h2 id="loan-postings-title">Проводки</h2>
      {card.transactions.length > 0 ? <div className="table-wrap">
        <table className="cases postings-table" aria-labelledby="loan-postings-title" role="table">
          <thead role="rowgroup"><tr role="row">
            {postingColumns.map(column => <th key={column.label} role="columnheader" scope="col">{column.label}</th>)}
          </tr></thead>
          <tbody role="rowgroup">{card.transactions.map(row => (
            <tr key={row.id} role="row">{postingColumns.map(column => (
              <td key={column.label} role="cell">
                <span className="posting-label" aria-hidden="true">{column.label}</span>
                <span>{column.value(row)}</span>
              </td>
            ))}</tr>
          ))}</tbody>
        </table>
      </div> : <p>Проводок пока нет.</p>}
      {more("transactions", "Ещё проводки")}
    </section>
  </div>;
}
