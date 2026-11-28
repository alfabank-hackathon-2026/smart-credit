import { useState } from "react";
import { creditApi } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { BankCase } from "../../api/types";
import { ErrorNote, Field, useAction } from "../../components/ui";
import { BANK_PUBLIC_REASON_MAX, limitCodePoints } from "../../lib/applicationValidation";
import { etag as versionTag, uuid } from "../../lib/util";
import { SecuritiesView } from "../client/CreditTerms";
import { Link } from "react-router-dom";

type Decision = { approve: boolean; reason: string; key: string; version: string };
type DecisionFormProps = {
  id: string;
  label: string;
  version: string;
  approveDisabled?: boolean;
  decide: (attempt: Decision) => Promise<unknown>;
  reload: () => Promise<void>;
};

function DecisionForm({ id, label, version, approveDisabled, decide, reload }: DecisionFormProps) {
  const [rejecting, setRejecting] = useState(false);
  const [reason, setReason] = useState("");
  const [pending, setPending] = useState<Decision | null>(null);
  const [accepted, setAccepted] = useState(false);
  const action = useAction();

  async function submit(approve: boolean) {
    if (accepted || (!approve && !reason.trim()) || (!pending && approve && approveDisabled)) return;
    await action.run(async () => {
      const attempt = pending ?? { approve, reason: approve ? "" : reason.trim(), version, key: uuid() };
      setPending(attempt);
      try {
        await decide(attempt);
        setAccepted(true);
      } catch (e) {
        if (e instanceof ApiError && [400, 403, 404, 409, 422].includes(e.status)) {
          setPending(null);
          if ([403, 404, 409].includes(e.status)) await reload();
        }
        throw e;
      }
      setPending(null);
      await reload();
    });
  }

  if (accepted) return <p role="status">Банк обработал запрос.</p>;
  const locked = action.busy || !!pending;
  return <div>
    {rejecting && <Field label="Причина для клиента" htmlFor={id} hint={`До ${BANK_PUBLIC_REASON_MAX} символов`}>
      <textarea id={id} value={reason} disabled={locked} onChange={e => setReason(limitCodePoints(e.target.value, BANK_PUBLIC_REASON_MAX))} />
    </Field>}
    <div className="form-actions">
      {pending ? <button className="btn btn-secondary" disabled={action.busy} onClick={() => void submit(pending.approve)}>{action.busy ? "Отправляем…" : "Повторить решение"}</button> : rejecting ?
        <>
          <button className="btn btn-primary" disabled={!reason.trim()} onClick={() => void submit(false)}>Подтвердить отказ</button>
          <button className="btn btn-secondary" onClick={() => setRejecting(false)}>Отмена</button>
        </> : <>
          <button className="btn btn-primary" disabled={approveDisabled} onClick={() => void submit(true)}>{label}</button>
          <button className="btn btn-secondary" onClick={() => setRejecting(true)}>Отклонить</button>
        </>}
    </div>
    <ErrorNote error={action.error} />
  </div>;
}

export function BankLoanDecision({ kind, loanId, requestId, etag, reload, approveDisabled, approveLabel }: {
  kind: "REPAYMENT" | "TRANCHE"; loanId: string; requestId: string; etag: string; reload: () => Promise<void>; approveDisabled?: boolean; approveLabel?: string;
}) {
  return <DecisionForm id={`decision-${requestId}`} version={etag} reload={reload} approveDisabled={approveDisabled}
    label={approveLabel ?? (kind === "REPAYMENT" ? "Подтвердить платёж" : "Выдать транш")} decide={attempt => {
      const params = { path: { loan_id: loanId, request_id: requestId }, header: { "If-Match": attempt.version, "Idempotency-Key": attempt.key } };
      const reason = attempt.approve ? undefined : attempt.reason;
      return kind === "REPAYMENT"
        ? call(creditApi.POST("/backoffice/loans/{loan_id}/repayments/{request_id}/decision", { params, body: { outcome: attempt.approve ? "CONFIRM" : "REJECT", public_reason: reason } }))
        : call(creditApi.POST("/backoffice/loans/{loan_id}/tranche-requests/{request_id}/decision", { params, body: { outcome: attempt.approve ? "APPROVE" : "REJECT", public_reason: reason } }));
    }} />;
}

export function BankCaseServicing({ kase, reload }: { kase: BankCase; reload: () => Promise<void> }) {
  if (!kase.loan_id && !kase.securities?.length) return null;
  const line = kase.offer?.credit_terms?.financing_mode === "NON_REVOLVING_LINE";
  return <section className="panel">
    <h2>{kase.securities?.length ? "Обеспечение кредита" : "Обслуживание кредита"}</h2>
    {kase.loan_id && <Link className="btn btn-secondary" to={`/bank/loans/${kase.loan_id}${line ? "#tranches" : ""}`}>{line ? "Перейти к траншам" : "Открыть кредит"}</Link>}
    {kase.securities?.map(item => {
      const requiredDoc = item.kind === "COLLATERAL" ? "COLLATERAL_DOCUMENT" : "GUARANTEE_AGREEMENT";
      const linkedDocs = item.document_ids.map(id => kase.documents.find(doc => doc.id === id));
      const complete = linkedDocs.every(doc => doc !== undefined);
      const canVerify = complete && linkedDocs.some(doc => doc?.document_type === requiredDoc);
      return <div key={item.id}>
        <SecuritiesView securities={[item]} />
        {item.status === "PENDING" && <>
          {!complete ? <p>Некоторые прикреплённые документы отсутствуют в деле. Обновите карточку перед проверкой.</p>
            : !canVerify && <p>Для подтверждения нужен {item.kind === "COLLATERAL" ? "документ о залоге" : "договор поручительства"}.</p>}
          <DecisionForm id={`security-${item.id}`} version={versionTag(kase.version)} label="Подтвердить обеспечение" approveDisabled={!canVerify} reload={reload} decide={attempt =>
            call(creditApi.POST("/backoffice/applications/{application_id}/securities/{security_id}/review", {
              params: { path: { application_id: kase.id, security_id: item.id }, header: { "If-Match": attempt.version, "Idempotency-Key": attempt.key } },
              body: { status: attempt.approve ? "VERIFIED" : "REJECTED", public_reason: attempt.approve ? undefined : attempt.reason },
            }))} />
        </>}
      </div>;
    })}
  </section>;
}
