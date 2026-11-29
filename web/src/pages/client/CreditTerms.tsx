import type { components } from "../../api/generated/client-credit";
import { Dl } from "../../components/ui";
import { date, money, rub } from "../../lib/format";

type Schemas = components["schemas"];
export const securityKindLabel = { GUARANTEE: "Поручительство", COLLATERAL: "Залог" };
const statusLabel = { PENDING: "Ожидает проверки банком", VERIFIED: "Проверено банком", REJECTED: "Отклонено банком" };

export function CreditTermsView({ terms }: { terms?: Schemas["CreditTerms"] }) {
  if (!terms) return <p>Разовый кредит по условиям предложения.</p>;
  return <>
    <Dl items={[["Режим финансирования", terms.financing_mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия"], ...(terms.drawdown_deadline ? [["Последний день выборки транша", date(terms.drawdown_deadline)] as [string, string]] : []), ["Погашение", "Дифференцированные платежи"], ["Проценты", "Фиксированная ставка; ежедневно, ACT/365; оплата ежемесячно"]]} />
    {!!terms.payment_schedule?.length && <details open><summary>Согласованный график платежей</summary>
      <p>Максимальный платёж: {money(rub(Math.max(...terms.payment_schedule.map(p => p.payment_kopecks))), true)}.</p>
      <p>Даты закреплены от {date(terms.schedule_date!)}. Выдача возможна до первой даты платежа. При более поздней выдаче проценты до первого платежа уменьшатся, даты сохранятся. После первой даты потребуются новое предложение и ваше согласие. Суммы предполагают своевременное погашение.</p>
      <div className="table-wrap" role="region" aria-label="Таблица графика платежей" tabIndex={0}><table className="cases"><thead><tr><th>Дата</th><th>Платёж</th><th>Основной долг</th><th>Проценты</th><th>Остаток</th></tr></thead><tbody>
        {terms.payment_schedule.map(p => <tr key={p.number}><th scope="row">{date(p.due_date)}</th>{[p.payment_kopecks,p.principal_kopecks,p.interest_kopecks,p.balance_kopecks].map((v,i)=><td key={i}>{money(rub(v),true)}</td>)}</tr>)}
      </tbody></table></div>
    </details>}
    {terms.financing_mode === "NON_REVOLVING_LINE" && <p>Сумма предложения — совокупный лимит выдач. Проценты начисляются на фактически выданный остаток. Погашение не восстанавливает лимит.</p>}
    {terms.security_requirements.map((item, index) => <p key={`${item.kind}:${index}`}><strong>{securityKindLabel[item.kind]}</strong>: {item.description}{item.coverage_amount && ` · покрытие ${money(item.coverage_amount, true)}`}</p>)}
  </>;
}

export function SecuritiesView({ securities }: { securities: Schemas["SecurityItem"][] }) {
  return <>{securities.map((item) => <article key={item.id}><h3>{securityKindLabel[item.kind]} · {statusLabel[item.status]}</h3><p>{item.provider_name}{item.provider_inn && ` · ИНН ${item.provider_inn}`}</p><p>{item.description}</p>{item.coverage_amount && <p>Покрытие {money(item.coverage_amount, true)}</p>}{item.public_reason && <p>{item.public_reason}</p>}</article>)}</>;
}
