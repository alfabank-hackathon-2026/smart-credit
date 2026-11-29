import type { components } from "../api/generated/client-credit";
import type { ClientApplication, Offer } from "../api/types";
import { ApiError } from "../api/problem";
import { uuid } from "../lib/util";
import { demoCreditTerms } from "./counteroffer";
import { command, checkCommandVersion, type CommandHistory } from "./command";

type S = components["schemas"];
const money = (amount_kopecks: number) => ({ amount_kopecks, currency: "RUB" as const });
export type DemoLoan = {
  loan: S["Loan"];
  months: number;
  schedule: S["ScheduleEntry"][];
  transactions: S["LoanTransaction"][];
  repayments: S["Repayment"][];
  "tranche-requests": S["TrancheRequest"][];
  commands: CommandHistory;
};

// Scenario operations share the opening business date, before the first instalment falls due.
function refresh(s: DemoLoan) {
  const loan = s.loan;
  const principal = loan.principal_outstanding.amount_kopecks;
  const schedule = demoCreditTerms(principal, s.months, loan.rate_bps, new Date(loan.opened_at)).payment_schedule!;
  s.schedule = schedule.map((row, i) => ({ id: s.schedule[i]?.id ?? uuid(), due_date: row.due_date,
    principal_due: money(row.principal_kopecks), interest_due: money(row.interest_kopecks),
    principal_paid: money(0), interest_paid: money(0), status: "PLANNED" }));
  loan.maturity_date = schedule[schedule.length - 1].due_date;
  loan.next_payment = s.schedule.find(row => row.principal_due.amount_kopecks > 0);
  const line = loan.terms.financing_mode === "NON_REVOLVING_LINE";
  const reserved = s["tranche-requests"].filter(r => r.status === "PENDING").reduce((sum, r) => sum + r.amount.amount_kopecks, 0);
  loan.available_limit = money(line ? loan.limit_amount.amount_kopecks - loan.total_disbursed.amount_kopecks - reserved : 0);
  const pendingPayment = s.repayments.some(row => row.status === "PENDING");
  loan.status = "ACTIVE";
  if (!principal && loan.total_disbursed.amount_kopecks) {
    if (line) loan.status = "REPAID";
    else if (!pendingPayment) loan.status = "CLOSED";
  }
}

export function openLoan(app: Pick<ClientApplication, "id" | "company" | "updated_at">, id: string, org: string, offer: Offer, postingId: string): DemoLoan {
  const terms = offer.credit_terms ?? demoCreditTerms(offer.amount.amount_kopecks, offer.term_months, offer.rate_bps, new Date(app.updated_at));
  const amount = terms.financing_mode === "SINGLE" ? offer.amount : money(0);
  const date = app.updated_at.slice(0, 10);
  const loan: S["Loan"] = { id, application_id: app.id, org_id: org, borrower_name: app.company.name, status: "ACTIVE",
    terms, limit_amount: offer.amount, rate_bps: offer.rate_bps, total_disbursed: amount, principal_outstanding: amount,
    available_limit: money(0), accrued_interest: money(0), overdue_principal: money(0), overdue_interest: money(0),
    securities: [], opened_at: app.updated_at, as_of_date: date, maturity_date: date, version: 1 };
  const state: DemoLoan = { loan, months: offer.term_months, schedule: [], repayments: [], "tranche-requests": [], commands: {},
    transactions: amount.amount_kopecks ? [{ id: postingId, loan_id: id, kind: "DISBURSEMENT", amount,
      principal_component: amount, interest_component: money(0), posted_at: app.updated_at, business_date: date }] : [] };
  refresh(state);
  return state;
}

export async function loanCommand(s: DemoLoan, request: Request, actor: string, section: "tranche-requests" | "repayments", id?: string) {
  const body = await request.json();
  const { loan } = s;
  const saved = command(s.commands, request, actor, body, () => {
    checkCommandVersion(request, loan.version);
    const tranche = section === "tranche-requests";
    const at = new Date().toISOString();
    let result: S["TrancheRequest"] | S["Repayment"];
    if (!id) {
      if (s[section].length >= 100) throw new ApiError(422, "Достигнут предел запросов по кредиту.");
      const amount = body.amount?.amount_kopecks;
      if (body.amount?.currency !== "RUB" || !Number.isSafeInteger(amount) || amount <= 0 || loan.status === "CLOSED") throw new ApiError(422, "Недопустимая сумма или кредит закрыт.");
      const row = { id: uuid(), loan_id: loan.id, amount: money(amount), status: "PENDING" as const, requested_at: at };
      if (tranche) {
        if (loan.terms.financing_mode !== "NON_REVOLVING_LINE" || amount > loan.available_limit.amount_kopecks ||
          at.slice(0, 10) > loan.terms.drawdown_deadline!) throw new ApiError(422, "Транш недоступен.");
        s["tranche-requests"].push(row);
        result = row;
      } else {
        if (!["SCHEDULED", "EARLY_PARTIAL", "EARLY_FULL"].includes(body.kind)) throw new ApiError(422, "Неизвестная операция.");
        result = { ...row, kind: body.kind };
        s.repayments.push(result);
      }
    } else {
      const row = s[section].find(item => item.id === id);
      if (!row) throw new ApiError(404, "Запрос не найден.");
      if (row.status !== "PENDING") throw new ApiError(409, "Запрос уже обработан.");
      const amount = row.amount.amount_kopecks;
      const principal = loan.principal_outstanding.amount_kopecks;
      if (body.outcome === "REJECT") {
        if (!body.public_reason?.trim()) throw new ApiError(422, "Укажите причину отказа.");
        row.status = "REJECTED";
        row.public_reason = body.public_reason;
      } else {
        if (body.outcome !== (tranche ? "APPROVE" : "CONFIRM")) throw new ApiError(422, "Неверное решение.");
        if ("kind" in row) {
          if (row.kind === "SCHEDULED" || amount > principal || (row.kind === "EARLY_FULL") !== (amount === principal)) {
            throw new ApiError(422, "Проверьте сумму и вид погашения на дату проведения.");
          }
          loan.principal_outstanding = money(principal - amount);
          row.status = "POSTED";
          row.interest_applied = money(0);
          row.principal_applied = row.amount;
        } else {
          loan.total_disbursed = money(loan.total_disbursed.amount_kopecks + amount);
          loan.principal_outstanding = money(principal + amount);
          row.status = "DISBURSED";
        }
        s.transactions.push({ id: uuid(), loan_id: loan.id, request_id: id, kind: tranche ? "DISBURSEMENT" : "REPAYMENT",
          business_date: loan.as_of_date, posted_at: at, amount: row.amount, principal_component: row.amount, interest_component: money(0) });
      }
      row.processed_at = at;
      result = row;
    }
    refresh(s);
    return { result, version: ++loan.version };
  });
  return Response.json(saved.result, { status: id ? 200 : 202, headers: { ETag: '"' + saved.version + '"' } });
}
