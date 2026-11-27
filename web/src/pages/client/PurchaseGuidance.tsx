import { useEffect, useRef, useState } from "react";
import { assessmentApi } from "../../api/http";
import { call } from "../../api/problem";
import type { paths } from "../../api/generated/assessment";
import { MoneyInput } from "../../components/inputs";
import { ErrorNote, Field, useAction } from "../../components/ui";
import { money, rub } from "../../lib/format";

import { readAssessmentInput } from "./assessmentInput";

const path = "/client/applications/{application_id}/credit-guidance";
type Request = paths[typeof path]["post"]["requestBody"]["content"]["application/json"];
type Response = paths[typeof path]["post"]["responses"][200]["content"]["application/json"];

const coverageMessage = {
  COVERS_TOTAL: "Суммы предложения и ваших средств хватает на всю закупку.",
  FUND_FIRST_STAGE: "На обязательную часть сейчас хватает. На остальную закупку потребуется дополнительное финансирование.",
  DISCUSS_GAP: "На обязательную часть сейчас не хватает. Обсудите сумму с банком или уточните, какие расходы можно перенести.",
};

type Props = Pick<Request, "version" | "offer_id"> & { applicationId: string };

export function PurchaseGuidance({ applicationId, version, offer_id }: Props) {
  const edited = useRef(false);
  const [loadError, setLoadError] = useState<unknown>(null);
  useEffect(() => {
    const controller = new AbortController();
    readAssessmentInput(applicationId, controller.signal).then(envelope => {
      const need = envelope.assessment_input.preferences?.purchase_need;
      if (controller.signal.aborted || edited.current || !need?.confirmed) return;
      setTotal(need.total_kopecks);
      setRequiredNow(need.required_now_kopecks);
      setOwnFunds(need.own_funds_kopecks);
      setAllAtOnce(need.mode === "ALL_NOW");
    }).catch(error => { if (!controller.signal.aborted) setLoadError(error); });
    return () => controller.abort();
  }, [applicationId]);
  const [description, setDescription] = useState("");
  const [total, setTotal] = useState<number | null | undefined>();
  const [requiredNow, setRequiredNow] = useState<number | null | undefined>();
  const [allAtOnce, setAllAtOnce] = useState(false);
  const [ownFunds, setOwnFunds] = useState<number | null | undefined>();
  const [extraction, setExtraction] = useState<Response["source"]>();
  const [result, setResult] = useState<Response["coverage"]>();
  const act = useAction();
  const first = allAtOnce ? total : requiredNow;
  const valid = total != null && first != null && total > 0 && first > 0 && first <= total && ownFunds != null && ownFunds >= 0 && ownFunds <= total;

  async function request(input: Pick<Request, "description" | "budget">) {
    setResult(undefined);
    return act.run(() => call(assessmentApi.POST(path, {
      params: { path: { application_id: applicationId } },
      body: { version, offer_id, ...input },
    })));
  }

  async function extract() {
    setExtraction(undefined);
    const response = await request({ description: description.trim() });
    if (!response) return;
    if (response.suggestion?.total_kopecks != null || response.suggestion?.required_now_kopecks != null) {
      setTotal(response.suggestion?.total_kopecks);
      setRequiredNow(response.suggestion?.required_now_kopecks);
      setAllAtOnce(false);
    }
    setExtraction(response.source);
  }

  async function calculate() {
    if (!valid) return;
    const response = await request({ budget: { total_kopecks: total, required_now_kopecks: first, own_funds_kopecks: ownFunds! } });
    setResult(response?.coverage);
  }

  return (
    <details className="panel summary" onChangeCapture={() => { edited.current = true; }}>
      <summary>Хватит ли кредита на закупку?</summary>
      <div className="sub-form">
        <ErrorNote error={loadError} />
        <Field label="Опишите закупку" htmlFor="purchase-description" hint="Например, станок за 2,8 млн нужен сейчас, а упаковочная линия за 2,2 млн может подождать.">
          <textarea id="purchase-description" rows={2} maxLength={600} value={description} disabled={act.busy} onChange={(event) => { setDescription(event.target.value); setExtraction(undefined); setResult(undefined); }} />
        </Field>
        <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy || !description.trim()} onClick={() => void extract()}>
          Заполнить суммы из описания
        </button>
        {extraction && (
          <p className="muted" role="status">
            {extraction === "rules" && total == null && first == null
              ? "Введите суммы вручную. Укажите, сколько стоит вся закупка и что нужно оплатить сейчас."
              : total && first ? "Проверьте суммы перед расчётом." : "Заполните недостающие суммы. Что нужно купить сейчас, а что может подождать?"}
          </p>
        )}
        <Field label="Вся закупка" htmlFor="purchase-total">
          <MoneyInput id="purchase-total" disabled={act.busy} value={total ?? undefined} invalid={total === null} onChange={(v) => { setTotal(v); setResult(undefined); }} />
        </Field>
        <label className="check">
          <input type="checkbox" checked={allAtOnce} disabled={act.busy} onChange={(event) => { setAllAtOnce(event.target.checked); setResult(undefined); }} />
          Вся закупка нужна сразу
        </label>
        {!allAtOnce && (
          <Field label="Расходы, которые нужны сейчас" htmlFor="purchase-first">
            <MoneyInput id="purchase-first" disabled={act.busy} value={requiredNow ?? undefined} invalid={requiredNow === null || (first != null && total != null && first > total)} onChange={(v) => { setRequiredNow(v); setResult(undefined); }} />
          </Field>
        )}
        <Field label="Свои средства на закупку" htmlFor="purchase-own" hint="Заполните, если готовы использовать их уже сейчас.">
          <MoneyInput id="purchase-own" disabled={act.busy} value={ownFunds ?? undefined} invalid={ownFunds === null || (ownFunds != null && total != null && ownFunds > total)} onChange={(v) => { setOwnFunds(v); setResult(undefined); }} />
        </Field>
        <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy || !valid} onClick={() => void calculate()}>
          Проверить покрытие расходов
        </button>
        <ErrorNote error={act.error} />
        {act.busy && <p className="muted" role="status">Помощник проверяет данные…</p>}
        {result && (
          <div className="helper-answer" aria-live="polite">
            <p><strong>{coverageMessage[result.action]}</strong></p>
            <dl>
              <dt>Сумма предложения</dt><dd>{money(rub(result.offer_amount_kopecks))}</dd>
              <dt>Не хватает на обязательную часть</dt><dd>{money(rub(result.first_gap_kopecks))}</dd>
              <dt>Не хватает на всю закупку</dt><dd>{money(rub(result.total_gap_kopecks))}</dd>
            </dl>
          </div>
        )}
      </div>
    </details>
  );
}
