import { demoCachePrefix } from "../../demo/scenarios";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useLocation } from "react-router-dom";
import type { components } from "../../api/generated/client-credit";
import { creditApi } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import { MoneyInput } from "../../components/inputs";
import { Dl, ErrorNote, Field, Select, useAction, useNow } from "../../components/ui";
import { date, dateTime, money, moneyInputIssueMessage, type MoneyInputIssue } from "../../lib/format";
import { uuid } from "../../lib/util";
import { BankLoanDecision } from "../bank/LoanDecision";
import { readLoanAttempt, type LoanAttempt } from "./loanAttempt";

type Loan = components["schemas"]["Loan"];
type Tranche = components["schemas"]["TrancheRequest"];
type RepaymentKind = components["schemas"]["Repayment"]["kind"];
export const repaymentKinds: Record<RepaymentKind, string> = { SCHEDULED: "По графику", EARLY_PARTIAL: "Частичное досрочное", EARLY_FULL: "Полное досрочное" };
const trancheStatuses = { PENDING: "Ожидает решения банка", DISBURSED: "Выдан", REJECTED: "Отклонён" };

type Props = { loan: Loan; etag: string; tranches: Tranche[]; bank: boolean; renderOverview?: (repaymentForm: ReactNode) => ReactNode; reload: () => Promise<void>; more: ReactNode };

function drawdownIssue(loan: Loan, today: string) {
  if (loan.status === "CLOSED") return "Кредит закрыт.";
  if (loan.status === "OVERDUE") return "Выдача возможна после погашения просрочки.";
  const deadline = loan.terms.drawdown_deadline;
  const day = today > loan.as_of_date ? today : loan.as_of_date;
  if (day > loan.maturity_date ||
      (loan.terms.financing_mode === "NON_REVOLVING_LINE" && (!deadline || day > deadline))) {
    return "Срок получения траншей закончился.";
  }
}

function approvalIssue(loan: Loan, issue?: string) {
  if (issue) return issue;
  const secured = loan.terms.security_requirements.every(req => loan.securities.some(item =>
    item.kind === req.kind && item.status === "VERIFIED" &&
    (!req.coverage_amount || (item.coverage_amount && item.coverage_amount.amount_kopecks >= req.coverage_amount.amount_kopecks))));
  if (!secured) return "Для выдачи банк должен подтвердить обязательное обеспечение в заявке.";
}

export function LoanOperations({ loan, etag, tranches, bank, reload, more, renderOverview }: Props) {
  const line = loan.terms.financing_mode === "NON_REVOLVING_LINE";
  const storageKey = `${demoCachePrefix}loan-command:${loan.org_id}:${loan.id}`;
  const [pending, setPending] = useState(() => bank ? null : readLoanAttempt(storageKey));
  const now = useNow();
  const drawdown = drawdownIssue(loan, new Date(now).toISOString().slice(0, 10));
  const shared = { loan, etag, reload, storageKey, pending, setPending };
  const title = useRef<HTMLHeadingElement>(null);
  const { hash } = useLocation();
  useEffect(() => {
    if (hash === "#tranches") {
      title.current?.focus({ preventScroll: true });
      title.current?.scrollIntoView({ block: "start" });
    }
  }, [hash]);
  const bankIssue = bank && tranches.some(row => row.status === "PENDING") ? approvalIssue(loan, drawdown) : undefined;
  const closed = loan.status === "CLOSED";
  const repaymentForm = closed && (!pending || pending.kind === "TRANCHE") ? null : <section className="panel loan-payment-form" aria-labelledby="loan-repayment"><h2 id="loan-repayment" tabIndex={-1}>Погашение кредита</h2>
      <LoanCommandForm {...shared} tranche={false} />
    </section>;
  return <>
    {!bank && (renderOverview ? renderOverview(repaymentForm) : repaymentForm)}
    {(line || (bank && (tranches.length > 0 || more))) && <section className="panel loan-tranches" aria-labelledby="tranches">
      <h2 ref={title} id="tranches" tabIndex={-1}>{line ? "Транши" : "Выдача кредита"}</h2>
      {line && <>
        <Dl items={[
          ["Доступно для траншей", money(loan.available_limit, true)],
          ["Выдано по линии", money(loan.total_disbursed, true)],
          ["Последний день выборки", date(loan.terms.drawdown_deadline)],
        ]} />
        <p className="field-hint">Банк резервирует сумму при обработке запроса. Погашение долга не восстанавливает лимит.</p>
        {!bank && (!closed || pending?.kind === "TRANCHE") && <LoanCommandForm {...shared} tranche drawdown={drawdown} />}
      </>}
      <h3>{line ? "История траншей" : "История выдачи"}</h3>
      {!tranches.length && <p>Запросов траншей пока нет.</p>}
      {bankIssue && <p>{bankIssue}</p>}
      {tranches.map(row => <article className="loan-tranche-row" key={row.id}>
        <h4>{money(row.amount, true)} · {trancheStatuses[row.status]}</h4>
        <p>Запрошен {dateTime(row.requested_at)}{row.processed_at && ` · обработан ${dateTime(row.processed_at)}`}</p>
        {row.public_reason && <p>Причина: {row.public_reason}</p>}
        {bank && row.status === "PENDING" && <BankLoanDecision kind="TRANCHE" loanId={loan.id} requestId={row.id}
          etag={etag} reload={reload} approveDisabled={!!bankIssue} approveLabel={line ? "Выдать транш" : "Подтвердить выдачу"} />}
      </article>)}
      {more}
    </section>}

  </>;
}

type FormProps = Pick<Props, "loan" | "etag" | "reload"> & {
  tranche: boolean; drawdown?: string; storageKey: string; pending: LoanAttempt | null; setPending: (attempt: LoanAttempt | null) => void;
};

function LoanCommandForm({ loan, etag, reload, tranche, drawdown, storageKey, pending, setPending }: FormProps) {
  const retry = pending && (pending.kind === "TRANCHE") === tranche ? pending : null;
  const otherPending = !!pending && !retry;
  const fullAmount = loan.principal_outstanding.amount_kopecks + loan.accrued_interest.amount_kopecks;
  const [kind, setKind] = useState<LoanAttempt["kind"]>(retry?.kind ?? (tranche ? "TRANCHE" : "SCHEDULED"));
  const [amount, setAmount] = useState<number | undefined>(retry?.amount);
  const [issue, setIssue] = useState<MoneyInputIssue>();
  const [submitted, setSubmitted] = useState(false);
  const [notice, setNotice] = useState("");
  const action = useAction();
  const closed = loan.status === "CLOSED";
  const locked = action.busy || !!pending || closed;
  const inputId = tranche ? "tranche-amount" : "loan-command-amount";
  const operationIssue = tranche ? drawdown ?? (loan.available_limit.amount_kopecks <= 0 ? "Доступный лимит для нового транша исчерпан." : undefined)
    : closed ? "Кредит закрыт." : !fullAmount ? "Задолженности для погашения нет." : undefined;
  let amountError = issue ? moneyInputIssueMessage(issue) : undefined;
  if (!amountError && (amount === 0 || (submitted && amount === undefined))) amountError = "Укажите сумму больше нуля.";
  if (!amountError && tranche && amount !== undefined && amount > loan.available_limit.amount_kopecks) {
    amountError = `Доступно для выдачи до ${money(loan.available_limit, true)}.`;
  }

  async function send() {
    if (otherPending) return;
    setSubmitted(true);
    if (!retry && (!amount || amountError || operationIssue || closed)) return;
    await action.run(async () => {
      const attempt = retry ?? (amount ? { key: uuid(), etag, amount, kind } : null);
      if (!attempt) return;
      try {
        sessionStorage.setItem(storageKey, JSON.stringify(attempt));
      } catch {
        throw new ApiError(503, "Браузер не может сохранить запрос для повтора. Разрешите хранение данных сайта и повторите.");
      }
      setPending(attempt);
      setNotice("");
      const params = { path: { loan_id: loan.id }, header: { "Idempotency-Key": attempt.key, "If-Match": attempt.etag } };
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

  return <form onSubmit={e => { e.preventDefault(); void send(); }}>
    {!tranche && <Field label="Операция" htmlFor="loan-command"><Select id="loan-command" value={kind} disabled={locked || !fullAmount} onChange={e => {
      const next = e.target.value as RepaymentKind;
      setKind(next);
      if (next === "EARLY_FULL" && Number.isSafeInteger(fullAmount)) fillFullAmount();
    }}>
      {Object.entries(repaymentKinds).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
    </Select></Field>}
    <Field label={tranche ? "Сумма транша, ₽" : "Сумма"} htmlFor={inputId} error={retry ? undefined : amountError} hint={operationIssue}>
      <MoneyInput id={inputId} value={amount} invalid={!retry && !!amountError} disabled={locked || !!operationIssue}
        onChange={(value, problem) => { setAmount(value ?? undefined); setIssue(problem); }} />
    </Field>
    {!tranche && <p className="field-hint">Платёж проводит банк. При полном досрочном погашении он проверит сумму долга на дату проведения.</p>}
    {kind === "EARLY_FULL" && <p>Полный долг на {date(loan.as_of_date)} — {money({ currency: "RUB", amount_kopecks: fullAmount }, true)}. <button type="button" className="btn btn-quiet" disabled={locked || !Number.isSafeInteger(fullAmount)} onClick={fillFullAmount}>Взять эту сумму</button></p>}
    <ErrorNote error={action.error} />
    {retry && !action.busy && <p>Результат предыдущей отправки неизвестен. Повтор проверит тот же запрос с прежней суммой.</p>}
    {notice && <p role="status">{notice}</p>}
    <button className="btn btn-primary" disabled={action.busy || otherPending || (!retry && (closed || !!amountError || !!operationIssue))}>
      {action.busy ? "Отправляем…" : retry ? "Повторить запрос" : tranche ? "Запросить транш" : "Отправить запрос в банк"}
    </button>
  </form>;
}
