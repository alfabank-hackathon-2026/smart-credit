import { useCallback, useEffect, useState } from "react";
import { useCounterofferCommand, useCounterofferRead } from "../../api/counteroffer";
import { partnerOriginationApi } from "../../api/http";
import { call } from "../../api/problem";
import { CounterofferHistory, counterofferResultLabel, CounterofferStatus, CounterofferTerms } from "../../components/CounterofferDetails";
import { ErrorNote, Field, useNow } from "../../components/ui";
import { limitCodePoints } from "../../lib/applicationValidation";
import { dateTime } from "../../lib/format";
import type { Schema } from "./api";

type Decision = Schema["CounterofferDecision"];

export function AgentCounteroffer({ caseId, agentId }: { caseId: string; agentId: string }) {
  const fetchReview = useCallback((signal: AbortSignal) => call(partnerOriginationApi.GET("/agent/partner-cases/{case_id}/counteroffer-review", {
    params: { path: { case_id: caseId } }, signal,
  })), [caseId]);
  const read = useCounterofferRead(fetchReview, true);
  const [receipt, setReceipt] = useState<Decision>();
  const [expiredVersion, setExpiredVersion] = useState<number>();
  const [commentForVersion, setCommentForVersion] = useState<number>();
  const [comment, setComment] = useState("");
  const now = useNow(1000);
  const command = useCounterofferCommand<Schema["CounterofferDecisionInput"], Decision>(
    (body, header) => call(partnerOriginationApi.POST("/agent/partner-cases/{case_id}/counteroffer-review/decisions", {
      params: { path: { case_id: caseId }, header }, body,
    })),
    result => { setReceipt(result); setCommentForVersion(undefined); void read.reload(); },
    async error => {
      if (error.status === 410) setExpiredVersion(read.data?.current.proposal_version);
      if ([403, 404, 409, 410].includes(error.status)) {
        setCommentForVersion(undefined);
        await read.reload();
      }
    },
  );
  const attemptedVersion = command.attempt?.body.proposal_version;
  const observed = read.data?.current;
  const obsoleteAttempt = !command.busy && attemptedVersion !== undefined && !!observed &&
    (observed.proposal_version !== attemptedVersion || observed.status !== "PENDING_AGENT");
  const clearAttempt = command.clearAttempt;
  useEffect(() => { if (obsoleteAttempt) clearAttempt(); }, [obsoleteAttempt, clearAttempt]);

  if (read.error) return <section className="panel counteroffer" aria-label="Встречное предложение банка">
    <ErrorNote error={read.error} onRetry={read.reload} />
  </section>;
  const review = read.data;
  if (!review || review.route.recipient !== "ASSIGNED_AGENT" || review.route.assigned_agent_id !== agentId) return null;

  const current = review.current;
  const reviewVersion = review.version;
  const { proposal_version: version, negotiation_id: negotiationId } = current;
  const latest = review.decisions.filter(decision => decision.proposal_version === version).at(-1);
  const confirmation = receipt ? review.decisions.find(decision => decision.decision_id === receipt.decision_id) ?? receipt : undefined;
  const pending = (confirmation?.proposal_version === version && confirmation.result === "PENDING") || latest?.result === "PENDING";
  const stale = review.decisions.some(decision => decision.proposal_version === version && decision.result === "TERMS_STALE");
  const expired = current.status === "EXPIRED" || expiredVersion === version || Date.parse(current.expires_at) <= now;
  const canDecide = current.status === "PENDING_AGENT" && !pending && !stale && !expired;
  const unconfirmed = !!command.attempt && !obsoleteAttempt;
  const returning = commentForVersion === version;

  function decide(action: Schema["CounterofferAction"]) {
    if (!canDecide || unconfirmed || Date.parse(current.expires_at) <= Date.now() || (action === "REQUEST_CHANGES" && !comment.trim())) return;
    void command.start({ negotiation_id: negotiationId, proposal_version: version, action,
      ...(action === "REQUEST_CHANGES" ? { comment: comment.trim() } : {}) }, reviewVersion);
  }

  return <section className="panel counteroffer" aria-labelledby="agent-counteroffer-title">
    <div className="counteroffer-head">
      <div><h2 id="agent-counteroffer-title">Встречное предложение банка</h2>
        <p className="muted">Версия {version}, действует до {dateTime(current.expires_at)}</p></div>
      <CounterofferStatus status={current.status === "PENDING_AGENT" && expired ? "EXPIRED" : current.status} />
    </div>
    <CounterofferTerms revision={current} />
    <div aria-live="polite">
      {pending ? <p className="note">Банк обрабатывает решение. Статус обновится автоматически.</p>
        : current.status === "APPROVED" ? <p className="note">Банк подготовил итоговое предложение. Примите или отклоните его в заявке.</p>
        : current.status === "CHANGES_REQUESTED" ? <p className="note">Банк получил ваши замечания. Дождитесь новой версии.</p>
        : expired ? <p className="note">Срок предложения истёк. Дождитесь новых условий.</p>
        : latest && latest.result !== "APPLIED" ? <p className="note">{counterofferResultLabel[latest.result]}</p> : null}
    </div>
    {!obsoleteAttempt && <ErrorNote error={command.error} onRetry={unconfirmed && !command.busy && !expired ? command.retry : undefined} />}
    {unconfirmed && !pending && !expired && <p role="status">{command.busy ? "Отправляем решение…" : "Ожидаем подтверждения отправки решения."}</p>}
    {canDecide && !unconfirmed && (returning ? <form className="counteroffer-form" onSubmit={event => { event.preventDefault(); decide("REQUEST_CHANGES"); }}>
      <Field label="Что изменить в условиях" htmlFor="counteroffer-agent-comment" hint="Укажите пожелания по кредиту. Не включайте личные данные.">
        <textarea id="counteroffer-agent-comment" autoFocus required value={comment} onChange={event => setComment(limitCodePoints(event.target.value.replaceAll("\0", ""), 1000))} />
      </Field>
      <div className="form-actions">
        <button className="btn btn-primary" disabled={!comment.trim()}>Отправить на доработку</button>
        <button type="button" className="btn btn-quiet" onClick={() => setCommentForVersion(undefined)}>Отмена</button>
      </div>
    </form> : <div className="form-actions">
      <button type="button" className="btn btn-primary" onClick={() => decide("APPROVE")}>Согласовать условия</button>
      <button type="button" className="btn btn-quiet" onClick={() => decide("DECLINE")}>Отклонить контрпредложение</button>
      <button type="button" className="btn btn-secondary" onClick={() => { setComment(""); setCommentForVersion(version); }}>Вернуть на доработку</button>
    </div>)}
    <CounterofferHistory review={review} />
  </section>;
}
