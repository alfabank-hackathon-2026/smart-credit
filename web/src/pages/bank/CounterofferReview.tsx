import { useCallback, useEffect, useState } from "react";
import { useCounterofferCommand, useCounterofferRead } from "../../api/counteroffer";
import type { components } from "../../api/generated/partner-common";
import { bankApi, partnerOriginationApi } from "../../api/http";
import { call } from "../../api/problem";
import type { BankCase, Product } from "../../api/types";
import { CounterofferHistory, CounterofferStatus, CounterofferTerms } from "../../components/CounterofferDetails";
import { Dl, ErrorNote, Field, Loading, Select, useNow } from "../../components/ui";
import { limitCodePoints } from "../../lib/applicationValidation";
import type { OfferBasis } from "../../lib/assessmentAvailability";
import { dateTime, money, months, rate, rub } from "../../lib/format";
import { productName } from "../../lib/presentation";
import { OfferCreditTerms, offerTermsProblem, reviseTerms, toOfferTerms } from "./OfferCreditTerms";

type Schema = components["schemas"];
type BankReview = Schema["BankCounterofferReview"];

const blockLabel: Record<Schema["CounterofferBlockReason"], string> = {
  NO_ASSIGNEE: "Агент не назначен",
  MEMBERSHIP_INACTIVE: "Сотрудник агентства неактивен",
  GRANT_REVOKED: "Доступ агента отозван",
  ACCESS_CHECK_UNAVAILABLE: "Проверка доступа недоступна",
};

const nextStep: Record<BankReview["next_action"], string> = {
  WAIT_FOR_AGENT: "Дождитесь решения агента.",
  REVISE_TERMS: "Проверьте оценку и подготовьте новую версию условий.",
  RESTORE_AGENT_ACCESS: "Для согласования нужно восстановить доступ назначенного агента.",
  WAIT_FOR_ROUTING: "Ожидаем подтверждения, кому передать предложение.",
  OFFER_ISSUED: "Итоговая оферта направлена клиенту.",
};

export function BankCounteroffer({ kase, basis, assigned, reloadCase }: {
  kase: BankCase; basis: OfferBasis; assigned: boolean; reloadCase: () => Promise<void>;
}) {
  const { id, version, audit_version: auditVersion } = kase;
  const fetchReview = useCallback((signal: AbortSignal) => call(partnerOriginationApi.GET(
    "/backoffice/applications/{application_id}/counteroffer-review", { params: { path: { application_id: id } }, signal },
  )), [id]);
  const read = useCounterofferRead(fetchReview, kase.status === "AGENT_NEGOTIATION", `${version}:${auditVersion}`);
  const reloadReview = read.reload;
  const [editingVersion, setEditingVersion] = useState<number>();
  const command = useCounterofferCommand<Schema["CounterofferReplacement"], BankReview>(
    (body, header) => call(partnerOriginationApi.POST("/backoffice/applications/{application_id}/counteroffer-review/revisions", {
      params: { path: { application_id: id }, header }, body,
    })),
    () => { setEditingVersion(undefined); void reloadReview(); void reloadCase(); },
    async error => {
      if ([403, 404, 409, 410].includes(error.status)) {
        setEditingVersion(undefined);
        await Promise.all([reloadReview(), reloadCase()]);
      }
    },
  );
  const data = read.data ?? (read.error || read.missing ? undefined : kase.counteroffer_review);
  if (!data && !read.error && kase.status !== "AGENT_NEGOTIATION") return null;
  if (!data) return <section className="panel counteroffer" id="bank-counteroffer" tabIndex={-1} aria-label="Согласование с агентом">
    {read.error ? <ErrorNote error={read.error} onRetry={reloadReview} /> : read.missing
      ? <p role="status">Согласование пока недоступно. Статус обновится автоматически.</p>
      : <Loading label="Загружаем согласование…" />}
  </section>;

  const { review, next_action: action } = data;
  const { current, route } = review;
  const returnComment = review.decisions.filter(decision => decision.proposal_version === current.proposal_version &&
    decision.result === "APPLIED" && decision.action === "REQUEST_CHANGES").at(-1)?.comment;
  const canReplace = assigned && (kase.status === "AGENT_NEGOTIATION" || kase.status === "MANUAL_REVIEW") && current.status !== "APPROVED";
  const editing = canReplace && editingVersion === review.version;
  const recipient = route.recipient === "ASSIGNED_AGENT" ? <>Назначенный агент
    {route.assigned_agent_id && <small className="muted counteroffer-agent-id">{route.assigned_agent_id}</small>}
  </> : route.recipient === "BLOCKED" ? "Доставка заблокирована" : "Уточняется";

  return <section className="panel counteroffer" id="bank-counteroffer" tabIndex={-1} aria-labelledby="bank-counteroffer-title">
    <div className="counteroffer-head">
      <div><h2 id="bank-counteroffer-title">Согласование с агентом</h2>
        <p className="muted">Версия {current.proposal_version}, действует до {dateTime(current.expires_at)}</p></div>
      <CounterofferStatus status={current.status} />
    </div>
    <p role="status">{nextStep[action]}</p>
    <Dl items={[["Получатель", recipient], ["Доступ проверен", dateTime(route.checked_at)],
      ...(route.block_reason ? [["Причина блокировки", blockLabel[route.block_reason]] as [string, string]] : [])]} />
    {returnComment && <div className="note note-attention"><strong>Комментарий агента</strong><p className="counteroffer-comment">{returnComment}</p></div>}
    <CounterofferTerms revision={current} />
    <ErrorNote error={read.error} onRetry={reloadReview} />
    <ErrorNote error={command.error} onRetry={canReplace && command.attempt && !command.busy ? command.retry : undefined} />
    {command.attempt && <p role="status">{command.busy ? "Отправляем новую версию…" : "Ожидаем подтверждения отправки новой версии."}</p>}
    {editing && <RevisionForm key={editingVersion} current={current} basis={basis} disabled={!!read.error || !!command.attempt}
      onCancel={() => setEditingVersion(undefined)} onSubmit={body => void command.start(body, review.version)} />}
    {!command.attempt && canReplace && !editing && <div className="form-actions">
      {editingVersion !== undefined && <p className="field-hint">Согласование обновилось. Проверьте текущую версию перед отправкой.</p>}
      <button type="button" className="btn btn-primary" disabled={!!read.error} onClick={() => setEditingVersion(review.version)}>Подготовить новую версию</button>
    </div>}
    <CounterofferHistory review={review} />
  </section>;
}

function RevisionForm({ current, basis, disabled, onCancel, onSubmit }: {
  current: Schema["CounterofferRevision"]; basis: OfferBasis; disabled: boolean;
  onCancel: () => void; onSubmit: (body: Schema["CounterofferReplacement"]) => void;
}) {
  const now = useNow(1000);
  const [candidateId, setCandidateId] = useState("");
  const [terms, setTerms] = useState(() => reviseTerms(current.proposed_terms.credit_terms));
  const [explanation, setExplanation] = useState("");
  const [internal, setInternal] = useState("");
  const [products, setProducts] = useState<Product[]>([]);
  const [productsError, setProductsError] = useState<unknown>();
  const [validation, setValidation] = useState("");
  useEffect(() => {
    const request = new AbortController();
    call(bankApi.GET("/backoffice/products", { signal: request.signal })).then(
      ({ items }) => { if (!request.signal.aborted) setProducts(items); },
      error => { if (!request.signal.aborted) setProductsError(error); },
    );
    return () => request.abort();
  }, []);
  const candidates = basis?.candidates.filter(candidate => Date.parse(candidate.valid_until) > now) ?? [];
  const selected = candidates.find(candidate => candidate.candidate_id === candidateId);
  const product = products.find(item => item.id === selected?.product_id);

  return <form className="counteroffer-form" aria-label="Новая версия условий" onSubmit={event => {
    event.preventDefault();
    if (disabled || !selected || Date.parse(selected.valid_until) <= Date.now()) return;
    const schedule = selected.schedule;
    const problem = offerTermsProblem(terms, product, schedule.term_months);
    if (problem || !explanation.trim()) {
      setValidation(problem ?? "Добавьте пояснение для агента.");
      return;
    }
    onSubmit({
      negotiation_id: current.negotiation_id, proposal_version: current.proposal_version,
      offer: { product_id: selected.product_id, amount: rub(schedule.amount_kopecks), term_months: schedule.term_months,
        rate_bps: schedule.rate_bps, credit_terms: toOfferTerms(terms) },
      bank_explanation: explanation.trim(), ...(internal.trim() ? { internal_comment: internal.trim() } : {}),
    });
  }}>
    <h3>Новая версия условий</h3>
    <Field label="Расчётный вариант" htmlFor="counteroffer-candidate" hint={!candidates.length ? "Пересчитайте оценку, чтобы получить актуальные варианты." : undefined}>
      <Select id="counteroffer-candidate" value={selected?.candidate_id ?? ""} autoFocus required disabled={disabled || !candidates.length} onChange={event => setCandidateId(event.target.value)}>
        <option value="" disabled>Выберите вариант</option>
        {candidates.map(({ candidate_id, product_name, schedule }) => <option key={candidate_id} value={candidate_id}>
          {`${money(rub(schedule.amount_kopecks))}, ${months(schedule.term_months)}, ${rate(schedule.rate_bps)}. ${productName(product_name)}`}
        </option>)}
      </Select>
    </Field>
    <ErrorNote error={productsError} />
    {selected && product && <OfferCreditTerms idPrefix="counteroffer" draft={terms} product={product} months={selected.schedule.term_months} onChange={setTerms} />}
    <Field label="Пояснение для агента" htmlFor="counteroffer-bank-explanation">
      <textarea id="counteroffer-bank-explanation" value={explanation} required onChange={event => setExplanation(limitCodePoints(event.target.value.replaceAll("\0", ""), 2000))} />
    </Field>
    <Field label="Внутренний комментарий (необязательно)" htmlFor="counteroffer-internal">
      <textarea id="counteroffer-internal" value={internal} onChange={event => setInternal(limitCodePoints(event.target.value.replaceAll("\0", ""), 4000))} />
    </Field>
    {validation && <p className="field-error" role="alert">{validation}</p>}
    <div className="form-actions">
      <button className="btn btn-primary" disabled={disabled || !selected || !product}>Отправить новую версию агенту</button>
      <button type="button" className="btn btn-quiet" onClick={onCancel}>Отмена</button>
    </div>
  </form>;
}
