import { useEffect, useRef, useState } from "react";
import { assessmentApi, clientApi } from "../api/http";
import { ApiError, call, errorMessage } from "../api/problem";
import { money, rub } from "../lib/format";
import { readAssessmentInput } from "../pages/client/assessmentInput";

type Props = {
  applicationId: string;
  version: number;
  contextId: string;
  revision: string;
  source: string;
  label: string;
  onAccessLost: () => void;
};

export function FinancialEvidence({ applicationId, version, contextId, revision, source, label, onAccessLost }: Props) {
  const request = useRef<AbortController | null>(null);
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => () => request.current?.abort(), []);

  async function show() {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    const signal = controller.signal;
    const params = { path: { application_id: applicationId } };
    const changed = "Источник изменился. Задайте вопрос ещё раз, чтобы получить актуальные данные.";
    setBusy(true);
    setValue("");
    try {
      let text: string;
      if (source === "assessment-input:" + revision) {
        const input = await readAssessmentInput(applicationId, signal);
        const need = input.assessment_input.preferences?.purchase_need;
        if (input.version !== version || !need?.confirmed || need.required_now_kopecks == null || need.own_funds_kopecks == null) throw new ApiError(409, changed);
        text = `Вся закупка — ${money(rub(need.total_kopecks))}. Первый этап — ${money(rub(need.required_now_kopecks))}. Собственные средства — ${money(rub(need.own_funds_kopecks))}.`;
      } else {
        const app = await call(clientApi.GET("/client/applications/{application_id}", { params, signal }));
        const offer = app.offer;
        if (app.id !== applicationId || app.version !== version || app.pending_action || !["OFFER_AVAILABLE", "FORMALIZING"].includes(app.status) ||
          !offer || source !== "offer:" + offer.id || !(Date.parse(offer.expires_at) > Date.now())) throw new ApiError(409, changed);
        text = `${offer.product_name} · ${money(offer.amount)} на ${offer.term_months} мес.`;
      }
      const current = await call(assessmentApi.GET("/client/applications/{application_id}/help", {
        params: { ...params, query: { projection: "metadata" } }, signal,
      }));
      if (current.context_id !== contextId || current.source_revision !== revision) throw new ApiError(409, changed);
      if (!signal.aborted) setValue(text);
    } catch (error) {
      if (signal.aborted) return;
      if (error instanceof ApiError && [401, 403, 404].includes(error.status)) onAccessLost();
      else setValue(errorMessage(error));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }

  return <><button type="button" className="helper-field-link btn btn-quiet btn-sm" disabled={busy} onClick={() => void show()}>{label}</button>
    {(busy || value) && <p role="status">{busy ? "Проверяем источник…" : value}</p>}</>;
}
