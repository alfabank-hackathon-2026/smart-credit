import { Badge, ErrorNote, useAction, useNow } from "../../components/ui";
import { assessmentStatusLabel, clientStatusLabel } from "../../lib/labels";
import { dateTime, money, months, rate, rub } from "../../lib/format";
import { type Schema, usePartnerRead, usePartnerWrite } from "./api";
import { CaseProgress } from "./CaseProgress";
import "./bankPanels.css";

function AssessmentSummary({ summary }: { summary: Schema["AgentAssessmentSummary"] }) {
  const now = useNow(1000);
  const current = summary.freshness === "CURRENT" && !!summary.valid_until && Date.parse(summary.valid_until) > now;
  const options = current ? summary.options?.filter(option => Date.parse(option.valid_until) > now) : undefined;
  const sharedExpiry = options?.length && options.every(option => option.valid_until === options[0].valid_until)
    ? options[0].valid_until : undefined;
  const tone = !current ? "muted" : summary.status === "READY_FOR_CONFIRMATION" ? "success"
    : summary.status === "REJECT" ? "danger" : "attention";
  return <section className="agency-assessment" id="agent-assessment" aria-label="Оценка банка">
    <div className="panel agency-bank-panel">
      <div className="assess-head">
        <div><h2>Оценка банка</h2>
          {summary.as_of && <p className="muted">Расчёт от {dateTime(summary.as_of)}</p>}
        </div>
        <Badge tone={tone}>{summary.freshness === "PENDING" ? "Банк проверяет данные компании." :
          current && summary.status ? assessmentStatusLabel[summary.status] : "Расчёт устарел."}</Badge>
      </div>
      {current && summary.status === "NEEDS_INFO" && <p>Проверьте раздел «Ответы банку».</p>}
    </div>
    {!!options?.length && <div className="panel">
      <h2>Варианты, которые рассчитал банк</h2>
      <p className="muted">Предварительные условия{sharedExpiry && <> до {dateTime(sharedExpiry)}</>}. Банк пришлёт предложение после проверки.</p>
      <div className="options">{options.map((option, index) => <article className="option" key={index}>
        <div><span className="muted">{option.product_name}</span>
          <h3 className="option-amount">{money(rub(option.amount_kopecks), true)}</h3>
          <p>{months(option.term_months)} под {rate(option.rate_bps)}</p>
        </div>
        <dl className="option-terms"><div><dt>Максимальный платёж</dt><dd>{money(rub(option.payment_kopecks), true)}</dd></div>
          {!sharedExpiry && <div><dt>Действует до</dt><dd>{dateTime(option.valid_until)}</dd></div>}
        </dl>
      </article>)}</div>
    </div>}
  </section>;
}

export function AgentApplication({ caseId, base, showProgress }: { caseId: string; base?: string; showProgress?: boolean }) {
  const path = base ?? `/agent/partner-cases/${caseId}/application`;
  const state = usePartnerRead<Schema["AgentApplicationState"]>(path, false, true);
  const action = useAction();
  const write = usePartnerWrite();
  const data = state.data;
  async function command(kind: Schema["AgentApplicationCommand"]["action"]) {
    if (!data) return;
    await write(path, { action: kind, ...(data.offer ? { offer_id: data.offer.id } : {}) }, data.version);
    await state.reload();
  }
  const summary = data && ["SUBMITTED", "UNDER_REVIEW", "NEEDS_INFO"].includes(data.status) && data.assessment_summary;
  if (summary) return <>
    {showProgress ? <CaseProgress status="LINKED" applicationStatus={data.status} /> :
      <p>Статус: {clientStatusLabel[data.status as keyof typeof clientStatusLabel] ?? "Обработка заявки"}</p>}
    <ErrorNote error={state.error ?? action.error} onRetry={state.reload} />
    <AssessmentSummary summary={summary} />
  </>;
  return <>
    {showProgress && <CaseProgress status="LINKED" applicationStatus={data?.status} />}
    <section className="panel agency-bank-panel">
      <h2>Заявка в банке</h2>
      <ErrorNote error={state.error ?? action.error} onRetry={state.reload} />
      {data && <>
        <p>Статус: {clientStatusLabel[data.status as keyof typeof clientStatusLabel] ?? "Обработка заявки"}</p>
        {data.status === "DRAFT" && <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(() => command("SUBMIT"))}>Отправить заявку в банк</button>}
        {data.status === "OFFER_AVAILABLE" && data.offer && <>
          <p>{money(data.offer.amount)} · {months(data.offer.term_months)} · {rate(data.offer.rate_bps)}</p>
          <div className="form-actions">
            <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(() => command("ACCEPT_OFFER"))}>Принять предложение</button>
            <button className="btn btn-secondary" disabled={action.busy} onClick={() => void action.run(() => command("DECLINE_OFFER"))}>Отклонить предложение</button>
          </div>
        </>}
        {data.status === "FORMALIZING" && <label className="field">Ссылка клиенту на документы<input readOnly value={window.location.origin + data.documents_url} onFocus={event => event.target.select()} /></label>}
        {data.status === "DISBURSED" && <p>Банк подтвердил выдачу денег.</p>}
      </>}
    </section>
  </>;
}
