import { useEffect, useState } from "react";
import { clientApi } from "../../api/http";
import { call } from "../../api/problem";
import type { ApplicationFormPatch, ClientApplication, Offer, Product, PurposeTag } from "../../api/types";
import { months, moneyShort, parseRubles, rub } from "../../lib/format";
import { purposeLabel, purposeOrder } from "../../lib/labels";

let cache: Promise<Product[]> | null = null;

export function loadProducts(): Promise<Product[]> {
  cache ??= call(clientApi.GET("/client/products")).then((r) => r.items).catch((e) => {
    cache = null;
    throw e;
  });
  return cache;
}

export function useProductNames(): Record<string, Product> {
  const [byId, setById] = useState<Record<string, Product>>({});
  useEffect(() => {
    loadProducts()
      .then((items) => setById(Object.fromEntries(items.map((p) => [p.id, p]))))
      .catch(() => undefined);
  }, []);
  return byId;
}

export type Prefill = { amount?: number; term?: number; purpose?: PurposeTag };

export function parseCatalogTerm(text: string): number | undefined {
  const term = /^\d+$/.test(text) ? Number(text) : 0;
  return term > 0 && term <= 2147483647 ? term : undefined;
}

export function prefillFromParams(params: URLSearchParams): Prefill {
  const amount = parseRubles(params.get("amount") ?? "");
  return {
    amount: amount !== null && amount > 0 ? amount : undefined,
    term: parseCatalogTerm(params.get("term") ?? ""),
    purpose: purposeOrder.find((purpose) => purpose === params.get("purpose")),
  };
}

export function prefillToParams(p: Prefill): Record<string, string> {
  const out: Record<string, string> = {};
  if (p.amount && p.amount > 0) {
    const kopecks = p.amount % 100;
    const rubles = (p.amount - kopecks) / 100;
    out.amount = kopecks ? `${rubles}.${String(kopecks).padStart(2, "0")}` : String(rubles);
  }
  if (p.term) out.term = String(p.term);
  if (p.purpose) out.purpose = p.purpose;
  return out;
}

export type DraftValues = { amount?: number | null; term?: number; purpose?: PurposeTag; description?: string; pendingPrefill?: ApplicationFormPatch };

const draftKey = (id: string) => `smart-credit:draft:${id}`;

export function rememberDraft(id: string, values: DraftValues) {
  try {
    localStorage.setItem(draftKey(id), JSON.stringify(values));
  } catch {
  }
}

export function forgetDraft(id: string) {
  try {
    localStorage.removeItem(draftKey(id));
  } catch {
  }
}

export function recallDraft(id: string): DraftValues {
  try {
    return JSON.parse(localStorage.getItem(draftKey(id)) ?? "{}") as DraftValues;
  } catch {
    return {};
  }
}

const offerKey = (id: string) => `smart-credit:accepted-offer:${id}`;

export function rememberOffer(applicationId: string, offer: Offer) {
  try {
    localStorage.setItem(offerKey(applicationId), JSON.stringify(offer));
  } catch {
  }
}

export function recallOffer(applicationId: string): Offer | undefined {
  try {
    const raw = localStorage.getItem(offerKey(applicationId));
    return raw ? (JSON.parse(raw) as Offer) : undefined;
  } catch {
    return undefined;
  }
}

export async function createDraft(product: Product, prefill: Prefill, key: string): Promise<ClientApplication> {
  const draft = await call(
    clientApi.POST("/client/applications", { params: { header: { "Idempotency-Key": key } }, body: { product_id: product.id } }),
  );
  const patch: ApplicationFormPatch = {};
  if (prefill.amount) patch.amount = rub(prefill.amount);
  if (prefill.term) patch.term_months = prefill.term;
  const purpose = prefill.purpose && product.purpose_tags.includes(prefill.purpose) ? prefill.purpose : undefined;
  if (purpose) patch.purpose = purpose;
  if (!Object.keys(patch).length) return draft;
  const values = { amount: prefill.amount, term: prefill.term, purpose };
  rememberDraft(draft.id, { ...values, pendingPrefill: patch });
  try {
    const saved = await call(
      clientApi.PATCH("/client/applications/{application_id}", {
        params: { path: { application_id: draft.id }, header: { "If-Match": `"${draft.version}"` } },
        body: patch,
        headers: { "Content-Type": "application/merge-patch+json" },
      }),
    );
    rememberDraft(draft.id, values);
    return saved;
  } catch {
    return draft;
  }
}

export function misfit(p: Product, amount: number | undefined, term: number | undefined, purpose?: PurposeTag): string | null {
  if (purpose && !p.purpose_tags.includes(purpose)) return `Цель «${purposeLabel[purpose]}» продукт не финансирует`;
  if (amount !== undefined && amount < p.min_amount.amount_kopecks) return `Сумма от ${moneyShort(p.min_amount)}`;
  if (amount !== undefined && amount > p.max_amount.amount_kopecks) return `Сумма до ${moneyShort(p.max_amount)}`;
  if (term !== undefined && term < p.min_term_months) return `Срок от ${months(p.min_term_months)}`;
  if (term !== undefined && term > p.max_term_months) return `Срок до ${months(p.max_term_months)}`;
  return null;
}
