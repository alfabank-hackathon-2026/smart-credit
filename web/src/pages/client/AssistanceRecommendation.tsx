import type { ReactNode } from "react";
import type { Product } from "../../api/types";
import { money, months, rate } from "../../lib/format";
import { documentLabel, purposeLabel } from "../../lib/labels";
import { productName } from "../../lib/presentation";

const iconPaths = {
  purpose: "M20.4 10.5a8.5 8.5 0 1 1-6.9-6.9M16.4 11.7a4.5 4.5 0 1 1-4.1-4.1M12 12l6-6m0 0V3.5L20.5 6H23l-3 3h-2V6Z",
  amount: "M19 6c0 1.7-3.1 3-7 3s-7-1.3-7-3 3.1-3 7-3 7 1.3 7 3Zm0 0v12c0 1.7-3.1 3-7 3s-7-1.3-7-3V6m14 4c0 1.7-3.1 3-7 3s-7-1.3-7-3m14 4c0 1.7-3.1 3-7 3s-7-1.3-7-3",
  term: "M7 3v4m10-4v4M4 10h16m-14-5h12a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2Zm3 9h1m4 0h1m-6 3h1",
  rate: "m6 18 12-12M9 7.5a1.5 1.5 0 1 1-3 0 1.5 1.5 0 0 1 3 0Zm9 9a1.5 1.5 0 1 1-3 0 1.5 1.5 0 0 1 3 0Z",
  documents: "M13 3H6a1 1 0 0 0-1 1v16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9l-6-6Zm0 0v6h6M8 13h8m-8 4h6",
  message: "M5 17a3 3 0 0 1-3-3V7a3 3 0 0 1 3-3h14a3 3 0 0 1 3 3v7a3 3 0 0 1-3 3h-8l-6 3v-3Zm3-6h.1m3.9 0h.1m3.9 0h.1",
  star: "m12 3 2.8 5.7 6.2.9-4.5 4.4 1.1 6.2-5.6-3-5.6 3 1.1-6.2L3 9.6l6.2-.9L12 3Z",
};

function RecommendationIcon({ name }: { name: keyof typeof iconPaths }) {
  return <svg aria-hidden="true" viewBox="0 0 24 24" width="18" height="18"
    fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
    <path d={iconPaths[name]} />
  </svg>;
}

export function recommendationTerms(product: Product) {
  return [
    ["purpose", "Цели кредита", product.purpose_tags.map(purpose => purposeLabel[purpose]).join(", ")],
    ["amount", "Сумма", `${money(product.min_amount)} — ${money(product.max_amount)}`],
    ["term", "Срок", `${product.min_term_months}–${months(product.max_term_months)}`],
    ["rate", "Ставка из каталога", product.indicative_rate_bps === undefined
      ? "Банк определит индивидуально"
      : `${rate(product.indicative_rate_bps)} годовых, предварительно`],
    ["documents", "Документы", product.required_document_types.map(type => documentLabel[type]).join(", ") || "Банк уточнит требования"],
  ] as const;
}

export function RecommendationReason({ reason }: { reason: string }) {
  return <p className="assistance-text recommendation-reason">
    <RecommendationIcon name="message" />
    <span>{reason}</span>
  </p>;
}

export function RecommendationCard({ product, recommended, selected, children }: {
  product: Product | undefined;
  recommended: boolean;
  selected: boolean;
  children?: ReactNode;
}) {
  return <article className={selected ? "recommendation-card recommendation-card-selected" : "recommendation-card"}>
    <div className="recommendation-card-heading">
      <h3>{product ? productName(product.name) : "Продукт больше недоступен"}</h3>
      {recommended && <span className="recommendation-badge">
        <RecommendationIcon name="star" />Агент рекомендует
      </span>}
    </div>
    {product && <dl className="recommendation-terms">
      {recommendationTerms(product).map(([icon, label, value]) => <div className="recommendation-term" key={icon}>
        <dt><span className="recommendation-term-icon"><RecommendationIcon name={icon} /></span>{label}</dt>
        <dd>{value}</dd>
      </div>)}
    </dl>}
    {children && <div className="recommendation-card-footer">{children}</div>}
  </article>;
}
