import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { creditApi, isMock } from "../../api/http";
import type { components } from "../../api/generated/client-credit";
import { ApiError, assertPage, call, toApiError } from "../../api/problem";
import { Dl, ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { date, dateTime, money, moneyInputIssueMessage, rate, shortId, type MoneyInputIssue } from "../../lib/format";
import { MoneyInput } from "../../components/inputs";
import { BankLoanDecision } from "../bank/LoanDecision";
import { readLoanAttempt, type LoanAttempt } from "./loanAttempt";
import { usePolling, uuid } from "../../lib/util";
import { CreditTermsView, SecuritiesView } from "./CreditTerms";

type Schemas = components["schemas"];
type Loan = Schemas["Loan"];
type RepaymentKind = Schemas["Repayment"]["kind"];
type Histories = { schedule: Schemas["ScheduleEntry"][]; tranches: Schemas["TrancheRequest"][]; repayments: Schemas["Repayment"][]; transactions: Schemas["LoanTransaction"][] };
const historyPaths = { schedule: "schedule", tranches: "tranche-requests", repayments: "repayments", transactions: "transactions" } as const;
type HistoryKey = keyof Histories;
type PageState = { cursor?: string; seen: string[] };
type Card = Histories & { loan: Loan; etag: string; pages: Record<HistoryKey, PageState> };
const loanStatus = { ACTIVE: "Действует", OVERDUE: "Есть просрочка", REPAID: "Задолженность погашена", CLOSED: "Закрыт" };
const operationStatus = { PENDING: "Ожидает решения банка", DISBURSED: "Выдан", POSTED: "Проведён", REJECTED: "Отклонён" };
const scheduleStatus = { PLANNED: "По графику", PARTIALLY_PAID: "Оплачен частично", PAID: "Оплачен", OVERDUE: "Просрочен" };
const repaymentKinds: Record<RepaymentKind, string> = { SCHEDULED: "По графику", EARLY_PARTIAL: "Частичное досрочное", EARLY_FULL: "Полное досрочное" };
const transactionKinds = { DISBURSEMENT: "Выдача", INTEREST_ACCRUAL: "Начисление процентов", REPAYMENT: "Погашение" };

type ViewProps = { bank?: boolean };

function DemoLoans({ bank }: ViewProps) {
  const title = bank ? "Кредиты" : "Мои кредиты";
  useTitle(title);
  return <section className="panel"><h1>{title}</h1>
    <p>Обслуживание кредитов доступно при подключении к банку.</p>
    <Link to={bank ? "/bank" : "/cabinet"}>{bank ? "К очереди дел" : "К моим заявкам"}</Link>
  </section>;
}

export function LoansPage({ bank = false }: ViewProps) {
  return isMock ? <DemoLoans bank={bank} /> : <LoanList bank={bank} />;
}

function LoanList({ bank }: ViewProps) {
  const title = bank ? "Кредиты" : "Мои кредиты";
  const base = bank ? "/bank" : "/cabinet";
  useTitle(title);
  const [items, setItems] = useState<Loan[]>([]);
  const [cursor, setCursor] = useState<string>();
  const [status, setStatus] = useState<Loan["status"] | "">("");
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const generation = useRef(0);
  const load = useCallback(async (next?: string) => {
    const current = ++generation.current;
    setBusy(true);
    try {
      const page = assertPage(await call(creditApi.GET(bank ? "/backoffice/loans" : "/client/loans", { params: { query: { limit: 20, cursor: next, status: status || undefined } } })));
      if (current !== generation.current) return;
      setItems((previous) => next ? [...previous, ...page.items] : page.items);
      setCursor(page.next_cursor);
      setError(null);
    } catch (e) {
      if (current !== generation.current) return;
      setError(e);
      if (e instanceof ApiError && [401, 403, 404, 409].includes(e.status)) { setItems([]); setCursor(undefined); }
    } finally { if (current === generation.current) setBusy(false); }
  }, [bank, status]);
  useEffect(() => { setItems([]); setCursor(undefined); void load(); return () => { generation.current++; }; }, [load]);
  return <div>
    <h1>{title}</h1>
    <p>Здесь появляются открытые банком кредиты. Состояние обновляется по банковским данным.</p>
    <div className="form-actions">
      <Field label="Статус" htmlFor="loan-status"><Select id="loan-status" value={status} onChange={(e) => setStatus(e.target.value as typeof status)}>
        <option value="">Все кредиты</option>{Object.entries(loanStatus).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
      </Select></Field>
      <button className="btn btn-secondary" disabled={busy} onClick={() => void load()}>Обновить</button>
    </div>
    <ErrorNote error={error} onRetry={() => void load()} />
    {busy && !items.length && <Loading />}
    {!busy && !error && !items.length && <p>Кредитов пока нет. <Link to={base}>{bank ? "К очереди дел" : "Перейти к заявкам"}</Link></p>}
    {items.map((loan) => <section className="panel" key={loan.id}>
      <h2><Link to={`${base}/loans/${loan.id}`}>Кредит № {shortId(loan.id)}</Link></h2>
      <p>{bank && <>{loan.borrower_name} · </>}{loanStatus[loan.status]} · {loan.terms.financing_mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая линия"}</p>
      <Dl items={[["Выдано", money(loan.total_disbursed, true)], ["Основной долг", money(loan.principal_outstanding, true)], ["Начисленные неоплаченные проценты", money(loan.accrued_interest, true)], ["Расчёт на дату", date(loan.as_of_date)]]} />
      {bank && <>
        <Dl items={[["Просроченный основной долг", money(loan.overdue_principal, true)], ["Просроченные проценты", money(loan.overdue_interest, true)], ["Ближайший платёж", loan.next_payment ? `${date(loan.next_payment.due_date)} · долг ${money(loan.next_payment.principal_due, true)}, проценты ${money(loan.next_payment.interest_due, true)}` : "Нет по графику"]]} />
        <Link to={`/bank/cases/${loan.application_id}`}>К заявке</Link>
      </>}
    </section>)}
    {cursor && <button className="btn btn-secondary" disabled={busy} onClick={() => void load(cursor)}>Ещё кредиты</button>}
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
        historyPage(path, id, etag, "schedule", signal), historyPage(path, id, etag, "tranches", signal),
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
  return isMock ? <DemoLoans bank={bank} /> : <LoanDetails key={id + bank} bank={bank} id={id} />;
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
  return <div className="application-page">
    {back}
    <h1>Кредит № {shortId(loan.id)}</h1>
    <p>{bank && <>{loan.borrower_name} · </>}{loanStatus[loan.status]} · <Link to={bank ? `/bank/cases/${loan.application_id}` : `/cabinet/applications/${loan.application_id}`}>Заявка</Link></p>
    <ErrorNote error={error} onRetry={() => void load()} />
    <button className="btn btn-secondary" onClick={() => void load()}>Обновить данные</button>
    <section className="panel"><h2>Состояние на {date(loan.as_of_date)}</h2>
      <Dl items={[["Совокупный лимит выдач", money(loan.limit_amount, true)], ["Выдано за всё время", money(loan.total_disbursed, true)], ["Доступный лимит по данным банка", money(loan.available_limit, true)], ["Основной долг, включая просроченную часть", money(loan.principal_outstanding, true)], ["Начисленные неоплаченные проценты, включая просроченные", money(loan.accrued_interest, true)], ["Из основного долга просрочено", money(loan.overdue_principal, true)], ["Из процентов просрочено", money(loan.overdue_interest, true)], ["Ставка годовых", rate(loan.rate_bps)], ["Погашение до", date(loan.maturity_date)]]} />
      <p>Локальные ожидающие запросы ещё могут не учитываться в банковском лимите. Погашение не восстанавливает лимит невозобновляемой линии.</p>
      {loan.next_payment && <p>Ближайший платёж: {date(loan.next_payment.due_date)}. Основной долг {money(loan.next_payment.principal_due, true)}, проценты {money(loan.next_payment.interest_due, true)}.</p>}
    </section>
    <section className="panel"><h2>Условия и обеспечение</h2><CreditTermsView terms={loan.terms} /><SecuritiesView securities={loan.securities} /></section>
    {!bank && <LoanCommands card={card} reload={load} />}
    <section className="panel"><h2>График платежей</h2>
      <p>Проценты будущих строк — прогноз. Фактически начисленные неоплаченные проценты указаны в состоянии кредита на дату расчёта.</p>
      <div className="table-wrap"><table><thead><tr><th>Дата</th><th>Основной долг</th><th>Проценты</th><th>Оплачено долга</th><th>Оплачено процентов</th><th>Статус</th></tr></thead><tbody>
        {card.schedule.map((row) => <tr key={row.id}><td>{date(row.due_date)}</td><td>{money(row.principal_due, true)}</td><td>{money(row.interest_due, true)}</td><td>{money(row.principal_paid, true)}</td><td>{money(row.interest_paid, true)}</td><td>{scheduleStatus[row.status]}</td></tr>)}
      </tbody></table></div>{!card.schedule.length && <p>График пока пуст.</p>}{more("schedule", "Ещё строки графика")}
    </section>
    <section className="panel"><h2>Транши</h2>{!card.tranches.length && <p>Запросов траншей нет.</p>}
      {card.tranches.map((row) => <article key={row.id}><h3>{money(row.amount, true)} · {operationStatus[row.status]}</h3><p>Запрос № {shortId(row.id)} · {dateTime(row.requested_at)}{row.processed_at && ` · обработан ${dateTime(row.processed_at)}`}</p>{bank && row.status === "PENDING" && <BankLoanDecision kind="TRANCHE" loanId={loan.id} requestId={row.id} etag={card.etag} reload={load} />}{row.public_reason && <p role="status">{row.public_reason}</p>}</article>)}
      {more("tranches", "Ещё транши")}
    </section>
    <section className="panel"><h2>Погашения</h2>{!card.repayments.length && <p>Запросов погашения нет.</p>}
      {bank && card.repayments.some(row => row.status === "PENDING") && <Dl items={[
        ["Остаток долга", money(loan.principal_outstanding, true)], ["Начисленные проценты", money(loan.accrued_interest, true)],
        ["Просроченный основной долг", money(loan.overdue_principal, true)], ["Просроченные проценты", money(loan.overdue_interest, true)],
        ["Данные на", date(loan.as_of_date)],
      ]} />}
      {card.repayments.map((row) => <article key={row.id}><h3>{money(row.amount, true)} · {operationStatus[row.status]}</h3><p>{repaymentKinds[row.kind]} · запрос № {shortId(row.id)} · {dateTime(row.requested_at)}</p>{row.processed_at && <p>Обработан {dateTime(row.processed_at)}</p>}{row.status === "POSTED" && <p>Погашено: основной долг {money(row.principal_applied, true)}, проценты {money(row.interest_applied, true)}.</p>}{bank && row.status === "PENDING" && <BankLoanDecision kind="REPAYMENT" loanId={loan.id} requestId={row.id} etag={card.etag} reload={load} />}{row.public_reason && <p role="status">{row.public_reason}</p>}</article>)}
      {more("repayments", "Ещё погашения")}
    </section>
    <section className="panel"><h2>Проводки</h2><div className="table-wrap"><table><thead><tr><th>Бизнес-дата</th><th>Операция</th><th>Сумма</th><th>Основной долг</th><th>Проценты</th><th>Номер</th></tr></thead><tbody>
      {card.transactions.map((row) => <tr key={row.id}><td>{date(row.business_date)}</td><td>{transactionKinds[row.kind]}</td><td>{money(row.amount, true)}</td><td>{money(row.principal_component, true)}</td><td>{money(row.interest_component, true)}</td><td title={row.id}>{shortId(row.id)}{row.request_id && <small> · запрос {shortId(row.request_id)}</small>}</td></tr>)}
    </tbody></table></div>{!card.transactions.length && <p>Проводок пока нет.</p>}{more("transactions", "Ещё проводки")}</section>
  </div>;
}

function LoanCommands({ card, reload }: { card: Card; reload: () => Promise<void> }) {
  const storageKey = `smart-credit:loan-command:${card.loan.org_id}:${card.loan.id}`;
  const [pending, setPending] = useState(() => readLoanAttempt(storageKey));
  const [kind, setKind] = useState<LoanAttempt["kind"]>(pending?.kind ?? "SCHEDULED");
  const [amount, setAmount] = useState<number | undefined>(pending?.amount);
  const [issue, setIssue] = useState<MoneyInputIssue>();
  const [submitted, setSubmitted] = useState(false);
  const [notice, setNotice] = useState("");
  const action = useAction();
  const closed = card.loan.status === "CLOSED";
  const locked = action.busy || !!pending || closed;
  const fullAmount = card.loan.principal_outstanding.amount_kopecks + card.loan.accrued_interest.amount_kopecks;
  const amountError = issue ? moneyInputIssueMessage(issue) : (amount === 0 || (submitted && amount === undefined)) ? "Укажите сумму больше нуля." : undefined;

  async function send() {
    setSubmitted(true);
    if (!pending && (!amount || issue || closed)) return;
    await action.run(async () => {
      const attempt = pending ?? (amount ? { key: uuid(), etag: card.etag, amount, kind } : null);
      if (!attempt) return;
      try {
        sessionStorage.setItem(storageKey, JSON.stringify(attempt));
      } catch {
        throw new ApiError(503, "Браузер не может сохранить запрос для повтора. Разрешите хранение данных сайта и повторите.");
      }
      setPending(attempt);
      setNotice("");
      const params = { path: { loan_id: card.loan.id }, header: { "Idempotency-Key": attempt.key, "If-Match": attempt.etag } };
      const body = { amount: { amount_kopecks: attempt.amount, currency: "RUB" as const } };
      try {
        if (attempt.kind === "TRANCHE") await call(creditApi.POST("/client/loans/{loan_id}/tranche-requests", { params, body }));
        else await call(creditApi.POST("/client/loans/{loan_id}/repayments", { params, body: { ...body, kind: attempt.kind } }));
      } catch (e) {
        if (e instanceof ApiError && [400, 403, 404, 409, 422].includes(e.status)) {
          sessionStorage.removeItem(storageKey);
          setPending(null);
          if ([403, 404, 409].includes(e.status)) await reload();
        }
        throw e;
      }
      sessionStorage.removeItem(storageKey);
      setPending(null);
      setSubmitted(false);
      setAmount(undefined);
      setNotice("Запрос принят. Результат появится после решения банка.");
      await reload();
    });
  }

  function fillFullAmount() {
    setAmount(fullAmount);
    setIssue(undefined);
  }

  return <section className="panel"><h2>Запросить операцию</h2>
    <p>Долг изменится после подтверждения банком. Для полного досрочного погашения банк проверит сумму на дату проведения.</p>
    <form onSubmit={(e) => { e.preventDefault(); void send(); }}>
      <Field label="Операция" htmlFor="loan-command"><Select id="loan-command" value={kind} disabled={locked} onChange={(e) => {
        const next = e.target.value as LoanAttempt["kind"];
        setKind(next);
        if (next === "EARLY_FULL" && Number.isSafeInteger(fullAmount)) fillFullAmount();
      }}>
        {Object.entries(repaymentKinds).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
        {card.loan.terms.financing_mode === "NON_REVOLVING_LINE" && <option value="TRANCHE">Запросить транш</option>}
      </Select></Field>
      <Field label="Сумма" htmlFor="loan-command-amount" error={amountError}>
        <MoneyInput id="loan-command-amount" value={amount} invalid={!!amountError} disabled={locked}
          onChange={(value, problem) => { setAmount(value ?? undefined); setIssue(problem); }} />
      </Field>
      {kind === "EARLY_FULL" && <p>Полный долг на {date(card.loan.as_of_date)} — {money({ currency: "RUB", amount_kopecks: fullAmount }, true)}. <button type="button" className="btn btn-quiet" disabled={locked || !Number.isSafeInteger(fullAmount)} onClick={fillFullAmount}>Взять эту сумму</button></p>}
      <ErrorNote error={action.error} />
      {pending && !action.busy && <p>Результат предыдущей отправки неизвестен. Повтор проверит тот же запрос с прежней суммой.</p>}
      {notice && <p role="status">{notice}</p>}
      <button className="btn btn-primary" disabled={action.busy || (!pending && (closed || !!amountError))}>{action.busy ? "Отправляем…" : pending ? "Повторить запрос" : "Отправить запрос в банк"}</button>
    </form>
  </section>;
}
