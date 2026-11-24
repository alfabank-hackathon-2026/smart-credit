import type { Product, PurposeTag } from "../api/types";
import { moneyShort, months } from "./format";
import { purposeLabel } from "./labels";

export function misfit(product: Product, amount: number | undefined, term: number | undefined, purpose?: PurposeTag): string | null {
  if (purpose && !product.purpose_tags.includes(purpose)) return `Цель «${purposeLabel[purpose]}» продукт не финансирует`;
  if (amount !== undefined && amount < product.min_amount.amount_kopecks) return `Сумма от ${moneyShort(product.min_amount)}`;
  if (amount !== undefined && amount > product.max_amount.amount_kopecks) return `Сумма до ${moneyShort(product.max_amount)}`;
  if (term !== undefined && term < product.min_term_months) return `Срок от ${months(product.min_term_months)}`;
  if (term !== undefined && term > product.max_term_months) return `Срок до ${months(product.max_term_months)}`;
  return null;
}
