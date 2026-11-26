import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useParams } from "react-router-dom";
import { clientCreditApi } from "../../api/http";
import type { components } from "../../api/generated/client-credit";
import { ApiError, call, toApiError } from "../../api/problem";
import { Dl, ErrorNote, Field, Loading, Select, useTitle } from "../../components/ui";
import { date, dateTime, money, parseRubles, rate, rublesInput, shortId } from "../../lib/format";
import { usePolling, uuid } from "../../lib/util";
import { CreditTermsView, SecuritiesView } from "./CreditTerms";

type Schemas = components["schemas"];
type Loan = Schemas["Loan"];
type RepaymentKind = Schemas["Repayment"]["kind"];
type Histories = { schedule: Schemas["ScheduleEntry"][]; tranches: Schemas["TrancheRequest"][]; repayments: Schemas["Repayment"][]; transactions: Schemas["LoanTransaction"][] };
type Card = Histories & { loan: Loan; etag: string };
const loanStatus = { ACTIVE: "Действует", OVERDUE: "Есть просрочка", REPAID: "Задолженность погашена", CLOSED: "Закрыт" };
const operationStatus = { PENDING: "Ожидает решения банка", DISBURSED: "Выдан", POSTED: "Проведён", REJECTED: "Отклонён" };
const scheduleStatus = { PLANNED: "По графику", PARTIALLY_PAID: "Оплачен частично", PAID: "Оплачен", OVERDUE: "Просрочен" };
const repaymentKinds: Record<RepaymentKind, string> = { SCHEDULED: "По графику", EARLY_PARTIAL: "Частичное досрочное", EARLY_FULL: "Полное досрочное" };
const transactionKinds = { DISBURSEMENT: "Выдача", INTEREST_ACCRUAL: "Начисление процентов", REPAYMENT: "Погашение" };

export function LoansPage() {
  useTitle("Мои кредиты");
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
      const page = await call(clientCreditApi.GET("/client/loans", { params: { query: { limit: 20, cursor: next, status: status || undefined } } }));
      if (current !== generation.current) return;
      setItems((previous) => next ? [...previous, ...page.items] : page.items);
      setCursor(page.next_cursor);
      setError(null);
    } catch (e) {
      if (current !== generation.current) return;
      setError(e);
      if (e instanceof ApiError && e.status === 409) { setItems([]); setCursor(undefined); }
    } finally { if (current === generation.current) setBusy(false); }
  }, [status]);
  useEffect(() => { setItems([]); setCursor(undefined); void load(); return () => { generation.current++; }; }, [load]);
  return <div>
    <h1>Мои кредиты</h1>
    <p>Здесь появляются открытые банком кредиты. Состояние обновляется по банковским данным.</p>
    <div className="form-actions">
      <Field label="Статус" htmlFor="loan-status"><Select id="loan-status" value={status} onChange={(e) => setStatus(e.target.value as typeof status)}>
        <option value="">Все кредиты</option>{Object.entries(loanStatus).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
      </Select></Field>
      <button className="btn btn-secondary" disabled={busy} onClick={() => void load()}>Обновить</button>
    </div>
    <ErrorNote error={error} onRetry={() => void load()} />
    {busy && !items.length && <Loading />}
    {!busy && !error && !items.length && <p>Кредитов пока нет. <Link to="/cabinet">Перейти к заявкам</Link></p>}
    {items.map((loan) => <section className="panel" key={loan.id}>
      <h2><Link to={`/cabinet/loans/${loan.id}`}>Кредит № {shortId(loan.id)}</Link></h2>
      <p>{loanStatus[loan.status]} · {loan.terms.financing_mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая линия"}</p>
      <Dl items={[["Выдано", money(loan.total_disbursed, true)], ["Основной долг", money(loan.principal_outstanding, true)], ["Начисленные неоплаченные проценты", money(loan.accrued_interest, true)], ["Расчёт на дату", date(loan.as_of_date)]]} />
    </section>)}
    {cursor && <button className="btn btn-secondary" disabled={busy} onClick={() => void load(cursor)}>Ещё кредиты</button>}
  </div>;
}

async function loadCard(id: string): Promise<Card> {
  // A bank snapshot can arrive while reading the different resources. Restart
  // the whole read rather than combine balances and history from different versions.
  for (let attempt = 0; attempt < 3; attempt++) {
    try {
      const result = await clientCreditApi.GET("/client/loans/{loan_id}", { params: { path: { loan_id: id } } });
      if (!result.response.ok || !result.data) throw toApiError(result.error, result.response);
      const loan = result.data;
      const etag = result.response.headers.get("ETag");
      if (!etag) throw new ApiError(503, "Сервер не вернул версию кредита. Повторите обновление.");
      const history = async <T,>(path: "/client/loans/{loan_id}/schedule" | "/client/loans/{loan_id}/tranche-requests" | "/client/loans/{loan_id}/repayments" | "/client/loans/{loan_id}/transactions"): Promise<T[]> => {
        const items: T[] = [];
        let cursor: string | undefined;
        do {
          const page = await clientCreditApi.GET(path, { params: { path: { loan_id: id }, query: { limit: 100, cursor } } });
          if (!page.response.ok || !page.data) throw toApiError(page.error, page.response);
          if (page.response.headers.get("ETag") !== etag) throw new ApiError(409, "Данные кредита обновились.");
          items.push(...page.data.items as T[]);
          cursor = page.data.next_cursor;
        } while (cursor);
        return items;
      };
      const [schedule, tranches, repayments, transactions] = await Promise.all([
        history<Schemas["ScheduleEntry"]>("/client/loans/{loan_id}/schedule"),
        history<Schemas["TrancheRequest"]>("/client/loans/{loan_id}/tranche-requests"),
        history<Schemas["Repayment"]>("/client/loans/{loan_id}/repayments"),
        history<Schemas["LoanTransaction"]>("/client/loans/{loan_id}/transactions"),
      ]);
      return { loan, etag, schedule, tranches, repayments, transactions };
    } catch (e) { if (!(e instanceof ApiError) || e.status !== 409 || attempt === 2) throw e; }
  }
  throw new ApiError(409, "Данные обновляются. Повторите запрос.");
}

export function LoanPage() {
  const { id = "" } = useParams();
  const [card, setCard] = useState<Card | null>(null);
  const [error, setError] = useState<unknown>(null);
  const generation = useRef(0);
  useTitle("Обслуживание кредита");
  const load = useCallback(async () => {
    const current = ++generation.current;
    try {
      const next = await loadCard(id);
      if (current !== generation.current) return;
      setCard((previous) => previous && previous.loan.id === next.loan.id && previous.loan.version > next.loan.version ? previous : next);
      setError(null);
    } catch (e) { if (current === generation.current) setError(e); }
  }, [id]);
  useEffect(() => { setCard(null); void load(); return () => { generation.current++; }; }, [load]);
  usePolling(load, 5000, true);
  if (!card) return error ? <ErrorNote error={error} onRetry={load} /> : <Loading />;
  const { loan } = card;
  return <div className="application-page">
    <Link className="back" to="/cabinet/loans">Все кредиты</Link>
    <h1>Кредит № {shortId(loan.id)}</h1>
    <p>{loanStatus[loan.status]} · <Link to={`/cabinet/applications/${loan.application_id}`}>Заявка</Link></p>
    <ErrorNote error={error} onRetry={load} />
    <button className="btn btn-secondary" onClick={() => void load()}>Обновить данные</button>
    <section className="panel"><h2>Состояние на {date(loan.as_of_date)}</h2>
      <Dl items={[["Совокупный лимит выдач", money(loan.limit_amount, true)], ["Выдано за всё время", money(loan.total_disbursed, true)], ["Доступный лимит по данным банка", money(loan.available_limit, true)], ["Основной долг, включая просроченную часть", money(loan.principal_outstanding, true)], ["Начисленные неоплаченные проценты, включая просроченные", money(loan.accrued_interest, true)], ["Из основного долга просрочено", money(loan.overdue_principal, true)], ["Из процентов просрочено", money(loan.overdue_interest, true)], ["Ставка годовых", rate(loan.rate_bps)], ["Погашение до", date(loan.maturity_date)]]} />
      <p>Локальные ожидающие запросы ещё могут не учитываться в банковском лимите. Погашение не восстанавливает лимит невозобновляемой линии.</p>
      {loan.next_payment && <p>Ближайший платёж: {date(loan.next_payment.due_date)}. Основной долг {money(loan.next_payment.principal_due, true)}, проценты {money(loan.next_payment.interest_due, true)}.</p>}
    </section>
    <section className="panel"><h2>Условия и обеспечение</h2><CreditTermsView terms={loan.terms} /><SecuritiesView securities={loan.securities} /></section>
    <LoanCommands key={loan.id} card={card} reload={load} />
    <section className="panel"><h2>График платежей</h2>
      <p>Проценты будущих строк — прогноз. Фактически начисленные неоплаченные проценты указаны в состоянии кредита на дату расчёта.</p>
      <div className="table-wrap"><table><thead><tr><th>Дата</th><th>Основной долг</th><th>Проценты</th><th>Оплачено долга</th><th>Оплачено процентов</th><th>Статус</th></tr></thead><tbody>
        {card.schedule.map((row) => <tr key={row.id}><td>{date(row.due_date)}</td><td>{money(row.principal_due, true)}</td><td>{money(row.interest_due, true)}</td><td>{money(row.principal_paid, true)}</td><td>{money(row.interest_paid, true)}</td><td>{scheduleStatus[row.status]}</td></tr>)}
      </tbody></table></div>{!card.schedule.length && <p>График пока пуст.</p>}
    </section>
    <section className="panel"><h2>Транши</h2>{!card.tranches.length && <p>Запросов траншей нет.</p>}
      {card.tranches.map((row) => <article key={row.id}><h3>{money(row.amount, true)} · {operationStatus[row.status]}</h3><p>Запрос № {shortId(row.id)} · {dateTime(row.requested_at)}{row.processed_at && ` · обработан ${dateTime(row.processed_at)}`}</p>{row.public_reason && <p role="status">{row.public_reason}</p>}</article>)}
    </section>
    <section className="panel"><h2>Погашения</h2>{!card.repayments.length && <p>Запросов погашения нет.</p>}
      {card.repayments.map((row) => <article key={row.id}><h3>{money(row.amount, true)} · {operationStatus[row.status]}</h3><p>{repaymentKinds[row.kind]} · запрос № {shortId(row.id)} · {dateTime(row.requested_at)}</p>{row.processed_at && <p>Обработан {dateTime(row.processed_at)}</p>}{row.status === "POSTED" && <p>Погашено: основной долг {money(row.principal_applied, true)}, проценты {money(row.interest_applied, true)}.</p>}{row.public_reason && <p role="status">{row.public_reason}</p>}</article>)}
    </section>
    <section className="panel"><h2>Проводки</h2><div className="table-wrap"><table><thead><tr><th>Бизнес-дата</th><th>Операция</th><th>Сумма</th><th>Основной долг</th><th>Проценты</th><th>Номер</th></tr></thead><tbody>
      {card.transactions.map((row) => <tr key={row.id}><td>{date(row.business_date)}</td><td>{transactionKinds[row.kind]}</td><td>{money(row.amount, true)}</td><td>{money(row.principal_component, true)}</td><td>{money(row.interest_component, true)}</td><td title={row.id}>{shortId(row.id)}{row.request_id && <small> · запрос {shortId(row.request_id)}</small>}</td></tr>)}
    </tbody></table></div>{!card.transactions.length && <p>Проводок пока нет.</p>}</section>
  </div>;
}

type Attempt = { key: string; etag: string; amount: number; kind: RepaymentKind | "TRANCHE" };
function LoanCommands({ card, reload }: { card: Card; reload: () => Promise<void> }) {
  const [kind, setKind] = useState<Attempt["kind"]>("SCHEDULED");
  const [amount, setAmount] = useState("");
  const [pending, setPending] = useState<Attempt | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [notice, setNotice] = useState("");
  const fullAmount=card.loan.principal_outstanding.amount_kopecks+card.loan.accrued_interest.amount_kopecks;
  // An uncertain network result retains the exact body, key and ETag. Polling
  // must not silently turn a retry into a new payment or a different amount.
  async function send() {
    if (busy) return;
    const parsed = parseRubles(amount);
    if (!pending && (parsed === null || parsed <= 0)) { setError(new ApiError(422, "Укажите положительную сумму с точностью до копейки.")); return; }
    const attempt = pending ?? { key: uuid(), etag: card.etag, amount: parsed!, kind };
    setPending(attempt); setBusy(true); setError(null); setNotice("");
    try {
      const params = { path: { loan_id: card.loan.id }, header: { "Idempotency-Key": attempt.key, "If-Match": attempt.etag } };
      const body = { amount: { amount_kopecks: attempt.amount, currency: "RUB" as const } };
      if (attempt.kind === "TRANCHE") await call(clientCreditApi.POST("/client/loans/{loan_id}/tranche-requests", { params, body }));
      else await call(clientCreditApi.POST("/client/loans/{loan_id}/repayments", { params, body: { ...body, kind: attempt.kind } }));
      setPending(null); setAmount(""); setNotice("Запрос принят и ожидает решения банка. Выдача или погашение ещё не проведены.");
      await reload();
    } catch (e) {
      setError(e);
      if (e instanceof ApiError && e.status >= 400 && e.status < 500) { setPending(null); if (e.status === 409) await reload(); }
    } finally { setBusy(false); }
  }
  return <section className="panel"><h2>Запросить операцию</h2>
    <p>Демо-операция требует подтверждения банка. До подтверждения долг не меняется. Для полного досрочного погашения банк проверит сумму на дату проведения; если она изменилась, потребуется новый запрос.</p>
    <form onSubmit={(e) => { e.preventDefault(); void send(); }}>
      <Field label="Операция" htmlFor="loan-command"><Select id="loan-command" value={kind} disabled={busy || !!pending || card.loan.status === "CLOSED"} onChange={(e) => {const next=e.target.value as Attempt["kind"];setKind(next);if(next==="EARLY_FULL" && Number.isSafeInteger(fullAmount))setAmount(rublesInput(fullAmount));}}>
        {Object.entries(repaymentKinds).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
        {card.loan.terms.financing_mode === "NON_REVOLVING_LINE" && <option value="TRANCHE">Запросить транш</option>}
      </Select></Field>
      <Field label="Сумма, ₽" htmlFor="loan-command-amount"><input id="loan-command-amount" inputMode="decimal" value={amount} disabled={busy || !!pending || card.loan.status === "CLOSED"} onChange={(e) => setAmount(e.target.value)} /></Field>
      {kind === "EARLY_FULL" && <p>Полный долг на {date(card.loan.as_of_date)}: {money({currency:"RUB",amount_kopecks:fullAmount},true)}. <button type="button" className="btn btn-quiet" disabled={busy || !!pending || !Number.isSafeInteger(fullAmount)} onClick={()=>setAmount(rublesInput(fullAmount))}>Взять эту сумму</button></p>}
      <ErrorNote error={error} />
      {pending && !busy && <p>Ответ не получен. Повтор отправит тот же запрос с прежней суммой.</p>}
      {notice && <p role="status">{notice}</p>}
      <button className="btn btn-primary" disabled={busy || (!pending && card.loan.status === "CLOSED")}>{busy ? "Отправляем…" : pending ? "Повторить запрос" : "Отправить запрос в банк"}</button>
    </form>
  </section>;
}
