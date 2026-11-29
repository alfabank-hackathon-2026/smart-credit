import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { DocumentRequestDraft } from "../../assistant/documentReviewRequest";
import { profileClarification } from "./profileClarification";
import { assessmentApi } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { AssessmentFactor, AssessmentResult, BankAssessment, BankCase, Candidate } from "../../api/types";
import { CoverageBar } from "../../components/CashFlowChart";
import { AssessmentCashFlow } from "../../components/AssessmentCashFlow";
import { useSession } from "../../auth/session";
import { Badge, ErrorNote, useAction, useNow } from "../../components/ui";
import { date, dateTime, money, months, rate, rub } from "../../lib/format";
import { productName } from "../../lib/presentation";
import {
  assessmentStatusLabel,
  checkCodeLabel,
  conclusionLabel,
  freshnessLabel,
  planReasonLabel,
  sourceKindLabel,
  sourceStatusLabel,
  subjectRoleLabel,
  v2FactorLabel,
} from "../../lib/labels";
import { offerBasis, type OfferBasis } from "../../lib/assessmentAvailability";
export { offerBasis, type OfferBasis } from "../../lib/assessmentAvailability";
import { etag, useIntent, usePolling } from "../../lib/util";

const failureLabel: Record<string, string> = {
  BASE_CASH_GAP: "На запрошенных условиях денежного потока не хватает в базовом сценарии",
  STRESS_CASH_GAP: "На запрошенных условиях денег не хватает при падении выручки",
  BASE_COVERAGE_BELOW_MINIMUM: "В базовом сценарии поток покрывает платежи меньше чем в 1,3 раза",
  STRESS_COVERAGE_BELOW_MINIMUM: "При падении поступлений поток покрывает платежи меньше чем в 1,1 раза",
  PREFERRED_PAYMENT_EXCEEDED: "Платёж выше желаемого клиентом",
  PREFERRED_TERM_EXCEEDED: "Срок длиннее желаемого клиентом",
  PRODUCT_RANGE: "Условия вне диапазона продукта",
  BELOW_USEFUL_AMOUNT: "Доступная сумма ниже минимально полезной",
};

function factorValue(f: AssessmentFactor): string {
  if (f.unit === "DAYS") return `${f.value} дн. просрочки`;
  if (f.unit === "BASIS_POINTS") return `${(f.value / 100).toLocaleString("ru-RU", { maximumFractionDigits: 1 })}%`;
  return String(f.value);
}

function Factors({ result, current }: { result: AssessmentResult; current: boolean }) {
  const r = result.risk;
  return (
    <div className="v2-risk">
      <div className="score-head">
        {r.grade && <span className={`grade grade-${r.grade}`}>{r.grade}</span>}
        <div>
          {r.score !== undefined && r.score !== null ? (
            <>
              <strong className="score-value">{r.score}</strong>
              <span className="muted"> из 1000 по скоркарте денежного потока</span>
            </>
          ) : (
            <span className="muted">Балл не рассчитан: {r.status === "NOT_RUN" ? (result.checks.conclusion === "BLOCK" ? "есть стоп-фактор" : "проверки не завершены") : r.status === "INSUFFICIENT_DATA" ? "недостаточно данных" : "проверьте исходные данные"}</span>
          )}
        </div>
      </div>
      {r.score != null && <p className="field-hint">Баллы по экспертным правилам: выше — лучше показатели. 1000 не означает гарантированное одобрение. Посильность конкретного кредита проверяется отдельно.</p>}
      <ul className="v2-factors">
        {(r.factors ?? []).map((f) => (
          <li key={f.factor_id} id={current ? `help-target-${f.factor_id}` : undefined}>
            <div className="v2-factor-head">
              <strong>{v2FactorLabel[f.factor_id] ?? "Фактор оценки"}</strong>
              <span>{factorValue(f)}</span>
            </div>
            <span className="v2-factor-bar" aria-label={`${f.contribution} из ${f.max_points} баллов`}>
              <span style={{ width: `${f.max_points ? (f.contribution / f.max_points) * 100 : 0}%` }} />
            </span>
            {f.factor_id === "operating_margin" && <p className="field-hint">Доля поступлений после расходов, налогов и изъятий владельца, до платежей по кредитам.</p>}
            <small>
              {f.contribution} из {f.max_points} баллов, вес {Math.round(f.weight_bps / 100)}%
              {f.period_from && ` · ${f.period_from} — ${f.period_to}`}
            </small>
          </li>
        ))}
      </ul>
    </div>
  );
}

function Checks({ result, current }: { result: AssessmentResult; current: boolean }) {
  const c = result.checks;
  return (
    <div className="v2-checks">
      <h3>Проверки по источникам</h3>
      <p>Допуск: <strong className={`conclusion conclusion-${c.conclusion}`}>{conclusionLabel[c.conclusion] ?? "Требует проверки"}</strong></p>
      {!!c.codes?.length && <ul className="source-reasons">{[...new Set(c.codes.map(code => checkCodeLabel[code] ?? "Требуется дополнительная проверка"))].map(label => <li key={label}>{label}</li>)}</ul>}
      <div className="table-wrap">
        <table className="cases sources" aria-label="Результаты проверок по источникам">
          <thead>
            <tr>
              <th>Источник</th>
              <th>Лицо</th>
              <th>Ответ</th>
              <th>Вывод</th>
            </tr>
          </thead>
          <tbody>
            {(c.sources ?? []).map((s, i) => (
              <tr key={s.id} id={current ? `help-target-source:${i}` : undefined}>
                <td data-label="Источник">{sourceKindLabel[s.kind] ?? "Внешний источник"}</td>
                <td data-label="Лицо">{subjectRoleLabel[s.role] ?? "Связанное лицо"}</td>
                <td data-label="Ответ">{sourceStatusLabel[s.status] ?? "Требует проверки"}</td>
                <td data-label="Вывод" className={`conclusion conclusion-${s.conclusion}`}>{conclusionLabel[s.conclusion] ?? "Требует проверки"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {c.registration_date_is_activity_proxy && <p className="field-hint">Начало деятельности оценено по дате регистрации.</p>}
    </div>
  );
}

function OptionRow({ c, selected, onSelect, onUse, canUse, requested }: { c: Candidate; selected: boolean; onSelect: () => void; onUse?: () => void; canUse: boolean; requested: number }) {
  const s = c.schedule;
  return (
    <li id={onUse ? `help-target-${c.candidate_id}` : undefined} className={`v2-option${selected ? " on" : ""}`}>
      <button type="button" className="option-select" aria-pressed={selected} onClick={onSelect}>
        <strong className="amount">{money(rub(s.amount_kopecks))}</strong>
        <span>
          {months(s.term_months)}, {rate(s.rate_bps)}, максимальный платёж {money(rub(s.payment_kopecks), true)}
        </span>
        <span className="muted">
          {productName(c.product_name)}
          {c.uncovered_need_kopecks > 0 ? `, не хватает ${money(rub(c.uncovered_need_kopecks))} из ${money(rub(requested))}` : ""}
        </span>
      </button>
      <details><summary>График расчётного варианта</summary><p>{s.method === "differentiated-act365-daily-half-up-v1" ? "Дифференцированные платежи, ежедневные проценты ACT/365." : `Исторический метод: ${s.method}`}</p>
        <p>Общая выплата {money(rub(s.total_payment_kopecks), true)} · проценты {money(rub(s.total_interest_kopecks), true)}</p>
        {!!s.payments?.length && <div className="table-wrap"><table className="cases">
          <thead><tr><th>Месяц</th><th>Платёж</th><th>Долг</th><th>Проценты</th><th>Остаток</th></tr></thead>
          <tbody>{s.payments.map(p => <tr key={p.number}><th scope="row">{p.due_date ?? p.period}</th>
            {[p.payment_kopecks, p.principal_kopecks, p.interest_kopecks, p.balance_kopecks].map((value, i) => <td key={i}>{money(rub(value), true)}</td>)}</tr>)}</tbody>
        </table></div>}
      </details>
      <CoverageBar label="База" bps={c.base_coverage_bps} threshold={1.3} />
      <CoverageBar label="Стресс" bps={c.stress_coverage_bps} threshold={1.1} />
      {onUse && <button type="button" className="btn btn-secondary btn-sm" disabled={!canUse} onClick={onUse} title={canUse ? undefined : "Вариант можно предложить по актуальной оценке, когда дело у вас в работе"}>
        Предложить этот вариант
      </button>}
    </li>
  );
}

const changeLabels: Record<string, string> = {
  "risk.score": "Балл риска", status: "Итог оценки",
  "financial.operating_margin_bps": "Операционная маржа", "financial.initial_cash_kopecks": "Денежный резерв", "financial.period_to": "Конец периода",
  "candidates.count": "Количество вариантов", "candidates.preferred.amount_kopecks": "Сумма варианта", "candidates.preferred.term_months": "Срок",
  "candidates.preferred.payment_kopecks": "Платёж",
};

function changeValue(value: unknown, unit: string): string {
  if (value == null) return "нет данных";
  if (typeof value === "number") {
    if (unit === "KOPECKS") return money(rub(value), true);
    if (unit === "BASIS_POINTS") return rate(value);
    if (unit === "MONTHS") return months(value);
  }
  if (typeof value === "string" && unit === "STATUS") return assessmentStatusLabel[value] ?? "Статус не указан";
  if (typeof value === "string" && unit === "DATE") return date(value);
  return String(value);
}

function AssessmentChanges({ changes }: { changes: AssessmentResult["changes"] }) {
  const visible = changes?.filter(change => Object.hasOwn(changeLabels, change.path)) ?? [];
  if (!visible.length) return null;

  return <details className="assessment-details"><summary>Что изменилось после пересчёта</summary>
    <ul>{visible.map(c => <li key={c.path}>
      {changeLabels[c.path]}: {changeValue(c.previous, c.unit)} → {changeValue(c.current, c.unit)}
      {c.previous_period_from && <small> · {date(c.previous_period_from)} — {date(c.previous_period_to ?? undefined)}</small>}
      {c.current_period_from && <small> → {date(c.current_period_from)} — {date(c.current_period_to ?? undefined)}</small>}
    </li>)}</ul>
  </details>;
}

function AssessmentResultView({ result, requested, onUse, canUse }: {
  result: AssessmentResult; requested?: number; onUse?: (candidate: Candidate) => void; canUse?: boolean;
}) {
  const [selected, setSelected] = useState(0);
  const candidates = result.candidates ?? [];
  const option = candidates[Math.min(selected, candidates.length - 1)];
  return <>
    {result.status === "MANUAL_REVIEW" && result.risk.status === "ASSESSED" && <p className="note note-attention">Категория {result.risk.grade} требует ручного разбора. По текущей политике варианты рассчитываются для A и B. Запросите уточнения или зафиксируйте отказ с объяснением.</p>}
    {result.status === "NO_AFFORDABLE_OPTION" && <p className="note note-attention">Балл рассчитан, но допустимых условий кредита не найдено. Проверьте платежи по действующим долгам, стрессовый поток и ограничения клиента.</p>}
    {(result.original_failure_codes ?? []).length > 0 && (
      <p className="note note-attention">
        Запрошенные условия: {result.original_failure_codes!.map((c) => failureLabel[c] ?? "не соответствуют условиям кредитования").join("; ")}.
      </p>
    )}
    {(result.issues ?? []).length > 0 && (
      <ul className="issues">
        {result.issues!.map((i) => (
          <li key={i.code + i.path}>
            {i.message}
          </li>
        ))}
      </ul>
    )}
    <AssessmentChanges changes={result.changes} />
    <div className="assessment-evidence">
      <Factors result={result} current={!!onUse} />
      <Checks result={result} current={!!onUse} />
    </div>
    {result.financial && (
      <AssessmentCashFlow
        financial={result.financial}
        option={option}
        requestedAmount={requested}
      />
    )}
    {candidates.length > 0 && (
      <>
        <h3>Расчётные варианты</h3>
        <ul className="v2-options" id={onUse ? "options" : undefined}>
          {candidates.map((c, i) => (
            <OptionRow
              key={c.candidate_id}
              c={c}
              selected={i === selected}
              onSelect={() => setSelected(i)}
              onUse={onUse && (() => onUse(c))}
              canUse={!!canUse && Date.parse(c.valid_until) > Date.now()}
              requested={requested ?? (c.schedule.amount_kopecks + c.uncovered_need_kopecks)}
            />
          ))}
        </ul>
        {onUse && <p className="field-hint">Варианты действуют до {dateTime(result.valid_until)}. Банк примет только ставку и условия из актуального расчёта.</p>}
      </>
    )}
  </>;
}

function HistoricalResult({ result }: { result: AssessmentResult }) {
  const [open, setOpen] = useState(false);
  return <details onToggle={e => setOpen(e.currentTarget.open)}><summary>Открыть исторический расчёт</summary>
    {open && <AssessmentResultView result={result} />}
  </details>;
}

export function BankAssessmentPanel({ kase, onUse, onChanged, onBasis, onRequestInfo }: { onRequestInfo: (draft: DocumentRequestDraft) => void; kase: BankCase; onUse: (c: Candidate) => void; onChanged: () => void; onBasis: (b: OfferBasis) => void }) {
  const { user } = useSession();
  const [data, setData] = useState<BankAssessment | null>(null);
  const [missing, setMissing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [history, setHistory] = useState<AssessmentResult[] | null>(null);
  const now = useNow();
  const historyAction = useAction();
  const recheck = useAction();
  const recheckIntent = useIntent();

  const assessmentRequest = useRef<AbortController | null>(null);
  const load = useCallback(async () => {
    assessmentRequest.current?.abort();
    const request = new AbortController();
    assessmentRequest.current = request;
    try {
      const d = await call(assessmentApi.GET("/backoffice/applications/{application_id}/assessment", { params: { path: { application_id: kase.id } }, signal: request.signal }));
      if (request.signal.aborted) return;
      setData(d);
      setMissing(false);
      setError(null);
    } catch (e) {
      if (request.signal.aborted) return;
      setData(null);
      setMissing(e instanceof ApiError && e.status === 404);
      setError(e instanceof ApiError && e.status === 404 ? null : e);
    }
  }, [kase.id]);

  useEffect(() => { void load(); return () => assessmentRequest.current?.abort(); }, [load, kase.version, kase.audit_version]);
  const basis = useMemo(() => missing || data?.version !== kase.version ? null : offerBasis(data, now), [data, missing, now, kase.version]);
  useEffect(() => onBasis(basis), [basis, onBasis]);
  usePolling(load, 3000, basis?.freshness === "PENDING");

  if (missing || (!data && !error)) return null;
  if (error) return <ErrorNote error={error} onRetry={load} />;
  const result = data!.assessment;
  const canDecide = kase.allowed_actions.includes("DECIDE");
  const freshness = basis?.freshness ?? "NOT_RUN";
  const fresh = freshness === "CURRENT";
  const pending = freshness === "PENDING";
  const stopped = freshness === "NOT_RUN" && kase.status === "MANUAL_REVIEW";
  const stopReason = (kase.triggered_rules ?? []).map((code) => planReasonLabel[code]).filter(Boolean).join(". ");
  const canUse = canDecide && fresh;
  const canRecheck = !!user && kase.assignee_id === user.id && ["MANUAL_REVIEW", "NEEDS_INFO", "AGENT_NEGOTIATION"].includes(kase.status);

  const clarification = profileClarification(kase);
  const needsCorrection = stopped && clarification.paths.size > 0;
  const waitingForCorrection = kase.status === "NEEDS_INFO" && clarification.paths.size > 0;
  const canRequest = canDecide && canRecheck && needsCorrection && clarification.draft;

  async function runRecheck() {
    await recheck.run(async () => {
      await recheckIntent.send((key) =>
        call(
          assessmentApi.POST("/backoffice/applications/{application_id}/recheck", {
            params: { path: { application_id: kase.id }, header: { "If-Match": etag(kase.version), "Idempotency-Key": key } },
          }),
        ),
      );
      onChanged();
      await load();
    });
  }

  async function loadHistory() {
    await historyAction.run(async () => {
      const h = await call(assessmentApi.GET("/backoffice/applications/{application_id}/assessments", { params: { path: { application_id: kase.id } } }));
      setHistory(h.items);
    });
  }


  return (
    <section className="panel v2" id="assessment" aria-labelledby="v2-title">
      <div className="assess-head">
        <div>
          <h2 id="v2-title">Оценка денежного потока</h2>
          {result && <p className="muted">Расчёт от {dateTime(result.as_of)}</p>}
        </div>
        <span className="v2-badges">
          <Badge tone={fresh ? "success" : pending ? "progress" : "attention"}>{needsCorrection ? "Нужно уточнить данные" : stopped ? "Расчёт остановлен" : freshnessLabel[freshness]}</Badge>
          {result && <Badge tone={result.status === "REJECT" ? "danger" : result.status === "READY_FOR_CONFIRMATION" ? "success" : "attention"}>{assessmentStatusLabel[result.status] ?? "Оценка заявки"}</Badge>}
        </span>
      </div>

      {!result && !needsCorrection && !waitingForCorrection &&
        (pending ? (
          <p className="pending">
            <span className="spinner" aria-hidden />
            Оценка выполняется…
          </p>
        ) : (
          <p className="muted">{stopReason ? `${stopReason}.` : stopped ? "Заявка передана на ручной разбор до расчёта." : "Расчёт денежного потока не выполнен."}</p>
        ))}

      {result && freshness === "STALE" && <p className="field-hint">Показаны результаты предыдущего расчёта. Для предложения клиенту нужна актуальная оценка.</p>}
      {!needsCorrection && kase.status === "MANUAL_REVIEW" && canRecheck && kase.checks?.bureau_error && !pending && <p className="note note-attention">Проверьте ответ БКИ в разделе «Проверки». Когда источник станет доступен, нажмите «Пересчитать оценку».</p>}
      {needsCorrection && <p>Проверка нашла расхождения в сведениях компании. Причины указаны в требованиях к заявке. После ответа клиента банк проверит обновлённые данные.</p>}
      {waitingForCorrection && <p>Банк ожидает ответ клиента. После получения сведений проверка возобновится.</p>}

      {result && <AssessmentResultView key={result.assessment_id} result={result} requested={kase.application.amount.amount_kopecks} canUse={canUse} onUse={onUse} />}

      {canRecheck && !waitingForCorrection && kase.status === "NEEDS_INFO" && <p className="field-hint">Пересчёт закроет текущий запрос данных клиенту и вернёт заявку на проверку.</p>}
      <ErrorNote error={recheck.error} />
      <div className="form-actions">
        {canRequest && <button type="button" className="btn btn-secondary btn-sm" onClick={() => onRequestInfo(canRequest)}>{clarification.label}</button>}
        {canRecheck && !needsCorrection && !waitingForCorrection && (
          <button type="button" className="btn btn-secondary btn-sm" disabled={recheck.busy} onClick={() => void runRecheck()}>
            {recheck.busy ? "Запускаем…" : "Пересчитать оценку"}
          </button>
        )}
        <button type="button" className="btn btn-quiet btn-sm" disabled={historyAction.busy} onClick={() => void loadHistory()}>
          История оценок
        </button>
      </div>
      <ErrorNote error={historyAction.error} onRetry={() => void loadHistory()} />
      {history && <p className="field-hint">{history.length ? `Последние оценки: ${history.length} (до 20 записей).` : "История оценок пока пуста."}</p>}
      {history && (
        <ol className="audit">
          {history.map((h) => (
            <li key={h.assessment_id}>
              <time dateTime={h.as_of}>{dateTime(h.as_of)}</time>
              <div>
                <strong>
                  {assessmentStatusLabel[h.status] ?? "Оценка заявки"}
                </strong>
                <p>
                  {h.risk.grade ? `Категория ${h.risk.grade}, ${h.risk.score}. ` : ""}
                  Вариантов: {(h.candidates ?? []).length}.
                </p>
                <HistoricalResult result={h} />
              </div>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}
