import { useState } from "react";
import { assessmentApi } from "../../api/http";
import { call } from "../../api/problem";
import type { paths } from "../../api/generated/assessment";
import type { BankCase, Candidate } from "../../api/types";
import { ErrorNote, useAction } from "../../components/ui";
import { money, months, rub } from "../../lib/format";
import { productName } from "../../lib/presentation";
import type { OfferBasis } from "./AssessmentPanel";

const path = "/backoffice/applications/{application_id}/credit-guidance";
type Recommendation = paths[typeof path]["post"]["responses"][200]["content"]["application/json"];

const labels: Record<Recommendation["action"], string> = {
  APPROVE: "Предложить запрошенные условия",
  COUNTER: "Подготовить контрпредложение",
  WAIT_INFO: "Дождаться ответа клиента",
  REVIEW: "Разобрать заявку вручную",
  RECHECK: "Обновить расчёт",
};

type Props = {
  kase: BankCase;
  basis: OfferBasis;
  onCandidate: (candidate: Candidate) => void;
};

export function CreditRecommendation({ kase, basis, onCandidate }: Props) {
  const [answer, setAnswer] = useState<Recommendation>();
  const act = useAction();
  const candidate = basis?.candidates.find((c) => c.candidate_id === answer?.candidate_id && Date.parse(c.valid_until) > Date.now());

  async function recommend() {
    setAnswer(undefined);
    const response = await act.run(() => call(assessmentApi.POST(path, {
      params: { path: { application_id: kase.id } },
      body: { version: kase.version },
    })));
    if (response) setAnswer(response);
  }

  return (
    <section className="panel helper" aria-labelledby="credit-recommendation-title">
      <div className="helper-head">
        <h2 id="credit-recommendation-title">Рекомендация по заявке</h2>
      </div>
      <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy} onClick={() => void recommend()}>
        Предложить следующий шаг
      </button>
      <ErrorNote error={act.error} />
      {act.busy && <p className="muted" role="status">Помощник проверяет расчёт и данные заявки…</p>}
      {answer && (
        <div className="helper-answer" aria-live="polite">
          {answer.candidate_id && !candidate ? (
            <p>Расчётный вариант больше недоступен. Запросите рекомендацию по текущей оценке.</p>
          ) : (
            <>
              <h3>{labels[answer.action]}</h3>
              <p className="field-hint">{answer.source === "model" ? "Вариант выбрал помощник" : "По правилам банка"}</p>
              <ul>{answer.reasons.map((reason) => <li key={reason}>{reason}</li>)}</ul>
              {candidate && (
                <>
                  <p>
                    {productName(candidate.product_name)} · {money(rub(candidate.schedule.amount_kopecks))} на {months(candidate.schedule.term_months)}.
                    {" "}Максимальный платёж {money(rub(candidate.schedule.payment_kopecks), true)}.
                  </p>
                  {kase.allowed_actions.includes("DECIDE") && <button type="button" className="btn btn-secondary btn-sm" onClick={() => onCandidate(candidate)}>Подставить в решение</button>}
                </>
              )}
              {answer.action === "WAIT_INFO" && <a href="#bank-client-communication">Открыть отправленный запрос</a>}
              {answer.action === "REVIEW" || answer.action === "RECHECK" ? (
                <a href="#assessment">Открыть оценку заявки</a>
              ) : null}
            </>
          )}
        </div>
      )}
    </section>
  );
}
