import { useId, useState } from "react";
import type { Money, Product } from "../../api/types";
import briefcase from "../../assets/catalog/briefcase.webp";
import shop from "../../assets/catalog/shop.webp";
import stock from "../../assets/catalog/stock.webp";
import terminal from "../../assets/catalog/terminal.webp";
import { money, moneyShort, months, rate } from "../../lib/format";
import { documentLabel, purposeLabel, purposeOrder } from "../../lib/labels";
import { productDescription, productName } from "../../lib/presentation";
import { securityKindLabel } from "./CreditTerms";

const artwork = new Map([
  ["FLEX", briefcase],
  ["SME_CASHFLOW_V2", terminal],
  ["SME_PROFILE_V2", shop],
  ["WORKING", stock],
  ["EXPRESS", stock],
  ["DEVELOPMENT", shop],
]);

type Props = {
  product: Product;
  mismatch: string | null;
  estimate: Money | null;
  disabled: boolean;
  onApply: () => void;
};

export function CatalogProduct({ product, mismatch, estimate, disabled, onApply }: Props) {
  const [expanded, setExpanded] = useState(false);
  const id = useId();
  const name = productName(product.name);
  const purposes = purposeOrder.filter((tag) => product.purpose_tags.includes(tag));
  const purpose = purposes.length === 1 ? purposeLabel[purposes[0]]
    : purposes.length === purposeOrder.length ? "На любые цели" : "На несколько целей";

  return (
    <article className="product" aria-labelledby={id + "-name"}>
      <div className="product-summary">
        <img className="product-art" src={artwork.get(product.code) ?? briefcase} alt="" width="840" height="560" loading="lazy" decoding="async" />
        {purposes.length > 0 && <span className="product-purpose">{purpose}</span>}
        <header className="product-intro">
          <h2 id={id + "-name"}>{name}</h2>
          <p>{productDescription(product.code, product.description)}</p>
        </header>
        <dl className="product-terms">
          <div>
            <dt>Сумма кредита</dt>
            <dd>До {moneyShort(product.max_amount)}</dd>
          </div>
          <div>
            <dt>Срок кредита</dt>
            <dd>{product.min_term_months !== product.max_term_months && `${product.min_term_months}–`}{months(product.max_term_months)}</dd>
          </div>
          {product.indicative_rate_bps !== undefined && <div>
            <dt>Ставка годовых</dt>
            <dd>От {rate(product.indicative_rate_bps)}</dd>
          </div>}
        </dl>
        {mismatch && <p className="product-why">Не подходит: {mismatch.toLowerCase()}</p>}
        {estimate !== null && <p className="product-estimate">Платёж в месяц <strong>≈ {money(estimate)}</strong></p>}
        <div className="product-actions">
          <button type="button" className={`btn ${mismatch ? "btn-secondary" : "btn-primary"}`} disabled={disabled || Boolean(mismatch)} onClick={onApply}>
            Оформить заявку
          </button>
          <button type="button" className="btn btn-quiet" aria-expanded={expanded} aria-controls={id + "-details"} onClick={() => setExpanded(!expanded)}>
            {expanded ? "Свернуть" : "Подробнее"}
          </button>
        </div>
      </div>
      <dl className="product-details" id={id + "-details"} hidden={!expanded}>
        <div><dt>Сумма кредита</dt><dd>{money(product.min_amount, true)} – {money(product.max_amount, true)}</dd></div>
        {purposes.length > 0 && <div><dt>Цели кредита</dt><dd>{purposes.map((tag) => purposeLabel[tag]).join(", ")}</dd></div>}
        <div><dt>Как выдаётся</dt><dd>{(product.financing_modes ?? ["SINGLE"]).map((mode) => mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая линия").join(", ")}</dd></div>
        {!!product.security_kinds?.length && <div><dt>Обеспечение</dt><dd>{product.security_kinds.map((kind) => securityKindLabel[kind]).join(", ")}</dd></div>}
        <div><dt>Документы</dt><dd>{product.required_document_types.length
          ? product.required_document_types.map((type) => documentLabel[type]).join(", ")
          : "Банк подберёт по форме бизнеса и налоговому режиму."}</dd></div>
      </dl>
    </article>
  );
}
