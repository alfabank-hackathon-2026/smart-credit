import { useEffect, useState } from "react";
import { clientApi, getSessionEpoch, isMock } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { ApplicationFormPatch, ClientApplication, Offer, Product, PurposeTag } from "../../api/types";
import { parseRubles, rub } from "../../lib/format";
import { purposeOrder } from "../../lib/labels";
import { misfit } from "../../lib/productFit";

import { decodeDraft, isRecord, positiveInteger, type DraftValues } from "./draftRecovery";

import { demoCachePrefix } from "../../demo/scenarios";

export { misfit };

const CATALOG_TTL = 60_000;
let cache: { epoch: number; expires: number; promise: Promise<Product[]> } | null = null;

export function loadProducts(force = false): Promise<Product[]> {
  const epoch = getSessionEpoch();
  if (!force && cache?.epoch === epoch && Date.now() < cache.expires) return cache.promise;
  const promise = call(clientApi.GET("/client/products")).then((r) => {
    if (!Array.isArray(r.items)) throw new ApiError(502, "Некорректный каталог продуктов.");
    return r.items;
  }).catch((error) => {
    if (cache?.promise === promise) cache = null;
    throw error;
  });
  cache = { epoch, expires: Date.now() + CATALOG_TTL, promise };
  return promise;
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

export const CATALOG_MAX_TERM_MONTHS = 36;

export function parseCatalogTerm(text: string): number | undefined {
  const term = /^\d+$/.test(text) ? Number(text) : 0;
  return term > 0 && term <= CATALOG_MAX_TERM_MONTHS ? term : undefined;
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

const DRAFT_TTL = 24 * 60 * 60 * 1000;
const draftKey = (id: string) => `${demoCachePrefix}draft-v2:${id}`;

export function rememberDraft(id: string, values: DraftValues) {
  try {
    sessionStorage.setItem(draftKey(id), JSON.stringify({ ...values, expiresAt: Date.now() + DRAFT_TTL }));
  } catch {
    // Storage may be disabled. The editor still warns about unsaved data.
  }
}

export function forgetDraft(id: string) {
  try { sessionStorage.removeItem(draftKey(id)); } catch { /* storage unavailable */ }
}

export function recallDraft(id: string): DraftValues {
  try {
    const value = decodeDraft(JSON.parse(sessionStorage.getItem(draftKey(id)) ?? "null"));
    if (!value) forgetDraft(id);
    return value ?? {};
  } catch { forgetDraft(id); return {}; }
}

const offerKey = (id: string) => `${demoCachePrefix}accepted-offer:${id}`;

export function rememberOffer(applicationId: string, offer: Offer) {
  if (!isMock) return;
  try {
    sessionStorage.setItem(offerKey(applicationId), JSON.stringify(offer));
  } catch {
  }
}

export function recallOffer(applicationId: string): Offer | undefined {
  if (!isMock) return undefined;
  try {
    const raw = sessionStorage.getItem(offerKey(applicationId));
    const value: unknown = raw ? JSON.parse(raw) : null;
    if (!isRecord(value) || typeof value.id !== "string" || typeof value.product_id !== "string" ||
        typeof value.product_name !== "string" || !positiveInteger(value.term_months) || typeof value.rate_bps !== "number" ||
        !isRecord(value.amount) || value.amount.currency !== "RUB" || !positiveInteger(value.amount.amount_kopecks)) return undefined;
    return value as Offer;
  } catch {
    return undefined;
  }
}

export async function createDraft(product: Product, prefill: Prefill, key: string): Promise<ClientApplication> {
  const limitation = misfit(product, prefill.amount, prefill.term, prefill.purpose);
  if (limitation) throw new ApiError(422, `Продукт больше не подходит под запрос. ${limitation}.`, "PRODUCT_DOES_NOT_FIT");
  const draft = await call(
    clientApi.POST("/client/applications", { params: { header: { "Idempotency-Key": key } }, body: { product_id: product.id } }),
  );
  const patch: ApplicationFormPatch = {};
  if (prefill.amount) patch.amount = rub(prefill.amount);
  if (prefill.term) patch.term_months = prefill.term;
  const purpose = prefill.purpose && product.purpose_tags.includes(prefill.purpose)
    ? prefill.purpose
    : product.purpose_tags.length === 1
      ? product.purpose_tags[0]
      : undefined;
  if (purpose) patch.purpose = purpose;
  if (!Object.keys(patch).length) return draft;
  const values = { amount: prefill.amount, term: prefill.term, purpose };
  rememberDraft(draft.id, { ...values, pendingPrefill: patch, baseVersion: draft.version });
  try {
    const saved = await call(
      clientApi.PATCH("/client/applications/{application_id}", {
        params: { path: { application_id: draft.id }, header: { "If-Match": `"${draft.version}"` } },
        body: patch,
        headers: { "Content-Type": "application/merge-patch+json" },
      }),
    );
    rememberDraft(draft.id, { ...values, baseVersion: saved.version });
    return saved;
  } catch {
    return draft;
  }
}
