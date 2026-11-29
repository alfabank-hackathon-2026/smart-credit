import { ErrorNote, useAction, useNow } from "../../components/ui";
import { assessmentStatusLabel, clientStatusLabel } from "../../lib/labels";
import { dateTime, money, months, rate, rub } from "../../lib/format";
import { type Schema, usePartnerRead, usePartnerWrite } from "./api";
import { CaseProgress } from "./CaseProgress";
import "./bankPanels.css";

function AssessmentSummary({ summary }: { summary: Schema["AgentAssessmentSummary"] }) {
  const now = useNow(1000);
  const current = summary.freshness === "CURRENT" && !!summary.valid_until && Date.parse(summary.valid_until) > now;
  const options = current ? summary.options?.filter(option => Date.parse(option.valid_until) > now) : undefined;
  return <section id="agent-assessment" aria-label="Оценка банка">
    <h3>Оценка банка</h3>
    <p>{summary.freshness === "PENDING" ? "Банк проверяет данные компании." :
      current && summary.status ? assessmentStatusLabel[summary.status] : "Расчёт устарел."}</p>
    {summary.as_of && <small>Расчёт от {dateTime(summary.as_of)}</small>}
    {current && summary.status === "NEEDS_INFO" && <p>Проверьте раздел «Ответы банку».</p>}
    {!!options?.length && <><h4>Предварительные условия</h4>
      <ul>{options.map((option, index) => <li key={index}>
        <strong>{option.product_name}</strong> · {money(rub(option.amount_kopecks), true)} · {months(option.term_months)} под {rate(option.rate_bps)}
        <div>Максимальный платёж {money(rub(option.payment_kopecks), true)} · до {dateTime(option.valid_until)}</div>
      </li>)}</ul>
    </>}
  </section>;
}

export function AgentApplication({ caseId, base, showProgress }: { caseId: string; base?: string; showProgress?: boolean }) {
  const path = base ?? `/agent/partner-cases/${caseId}/application`;
  const state = usePartnerRead<Schema["AgentApplicationState"]>(path, false, true);
  const action = useAction();
  const write = usePartnerWrite();
  const data = state.data;
  const signingUrl = data?.status === "FORMALIZING"
    ? new URL(`/cabinet/applications/${encodeURIComponent(data.application_id)}#documents`, window.location.origin).href
    : null;
  async function command(kind: Schema["AgentApplicationCommand"]["action"]) {
    if (!data) return;
    await write(path, { action: kind, ...(data.offer ? { offer_id: data.offer.id } : {}) }, data.version);
    await state.reload();
  }
  return <>
    {showProgress && <CaseProgress status="LINKED" applicationStatus={data?.status} />}
    <section className="panel agency-bank-panel">
      <h2>Заявка в банке</h2>
      <ErrorNote error={state.error ?? action.error} onRetry={state.reload} />
      {data && <>
        <p>Статус: {clientStatusLabel[data.status as keyof typeof clientStatusLabel] ?? "Обработка заявки"}</p>
        {data.assessment_summary && ["SUBMITTED", "UNDER_REVIEW", "NEEDS_INFO"].includes(data.status) && <AssessmentSummary summary={data.assessment_summary} />}
        {data.status === "DRAFT" && <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(() => command("SUBMIT"))}>Отправить заявку в банк</button>}
        {data.status === "OFFER_AVAILABLE" && data.offer && <>
          <p>{money(data.offer.amount)} · {months(data.offer.term_months)} · {rate(data.offer.rate_bps)}</p>
          <div className="form-actions">
            <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(() => command("ACCEPT_OFFER"))}>Принять предложение</button>
            <button className="btn btn-secondary" disabled={action.busy} onClick={() => void action.run(() => command("DECLINE_OFFER"))}>Отклонить предложение</button>
          </div>
        </>}
        {signingUrl && <div className="field">
          <strong>Ссылка клиенту на документы</strong>
          <a className="client-signing-url" href={signingUrl} target="_blank" rel="noopener noreferrer">{signingUrl}</a>
          <small className="field-hint">Отправьте ссылку клиенту. Документы откроются в его кабинете.</small>
        </div>}
        {data.status === "DISBURSED" && <p>Банк подтвердил выдачу денег.</p>}
      </>}
    </section>
  </>;
}
