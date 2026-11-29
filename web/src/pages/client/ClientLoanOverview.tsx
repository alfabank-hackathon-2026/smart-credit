import type { ReactNode } from "react";
import type { components } from "../../api/generated/client-credit";
import { Badge, Dl } from "../../components/ui";
import { CabinetIcon } from "../../components/CabinetIcon";
import { date, dateTime, money, rate, rub } from "../../lib/format";
import { repaymentKinds } from "./LoanOperations";

type Schemas = components["schemas"];
type Loan = Schemas["Loan"];
type Event = Schemas["TrancheRequest"] | Schemas["Repayment"];

export function ClientLoanOverview({ loan, events, form }: { loan: Loan; events: ReactNode; form: ReactNode }) {
  const closed = loan.status === "CLOSED";
  const payment = closed ? null : loan.next_payment;
  const principal = payment ? payment.principal_due.amount_kopecks - payment.principal_paid.amount_kopecks : 0;
  const interest = payment ? payment.interest_due.amount_kopecks - payment.interest_paid.amount_kopecks : 0;
  return <div className="loan-workspace">
    <div className="loan-action-column">
      <section className="panel loan-payment-summary" aria-labelledby="next-payment-heading">
        <h2 id="next-payment-heading">{closed ? "Кредит закрыт" : payment?.status === "OVERDUE" ? "Просроченный платёж" : "Ближайший платёж по графику"}</h2>
        {payment ? <>
          <div className="loan-payment-line">
            <strong>{money(rub(principal + interest))}</strong>
            <span><CabinetIcon icon="calendar" /><time dateTime={payment.due_date}>{date(payment.due_date)}</time></span>
          </div>
          <p className="loan-payment-breakdown">Основной долг <span>{money(rub(principal))}</span> · проценты <span>{money(rub(interest))}</span></p>
        </> : <p className="loan-no-payment">{closed ? "Предстоящих платежей нет." : "Платежей по графику пока нет."}</p>}
      </section>
      {form}
    </div>
    <div className="loan-overview-column">
      <section className="panel loan-balance" aria-labelledby="loan-balance-title">
        <h2 id="loan-balance-title">Состояние кредита</h2>
        <p className="loan-as-of">На {date(loan.as_of_date)}</p>
        <Dl items={[
          ["Совокупный лимит выдач", money(loan.limit_amount)],
          ["Выдано за всё время", money(loan.total_disbursed)],
          ["Остаток основного долга", money(loan.principal_outstanding)],
          ["Начисленные неоплаченные проценты", money(loan.accrued_interest)],
          ["Ставка годовых", rate(loan.rate_bps)],
          ["Погашение до", date(loan.maturity_date)],
        ]} />
        <details className="loan-balance-details" open={loan.status === "OVERDUE" || undefined}>
          <summary>Лимит и просрочка</summary>
          <Dl items={[
            ["Доступный лимит по данным банка", money(loan.available_limit)],
            ["Из основного долга просрочено", money(loan.overdue_principal)],
            ["Из процентов просрочено", money(loan.overdue_interest)],
          ]} />
        </details>
      </section>
      {events}
    </div>
  </div>;
}

const eventStatus = {
  PENDING: ["attention", "Ожидает решения банка"],
  DISBURSED: ["success", "Выдан"],
  POSTED: ["success", "Проведён"],
  REJECTED: ["danger", "Отклонён"],
} as const;

export function ClientLoanEvents({ repayments, issues, more }: {
  repayments: Schemas["Repayment"][]; issues: Schemas["TrancheRequest"][]; more: ReactNode;
}) {
  const events: Event[] = [...repayments, ...issues];
  events.sort((a, b) => Date.parse(b.requested_at) - Date.parse(a.requested_at));
  return <section className="panel loan-events" aria-labelledby="loan-events-title">
    <h2 id="loan-events-title">События по кредиту</h2>
    {events.length === 0 && <p>Операций пока нет.</p>}
    {events.map(row => {
      const repayment = "kind" in row;
      const [tone, label] = eventStatus[row.status];
      return <details className="loan-event" key={(repayment ? "repayment-" : "issue-") + row.id}>
        <summary>
          <span><strong>{repayment ? "Запрос на погашение" : "Выдача кредита"}</strong><span className="loan-event-amount">{money(row.amount)}</span></span>
          <Badge tone={tone}>{label}</Badge>
          <time dateTime={row.requested_at}>{dateTime(row.requested_at)}</time>
        </summary>
        <div className="loan-event-info">
          <p>Запрошен {dateTime(row.requested_at)}</p>
          {repayment && <p>{repaymentKinds[row.kind]}</p>}
          {row.processed_at && <p>Обработан {dateTime(row.processed_at)}</p>}
          {repayment && row.status === "POSTED" && <p>Погашено по основному долгу {money(row.principal_applied)}, по процентам {money(row.interest_applied)}.</p>}
          {row.public_reason && <p>{row.public_reason}</p>}
        </div>
      </details>;
    })}
    {more}
  </section>;
}
