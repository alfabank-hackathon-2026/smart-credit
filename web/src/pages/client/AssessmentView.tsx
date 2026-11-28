import { useEffect, useState } from "react";
import { assessmentApi } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { AssessmentChange, Candidate, ClientApplication, ClientAssessment } from "../../api/types";
import { CoverageBar } from "../../components/CashFlowChart";
import { AssessmentCashFlow } from "../../components/AssessmentCashFlow";
import { CompareBars } from "../../components/Compare";
import { Badge, ErrorNote, useNow } from "../../components/ui";
import { date, dateTime, money, months, rate, rub } from "../../lib/format";
import { assessmentStatusLabel } from "../../lib/labels";

const changeLabels: Record<string, string> = {
  policy_version: "Правила оценки", status: "Результат оценки",
  "financial.operating_margin_bps": "Доля потока в поступлениях", "financial.initial_cash_kopecks": "Денежный резерв",
  "financial.period_to": "Конец отчётного периода", "candidates.count": "Количество вариантов",
  "candidates.preferred.amount_kopecks": "Сумма рассчитанного варианта", "candidates.preferred.term_months": "Срок варианта",
  "candidates.preferred.payment_kopecks": "Максимальный платёж",
};

function changeValue(value: unknown, unit: string) {
  if (typeof value === "number") {
    if (unit === "KOPECKS") return money(rub(value), true);
    if (unit === "BASIS_POINTS") return rate(value);
    if (unit === "MONTHS") return months(value);
    return String(value);
  }
  if (typeof value !== "string") return "Нет данных";
  if (unit === "DATE") return date(value);
  if (unit === "STATUS") return assessmentStatusLabel[value] ?? value;
  return value;
}

function AssessmentChanges({ changes }: { changes: AssessmentChange[] | null }) {
  const visible = changes?.filter(change => changeLabels[change.path]) ?? [];
  if (!visible.length) return null;
  return <details className="assessment-details"><summary>Что изменилось после пересчёта</summary>
    <div className="table-wrap"><table className="cases"><thead><tr><th scope="col">Показатель</th><th scope="col">Раньше</th><th scope="col">Теперь</th></tr></thead>
      <tbody>{visible.map(change => <tr key={change.path}><th scope="row">{changeLabels[change.path]}</th>
        <td>{changeValue(change.previous, change.unit)}</td><td>{changeValue(change.current, change.unit)}</td></tr>)}</tbody>
    </table></div>
  </details>;
}

function OptionCard({ c, selected, onSelect, requested }: { c: Candidate; selected: boolean; onSelect: () => void; requested?: { amount: number; term: number } }) {
  const s = c.schedule;
  return (
    <article className={`option${selected ? " option-on" : ""}`}>
      <button type="button" className="option-select" aria-pressed={selected} onClick={onSelect}>
        <span>{c.product_name}</span>
        <span className="option-amount amount">{money(rub(s.amount_kopecks))}</span>
        <span>
          {months(s.term_months)} под {rate(s.rate_bps)}
        </span>
      </button>
      <dl className="option-terms">
        <div>
          <dt>Максимальный платёж</dt>
          <dd>{money(rub(s.payment_kopecks), true)}</dd>
        </div>
        <div>
          <dt>Переплата</dt>
          <dd>{money(rub(s.total_interest_kopecks))}</dd>
        </div>
      </dl>
      {requested && c.uncovered_need_kopecks > 0 && <p className="option-gap">Меньше запрошенной суммы на {money(rub(c.uncovered_need_kopecks))}</p>}
      <details className="option-details">
        <summary>Хватит ли денег на платежи</summary>
        <CoverageBar label="При обычных условиях" bps={c.base_coverage_bps} threshold={1.3} />
        <CoverageBar label="Если условия ухудшатся" bps={c.stress_coverage_bps} threshold={1.1} />
      </details>
      {!!s.payments?.length && <details className="option-details"><summary>Предварительный график платежей</summary><p>{s.method === "differentiated-act365-daily-half-up-v1" ? "Дифференцированные платежи; проценты ежедневно ACT/365, округление до копейки за каждый день." : `Исторический метод: ${s.method}`}</p>
        <div className="table-wrap"><table className="cases"><thead><tr>
          {["Дата", "Платёж", "Основной долг", "Проценты", "Остаток"].map(label => <th key={label} scope="col">{label}</th>)}
        </tr></thead><tbody>{s.payments.map(row => <tr key={row.number}><th scope="row">{row.due_date ? date(row.due_date) : row.period}</th>
          {[row.payment_kopecks, row.principal_kopecks, row.interest_kopecks, row.balance_kopecks].map((value, index) => <td key={index}>{money(rub(value), true)}</td>)}
        </tr>)}</tbody></table></div>
        <p>Сумма всех платежей {money(rub(s.total_payment_kopecks), true)}</p>
      </details>}
      {requested && selected && (
        <CompareBars
          rows={[
            { label: "Сумма", requested: requested.amount, offered: s.amount_kopecks, format: (n) => money(rub(n)) },
            { label: "Срок", requested: requested.term, offered: s.term_months, format: months },
          ]}
        />
      )}
    </article>
  );
}

const underReview = new Set<ClientApplication["status"]>(["SUBMITTED", "UNDER_REVIEW", "NEEDS_INFO"]);

export function AssessmentView({ app }: { app: ClientApplication }) {
  const [data, setData] = useState<ClientAssessment | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [selected, setSelected] = useState(0);
  const now = useNow();

  useEffect(() => {
    const request = new AbortController();
    call(assessmentApi.GET("/client/applications/{application_id}/assessment", { params: { path: { application_id: app.id } }, signal: request.signal }))
      .then((d) => {
        if (request.signal.aborted) return;
        setData(d);
        setError(null);
      })
      .catch((e) => {
        if (request.signal.aborted) return;
        if (e instanceof ApiError && (e.status === 404 || e.status === 501)) { setData(null); setError(null); }
        else setError(e);
      });
    return () => request.abort();
  }, [app.id, app.version]);

  if (error) return <ErrorNote error={error} />;
  if (!data) return null;
  const result = data.assessment;
  const decided = !underReview.has(app.status);
  if (!result) {
    if (app.status === "DRAFT" || decided) return null;
    return (
      <section className="panel assess">
        <h2>Оценка банка</h2>
        <p className="pending">
          <span className="spinner" aria-hidden />
          Банк проверяет данные компании. Результат появится здесь.
        </p>
      </section>
    );
  }

  const f = result.financial;
  const stale = data.freshness !== "CURRENT" || Date.parse(result.valid_until) <= now;
  if (decided) {
    return (
      <>
        <AssessmentChanges changes={result.changes} />
        {f && (
          <details className="panel summary">
            <summary>Расчёт доходов и расходов</summary>
            <p className="muted">Расчёт от {dateTime(result.as_of)}, показан для справки.</p>
            <AssessmentCashFlow financial={f} />
          </details>
        )}
      </>
    );
  }

  const candidates = stale ? [] : (result.candidates ?? []).filter(c => Date.parse(c.valid_until) > now);
  const option = candidates[Math.min(selected, candidates.length - 1)];
  const requested = app.form ? { amount: app.form.amount.amount_kopecks, term: app.form.term_months } : undefined;
  const tone = stale ? "muted" : result.status === "READY_FOR_CONFIRMATION" ? "success" : result.status === "REJECT" ? "danger" : "attention";

  return (
    <>
      <section className="panel assess" id="assessment" aria-labelledby="assess-title">
        <div className="assess-head">
          <div>
            <h2 id="assess-title">Оценка банка</h2>
            <p className="muted">
              Расчёт от {dateTime(result.as_of)}
              {data.freshness === "PENDING" && " — данные обновляются"}
            </p>
          </div>
          <Badge tone={tone}>{data.freshness === "PENDING" ? "Банк обновляет расчёт" : stale ? "Расчёт устарел" : (assessmentStatusLabel[result.status] ?? "Оценка заявки")}</Badge>
        </div>

        {stale && data.freshness !== "PENDING" && <p className="field-hint">Расчёт устарел: банк пересчитает его, когда получит новые данные. Варианты кредита появятся после пересчёта.</p>}

        {(result.issues ?? []).length > 0 && (
          <ul className="issues">
            {result.issues!.map((i) => (
              <li key={i.code + i.path}>{i.message}</li>
            ))}
          </ul>
        )}

        <AssessmentChanges changes={result.changes} />
        {f && (
          <details className="assessment-details">
            <summary>Доходы, расходы и платежи</summary>
            <AssessmentCashFlow financial={f} option={option} requestedAmount={requested?.amount} />
          </details>
        )}
      </section>

      {candidates.length > 0 && (
        <section className="panel" id="options" aria-labelledby="options-title">
          <h2 id="options-title">Варианты, которые рассчитал банк</h2>
          <p className="muted">
            Предварительные условия до {dateTime(result.valid_until)}. Банк пришлёт предложение после проверки.
          </p>
          <div className="options">
            {candidates.map((c, i) => (
              <OptionCard key={c.candidate_id} c={c} selected={c === option} onSelect={() => setSelected(i)} requested={requested} />
            ))}
          </div>
        </section>
      )}

    </>
  );
}
