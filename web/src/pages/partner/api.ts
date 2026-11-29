import { useCallback, useEffect, useRef, useState } from "react";
import { authFetch } from "../../api/http";
import { ApiError, toApiError } from "../../api/problem";
import type { components } from "../../api/generated/partner-common";
import { etag, useIntents } from "../../lib/util";
import { dateRange } from "../../lib/format";
import { monthlyFields } from "../client/financialInput";
import { documentLabel, infoFieldLabel } from "../../lib/labels";

export type Schema = components["schemas"];
type Body = object | FormData;

async function response(path: string, init?: RequestInit) {
  const url = new URL("/api" + path, window.location.origin);
  const result = await authFetch(new Request(url, { ...init, cache: "no-store" }));
  if (!result.ok) throw toApiError(await result.json().catch(() => null), result);
  return result;
}

export async function partnerRead<T>(path: string, signal?: AbortSignal): Promise<T> {
  return (await response(path, { signal })).json();
}

export async function partnerFile(path: string, download: boolean) {
  return (await response(path + (download ? "?download=true" : ""))).blob();
}

export function usePartnerWrite() {
  const intent = useIntents();
  return function write<T>(path: string, body?: Body, version?: number, method = "POST"): Promise<T> {
    return intent(method + path).send(async key => {
      const headers = new Headers({ "Idempotency-Key": key });
      if (version !== undefined) headers.set("If-Match", etag(version));
      const multipart = body instanceof FormData;
      if (body && !multipart) headers.set("Content-Type", "application/json");
      const result = await response(path, { method, headers, body: multipart ? body : JSON.stringify(body) });
      return result.status === 204 ? undefined : result.json();
    });
  };
}

// Drop the previous identity's result immediately when the scope or resource changes.
export function usePartnerRead<T>(path?: string, optional = false, poll = false) {
  const [state, setState] = useState<{ path: string; data?: T; error?: unknown; missing?: boolean }>();
  const pending = useRef<AbortController | null>(null);
  const reload = useCallback(async () => {
    if (!path) return;
    pending.current?.abort();
    const abort = new AbortController();
    pending.current = abort;
    try {
      const data = await partnerRead<T>(path, abort.signal);
      if (!abort.signal.aborted) setState({ path, data });
    } catch (error) {
      if (!abort.signal.aborted) {
        const missing = optional && error instanceof ApiError && error.status === 404;
        setState(missing ? { path, missing } : { path, error });
      }
    }
  }, [path, optional]);
  useEffect(() => {
    void reload();
    return () => pending.current?.abort();
  }, [reload]);
  const missing = state?.path === path && state?.missing;
  useEffect(() => {
    if (!path || !poll || missing) return;
    const timer = window.setInterval(() => void reload(), 5000);
    return () => window.clearInterval(timer);
  }, [reload, path, poll, missing]);
  return { ...(state?.path === path ? state : undefined), reload };
}

export function itemName(item: Schema["CollectionItemSpec"]) {
  const labels: Record<string, string> = {
    "company.revenue_12m": infoFieldLabel.COMPANY_REVENUE_12M,
    "company.profit_12m": infoFieldLabel.COMPANY_PROFIT_12M,
    "company.obligations": infoFieldLabel.COMPANY_OBLIGATIONS,
    "form.amount": infoFieldLabel.APPLICATION_AMOUNT,
    "form.term_months": infoFieldLabel.APPLICATION_TERM_MONTHS,
    "form.purpose": infoFieldLabel.APPLICATION_PURPOSE,
    "form.purpose_description": "Назначение кредита",
    "company.legal_form": "Организационная форма",
    "company.tax_periods": "Налоговые периоды и режимы",
    "company.financial_period": "Отчётный период",
    "company.financial_basis": "Основа финансовых данных",
    "company.obligations_as_of": "Дата остатка обязательств",
    "financials.initial_cash_kopecks": "Денежный резерв",
    "financials.largest_customer_share_bps": "Доля крупнейшего клиента",
    "financials.debt_schedule_known": "Сведения о графике платежей по действующим долгам",
  };
  const path = item.field_path ?? "";
  const [, section, month, component] = path.split(".");
  let label = item.document_type ? documentLabel[item.document_type] : labels[path] ?? "Запрошенные сведения";
  if (path.startsWith("financials.") && section === "months" && Object.hasOwn(monthlyFields, component)) {
    label = monthlyFields[component as keyof typeof monthlyFields] + " за " + month;
  }
  if (path.startsWith("financials.debt_schedule.")) label = "График платежей по действующим долгам по " + month;
  return [label, item.period && dateRange(item.period.from, item.period.to)].filter(Boolean).join(" · ");
}
