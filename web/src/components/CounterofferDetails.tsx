import type { components } from "../api/generated/partner-common";
import { dateTime, money, months, rate } from "../lib/format";
import type { Tone } from "../lib/labels";
import { productName } from "../lib/presentation";
import { CreditTermsView, securityKindLabel } from "../pages/client/CreditTerms";
import { Badge } from "./ui";
import "./counteroffer.css";

type Schema = components["schemas"];
type Review = Schema["CounterofferReview"];
type Revision = Schema["CounterofferRevision"];

const statusLabel: Record<Schema["CounterofferStatus"], [string, Tone]> = {
  PENDING_AGENT: ["Ждёт согласования", "progress"],
  CHANGES_REQUESTED: ["Возвращено на доработку", "attention"],
  DECLINED: ["Отклонено", "neutral"],
  APPROVED: ["Согласовано", "success"],
  SUPERSEDED: ["Заменено новой версией", "neutral"],
  EXPIRED: ["Срок истёк", "attention"],
};

export const counterofferResultLabel: Record<Schema["CounterofferDecisionResult"], string> = {
  PENDING: "Банк обрабатывает решение",
  APPLIED: "Решение принято банком",
  STALE_VERSION: "Банк обновил условия. Проверьте текущую версию.",
  EXPIRED: "Срок предложения истёк. Дождитесь новых условий.",
  STATE_CONFLICT: "Заявка перешла на другой этап. Проверьте её статус.",
  TERMS_STALE: "Расчёт условий устарел. Банк подготовит новую версию.",
};

export function CounterofferStatus({ status }: { status: Revision["status"] }) {
  const [label, tone] = statusLabel[status];
  return <Badge tone={tone}>{label}</Badge>;
}

function financingMode(mode: Schema["FinancingMode"] | undefined) {
  if (!mode) return "—";
  return mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая линия";
}

function securities(kinds: Schema["SecurityKind"][] | undefined) {
  if (!kinds) return "—";
  return [...new Set(kinds)].sort().map(kind => securityKindLabel[kind]).join(", ") || "Без обеспечения";
}

export function CounterofferTerms({ revision }: { revision: Revision }) {
  const { original_terms: original, proposed_terms: proposed } = revision;
  const rows = [
    ["Продукт", productName(original.product_name), productName(proposed.product_name)],
    ["Сумма", money(original.amount), money(proposed.amount)],
    ["Срок", months(original.term_months), months(proposed.term_months)],
    ["Ставка", "—", rate(proposed.rate_bps)],
    ["Тип кредита", financingMode(original.financing_mode), financingMode(proposed.credit_terms.financing_mode)],
    ["Обеспечение", securities(original.security_kinds), securities(proposed.credit_terms.security_requirements.map(item => item.kind))],
  ];
  return <>
    <div className="table-wrap"><table className="counteroffer-terms">
      <thead><tr><td></td><th scope="col">Запрос клиента</th><th scope="col">Условия банка</th></tr></thead>
      <tbody>{rows.map(([label, before, after]) => <tr key={label}>
        <th scope="row">{label}</th><td>{before}</td><td className={before !== after ? "counteroffer-change" : undefined}>{after}</td>
      </tr>)}</tbody>
    </table></div>
    <p className="counteroffer-comment"><strong>Пояснение банка</strong><br />{revision.bank_explanation}</p>
    <details><summary>График и условия выдачи</summary><CreditTermsView terms={proposed.credit_terms} /></details>
  </>;
}

export function CounterofferHistory({ review }: { review: Review }) {
  const past = review.revisions.filter(revision => revision.proposal_version !== review.current.proposal_version).slice().reverse();
  if (!past.length && !review.decisions.length) return null;
  return <details>
    <summary>История согласования</summary>
    <ul className="counteroffer-history">
      {review.decisions.slice().reverse().map(decision => <li key={decision.decision_id}>
        <strong>{decision.action === "APPROVE" ? "Согласование" : decision.action === "DECLINE" ? "Отказ от предложения" : "Возврат на доработку"}</strong>
        <p className="muted">Версия {decision.proposal_version}, {dateTime(decision.decided_at)}</p>
        <p>{counterofferResultLabel[decision.result]}</p>
        {decision.comment && <p className="counteroffer-comment">{decision.comment}</p>}
      </li>)}
      {past.map(revision => <li key={revision.proposal_version}>
        <details><summary>Версия {revision.proposal_version} от {dateTime(revision.created_at)}</summary>
          <CounterofferStatus status={revision.status} />
          <CounterofferTerms revision={revision} />
        </details>
      </li>)}
    </ul>
  </details>;
}
