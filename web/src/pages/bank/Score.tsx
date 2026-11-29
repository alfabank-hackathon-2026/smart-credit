import type { ScoreResult } from "../../api/types";
import { factorLabel, reasonLabel } from "../../lib/labels";

const bands = [
  { grade: "E", from: 0, to: 349, note: "Отказ" },
  { grade: "D", from: 350, to: 499, note: "Ручной разбор" },
  { grade: "C", from: 500, to: 649, note: "Ручной разбор" },
  { grade: "B", from: 650, to: 799, note: "Оферта после проверки" },
  { grade: "A", from: 800, to: 1000, note: "Оферта после проверки" },
];

const scoreInputLabel: Record<string, string> = {
  "features.revenue_12m": "выручка за 12 месяцев",
  "features.profit_12m": "прибыль за 12 месяцев",
  "features.total_debt": "долг по данным БКИ",
  "features.company_age_months": "срок работы компании",
  "features.overdue_count_12m": "число просрочек за 12 месяцев",
  "features.max_overdue_days": "максимальная длительность просрочки",
};

function dataIssueMessage({ code, field_path }: ScoreResult["data_issues"][number]): string {
  switch (code) {
    case "MISSING_VALUE":
      return scoreInputLabel[field_path] ? `Нет данных по показателю «${scoreInputLabel[field_path]}».` : "Проверьте, все ли данные для оценки заполнены.";
    case "ZERO_REVENUE":
      return "Выручка за 12 месяцев равна нулю.";
    case "INCONSISTENT_OVERDUE":
      return "Число просрочек не согласуется с их длительностью. Проверьте сведения БКИ.";
    default:
      return "Проверьте данные для оценки риска.";
  }
}

export function ScorePanel({ score, bureauUnavailable }: { score: ScoreResult | undefined; bureauUnavailable?: boolean }) {
  if (!score) {
    if (bureauUnavailable) return <p className="note note-attention">Балл риска не рассчитан. Банк не получил кредитную историю из БКИ.</p>;
    return <p className="muted">Оценки нет: скоринг ещё не выполнен или источник был недоступен (причина — в истории дела).</p>;
  }
  if (score.assessment_status !== "ASSESSED" || score.score === undefined) {
    return (
      <div className="note note-attention">
        Не удалось оценить заявку: {score.assessment_status === "INSUFFICIENT_DATA" ? "недостаточно данных" : "проверьте исходные данные"}.
        {score.data_issues.length > 0 && (
          <ul>
            {[...new Set(score.data_issues.map(dataIssueMessage))].map(message => <li key={message}>{message}</li>)}
          </ul>
        )}
      </div>
    );
  }
  const baseline = score.baseline_score ?? 500;
  const band = bands.find(item => item.grade === score.grade);
  const maxPoints = Math.max(1, ...(score.factor_contributions ?? []).map((f) => Math.abs(f.points)));
  return (
    <div className="score">
      <details className="score-categories">
        <summary>
          <strong className="score-letter" data-grade={band?.grade}>{band?.grade ?? "—"}</strong>
          <span className="score-description">
            <span className="muted">Категория риска</span>
            <strong>{band?.note ?? "Категория не указана"}</strong>
            <span>{score.score} из 1000 баллов</span>
          </span>
          <span className="score-scale-label">Шкала категорий</span>
        </summary>
        <table className="score-ranges">
          <caption>Чем выше балл, тем ниже риск</caption>
          <thead><tr><th scope="col">Категория</th><th scope="col">Баллы</th><th scope="col">Маршрут</th></tr></thead>
          <tbody>{bands.map(item => (
            <tr key={item.grade} aria-current={item === band ? "true" : undefined}>
              <th scope="row">{item.grade}{item === band && <span className="visually-hidden">, текущая категория</span>}</th>
              <td>{item.from}–{item.to}</td>
              <td>{item.note}</td>
            </tr>
          ))}</tbody>
        </table>
      </details>

      {score.reasons.length > 0 && (
        <ul className="reasons">
          {score.reasons.map((r) => (
            <li key={r.code} className={r.direction === "INCREASES_RISK" ? "risk-up" : "risk-down"}>
              <span aria-hidden>{r.direction === "INCREASES_RISK" ? "▲" : "▼"}</span>
              <span>
                <strong>{reasonLabel[r.code] ?? "Фактор кредитного риска"}</strong>
                {r.description && r.description !== reasonLabel[r.code] && <small>{r.description}</small>}
              </span>
              <span className="reason-points">
                {r.direction === "INCREASES_RISK" ? "−" : "+"}
                {r.contribution}
              </span>
            </li>
          ))}
        </ul>
      )}

      {score.factor_contributions && score.factor_contributions.length > 0 && (
        <div className="factors">
          <p className="muted">
            Разложение: база {baseline} + вклады факторов = {score.score}
          </p>
          {score.factor_contributions.map((f) => (
            <div key={f.factor_name} className="factor">
              <div className="factor-label">
                <strong className="factor-name">{factorLabel[f.factor_name] ?? "Фактор оценки"}</strong>
                {f.description && <small className="field-hint">{f.description}</small>}
              </div>
              <span className="factor-bar">
                <span
                  className={f.points >= 0 ? "pos" : "neg"}
                  style={{ width: `${(Math.abs(f.points) / maxPoints) * 50}%`, [f.points >= 0 ? "left" : "right"]: "50%" }}
                />
              </span>
              <span className="num">
                {f.points > 0 ? "+" : ""}
                {f.points}
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
