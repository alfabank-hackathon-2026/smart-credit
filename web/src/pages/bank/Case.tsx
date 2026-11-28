import { useCallback, useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type MouseEvent, type PointerEvent } from "react";
import { Link, useParams } from "react-router-dom";
import { bankApi, getSessionEpoch, isMock } from "../../api/http";
import { ApiError, assertPage, call } from "../../api/problem";
import type { AnalystDecisionRequest, BankCase, Candidate, CaseSummary, DocumentType, InfoField, Product } from "../../api/types";
import type { DocumentRequestDraft } from "../../assistant/documentReviewRequest";
import { CreditRecommendation } from "./CreditRecommendation";
import { ClientCommunication } from "./ClientCommunication";
import { MoneyInput, BoundedInput, TERM_INPUT_LIMIT } from "../../components/inputs";
import { HelpPanel, analystModes } from "../../components/HelpPanel";
import { FormGuidance, FormGuidanceScope, openFormStep } from "../../assistant/formGuidance";
import { BankAssessmentPanel, type OfferBasis } from "./AssessmentPanel";
import { BankPipeline } from "../../components/Pipeline";
import { Select, Badge, Choices, Dl, ErrorNote, Field, Loading, useAction, useTitle } from "../../components/ui";
import { BANK_DECISION_COMMENT_MAX, BANK_PUBLIC_REASON_MAX, INFO_REQUEST_MESSAGE_MAX, limitCodePoints } from "../../lib/applicationValidation";
import { date, dateTime, money, months, rate, rub } from "../../lib/format";
import {
  actorLabel,
  auditActionLabel,
  bankStatusLabel,
  bankStatusTone,
  clientStatusLabel,
  clientStatusTone,
  companyStatusLabel,
  documentLabel,
  infoFieldLabel,
  recommendationLabel,
  ruleLabel, financialBasisLabel, legalFormLabel, taxRegimeLabel, vatStatusLabel,
} from "../../lib/labels";
import { etag, isUuid, uuid, useIntent, usePolling } from "../../lib/util";
import { initialTerms, OfferCreditTerms, offerTermsProblem, toOfferTerms } from "./OfferCreditTerms";
import { useSession } from "../../auth/session";
import { ScorePanel } from "./Score";
import { productName, systemMessage } from "../../lib/presentation";
import { BankCaseServicing } from "./LoanDecision";
import { useBankPages } from "./useBankPages";
import { BankCollection } from "../partner/BankCollection";
import { CaseRequest } from "./CaseRequest";
import { clientCommunication } from "../../lib/clientCommunication";
import "./bank.css";

const automatic = new Set(["SUBMITTED", "VALIDATION", "ENRICHMENT", "SCORING", "DECISION", "OFFER_ACCEPTED", "SIGNING"]);
const settled = new Set(["DISBURSED", "REJECTED", "CANCELLED", "EXPIRED"]);

export function IntakePage() {
  const { id } = useParams();
  useTitle("Папка до подачи заявки");
  return <div className="case-workspace"><Link to="/bank" className="back">Очередь</Link><h1>Папка до подачи заявки</h1>
    {id && <BankCollection id={id} early />}</div>;
}

export function CasePage() {
  const { id = "" } = useParams();
  const { user } = useSession();
  return <FormGuidanceScope key={JSON.stringify([id,getSessionEpoch(),user?.id,user?.role])}><CaseWorkspace id={id} /></FormGuidanceScope>;
}

function CaseWorkspace({ id }: { id: string }) {
  const { user } = useSession();
  const [kase, setCase] = useState<BankCase | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [prefill, setPrefill] = useState<Prefill | null>(null);
  const [basis, setBasis] = useState<OfferBasis>(null);
  const [documentDraft, setDocumentDraft] = useState<DocumentRequestDraft | null>(null);

  const apply = useCallback((next: BankCase) => {
    setDocumentDraft(draft => draft && draft.version < next.version ? null : draft);
    // A slow poll answer must not roll back a newer case, e.g. the one a decision just returned.
    setCase((prev) => prev && (prev.version > next.version || (prev.version === next.version && prev.audit_version > next.audit_version)) ? prev : next);
  }, []);

  const load = useCallback(async () => {
    try {
      const next = await call(bankApi.GET("/backoffice/applications/{application_id}", { params: { path: { application_id: id } } }));
      apply(next);
      setError(null);
    } catch (e) {
      if (e instanceof ApiError && [401, 403, 404].includes(e.status)) setCase(null);
      setError(e);
    }
  }, [apply, id]);

  useEffect(() => {
    void load();
  }, [load]);
  usePolling(load, 4000, !!kase && !settled.has(kase.status));
  useTitle(kase ? kase.company.name : "Дело");

  if (error && !kase) return <ErrorNote error={error} onRetry={load} />;
  if (!kase) return <Loading />;
  const communication = clientCommunication(kase);

  const lineOpened = !!kase.loan_id && kase.offer?.credit_terms?.financing_mode === "NON_REVOLVING_LINE";
  return (
    <div className="case-workspace">
      <Link to="/bank" className="back">Очередь</Link>
      <section className="case-head">
        <div>
          <h1>{kase.company.name}</h1>
          <p className="muted">
            ИНН {kase.company.inn} · Получено {dateTime(kase.created_at)}
          </p>
        </div>
        <span aria-live="polite">
          <Badge tone={bankStatusTone[kase.status]}>{lineOpened ? "Линия открыта" : bankStatusLabel[kase.status]}</Badge>
        </span>
      </section>
      <BankPipeline status={kase.status} lineOpened={lineOpened} />
      <ErrorNote error={error} />

      <div className="case-grid">
        <CaseRequest key={kase.id} kase={kase} />

        <aside className="case-side">
          <section className="panel side-panel" aria-labelledby="case-client-status">
            <h2 id="case-client-status">Статус у клиента</h2>
            <p aria-live="polite">
              <Badge tone={clientStatusTone[communication.status]}>{clientStatusLabel[communication.status]}</Badge>
            </p>
          </section>
          <Actions key={kase.version} documentDraft={documentDraft?.version === kase.version ? documentDraft : null} kase={kase} onUpdated={apply} reload={load} prefill={prefill} basis={basis} />
        </aside>

        <div className="case-main">
          <BankAssessmentPanel kase={kase} onUse={(c) => setPrefill({ candidate: c, nonce: Date.now() })} onChanged={() => void load()} onBasis={setBasis} />

          {!isMock && <BankCaseServicing kase={kase} reload={load} />}
          {!isMock && ((user && kase.assignee_id === user.id) || kase.status === "NEEDS_INFO") && (
            <CreditRecommendation
              key={kase.id + ":" + kase.version}
              kase={kase}
              basis={basis}
              onCandidate={(candidate) => setPrefill({ candidate, nonce: Date.now() })}
            />
          )}
          <section className="panel" id="bank-risk">
            <h2>Оценка риска</h2>
            <ScorePanel score={kase.score} />
            {(kase.recommendation || (kase.triggered_rules && kase.triggered_rules.length > 0)) && (
              <div className="rules">
                {kase.recommendation && (
                  <p>
                    Результат проверки: <strong>{recommendationLabel[kase.recommendation]}</strong>
                  </p>
                )}
                {kase.triggered_rules && kase.triggered_rules.length > 0 && (
                  <p>
                    Что повлияло:{" "}
                    {kase.triggered_rules.map((r) => (
                      <span key={r} className="rule">
                        {ruleLabel[r] ?? "Требуется дополнительная проверка"}
                      </span>
                    ))}
                  </p>
                )}
              </div>
            )}
          </section>

          <section className="panel two-col">
            <div>
              <h2>Проверки</h2>
              {kase.checks ? (
                <>
                  {kase.checks.bureau_error && <p className="note note-danger">Не удалось получить данные БКИ.</p>}
                  <Dl
                    items={[
                      ["Статус компании (ЕГРЮЛ)", <StatusValue key="s" value={kase.checks.company_status} />],
                      ["Дата регистрации", date(kase.checks.registered_at)],
                      ["ОКВЭД", kase.checks.okved ?? "—"],
                      ["Долг по БКИ", money(kase.checks.total_debt)],
                      ["Просрочек за 12 мес.", String(kase.checks.overdue_count_12m)],
                      ["Макс. просрочка", `${kase.checks.max_overdue_days} дн.`],
                    ]}
                  />
                </>
              ) : (
                <p className="muted">Внешние проверки ещё не выполнены.</p>
              )}
            </div>
            <div id="case-company" tabIndex={-1}>
              <h2>Анкета клиента</h2>
              <Dl
                items={[
                  ["ОКВЭД", kase.company.okved],
                  ["Зарегистрирована", date(kase.company.registered_at)],
                  ["Выручка 12 мес.", money(kase.company.revenue_12m)],
                  ["Прибыль 12 мес.", money(kase.company.profit_12m)],
                  ["Заявленные обязательства", money(kase.company.obligations)],
                  ...(kase.company.legal_form ? [["Форма бизнеса", legalFormLabel[kase.company.legal_form]] as [string, string]] : []),
                  ...(kase.company.financial_period ? [["Отчётный период", `${date(kase.company.financial_period.from)} — ${date(kase.company.financial_period.to)}` ] as [string, string]] : []),
                  ...(kase.company.financial_basis ? [["Основание финансовых данных", financialBasisLabel[kase.company.financial_basis]] as [string, string]] : []),
                  ...(kase.company.obligations_as_of ? [["Обязательства на дату", date(kase.company.obligations_as_of)] as [string, string]] : []),
                ]}
              />
              {!!kase.company.tax_periods?.length && <details><summary>История налоговых режимов</summary>
                <ul>{kase.company.tax_periods.map((period, i) => <li key={i}>
                  {date(period.from)} — {period.to ? date(period.to) : "по настоящее время"} · {period.regimes.map(r => taxRegimeLabel[r]).join(", ")} · {vatStatusLabel[period.vat_status]}
                </li>)}</ul>
              </details>}
            </div>
          </section>

          <ClientCommunication kase={kase} content={communication} />

          <Audit id={kase.id} refreshKey={kase.audit_version} />
        </div>
      </div>
      <CaseAssistant kase={kase} onAccessLost={() => { setDocumentDraft(null); setCase(null); void load(); }} onDraft={setDocumentDraft} />
    </div>
  );
}

function StatusValue({ value }: { value: string }) {
  const bad = value === "LIQUIDATING" || value === "LIQUIDATED";
  return <span className={bad ? "text-danger" : undefined}>{companyStatusLabel[value] ?? "Требует проверки"}</span>;
}

function isHelpBackdrop(event: MouseEvent<HTMLDialogElement>) {
  if (event.target !== event.currentTarget) return false;
  const { left, right, top, bottom } = event.currentTarget.getBoundingClientRect();
  return event.clientX < left || event.clientX >= right || event.clientY < top || event.clientY >= bottom;
}

function CaseAssistant({ kase, onDraft, onAccessLost }: { onAccessLost: () => void; kase: BankCase; onDraft: (draft: DocumentRequestDraft) => void }) {
  const { id, version } = kase;
  const dialog = useRef<HTMLDialogElement>(null);
  const [open, setOpen] = useState(false);
  const [size, setSize] = useState<{ width: number; height: number }>();
  const drag = useRef<{ pointerId: number; x: number; y: number; width: number; height: number } | null>(null);
  const pressedBackdrop = useRef(false);
  const close = () => dialog.current?.close();

  function startResize(event: PointerEvent<HTMLButtonElement>) {
    if (!event.isPrimary || event.button !== 0 || !dialog.current) return;
    const { width, height } = dialog.current.getBoundingClientRect();
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, width, height };
  }

  function resize(event: PointerEvent<HTMLButtonElement>) {
    if (drag.current?.pointerId !== event.pointerId) return;
    const { x, y, width, height } = drag.current;
    setSize({
      width: Math.max(0, width + x - event.clientX),
      height: Math.max(0, height + y - event.clientY),
    });
  }

  function resizeWithKeyboard(event: KeyboardEvent<HTMLButtonElement>) {
    if (!dialog.current) return;
    const { width, height } = dialog.current.getBoundingClientRect();
    const step = 24;
    switch (event.key) {
      case "ArrowLeft": setSize({ width: width + step, height }); break;
      case "ArrowRight": setSize({ width: Math.max(0, width - step), height }); break;
      case "ArrowUp": setSize({ width, height: height + step }); break;
      case "ArrowDown": setSize({ width, height: Math.max(0, height - step) }); break;
      default: return;
    }
    event.preventDefault();
  }

  return (
    <>
      <button type="button" className="btn btn-secondary case-help-trigger" aria-haspopup="dialog" aria-controls="case-help"
        onClick={event => {
          event.currentTarget.focus({ preventScroll: true });
          dialog.current?.showModal();
          setOpen(true);
        }}>
        Помощник
      </button>
      <dialog ref={dialog} id="case-help" className="case-help-dialog" aria-label="Помощник" data-resized={size ? "" : undefined}
        style={size ? { "--case-help-width": `${size.width}px`, "--case-help-height": `${size.height}px` } as CSSProperties : undefined}
        onPointerDown={event => { pressedBackdrop.current = event.isPrimary && event.button === 0 && isHelpBackdrop(event); }}
        onClick={event => {
          if (pressedBackdrop.current && isHelpBackdrop(event)) close();
          pressedBackdrop.current = false;
        }}
        onClose={() => { drag.current = null; pressedBackdrop.current = false; setOpen(false); }}>
        <div className="case-help-content">
          {isMock ? (
            <div className="case-help-demo">
              <div className="case-help-header">
                <h2>Помощник</h2>
                <button type="button" className="btn btn-quiet case-help-close" aria-label="Закрыть" onClick={close}>×</button>
              </div>
              <AssistantSummary key={version} id={id} />
            </div>
          ) : (
            <HelpPanel applicationId={id} onAccessLost={onAccessLost} record={kase} onDocumentDraft={draft => { close(); onDraft(draft); }} audience="analyst" modes={analystModes} dialog={{ open, onClose: close }} />
          )}
        </div>
        <button type="button" className="case-help-resize" aria-label="Изменить размер окна" aria-describedby="case-help-resize-hint"
          title="Изменить размер окна" onPointerDown={startResize} onPointerMove={resize}
          onLostPointerCapture={event => { if (drag.current?.pointerId === event.pointerId) drag.current = null; }}
          onKeyDown={resizeWithKeyboard} />
        <span id="case-help-resize-hint" className="visually-hidden">
          Стрелки влево и вправо меняют ширину, вверх и вниз — высоту.
        </span>
      </dialog>
    </>
  );
}

function AssistantSummary({ id }: { id: string }) {
  const [summary, setSummary] = useState<CaseSummary | null>(null);
  const act = useAction();
  async function generate() {
    const result = await act.run(() => call(bankApi.POST("/backoffice/applications/{application_id}/summary", { params: { path: { application_id: id } } })));
    if (result) setSummary(result);
  }
  return (
    <section className="panel assistant">
      <div className="assistant-head">
        <h2>Резюме дела</h2>
        <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy} onClick={() => void generate()}>
          {act.busy ? "Готовим…" : summary ? "Обновить" : "Сформировать"}
        </button>
      </div>
      {!summary && !act.busy && <p className="muted">Краткий обзор заявки, результатов проверок и условий кредита.</p>}
      <ErrorNote error={act.error} />
      {summary && (
        <>
          <p className="assistant-text">{systemMessage(summary.text)}</p>
          <p className="assistant-source">{summary.source === "assistant" ? "Подготовлено помощником" : "Подготовлено по шаблону банка"}</p>
        </>
      )}
    </section>
  );
}

function Audit({ id, refreshKey }: { id: string; refreshKey: number }) {
  const page = useCallback(
    (after?: string) =>
      call(bankApi.GET("/backoffice/applications/{application_id}/audit", { params: { path: { application_id: id }, query: { limit: 100, ...(after ? { cursor: after } : {}) } } })).then(assertPage),
    [id],
  );

  const { items, cursor, error, load, more, pager } = useBankPages(page, 0, refreshKey);

  return (
    <section className="panel" id="timeline" tabIndex={-1} aria-labelledby="timeline-title">
      <h2 id="timeline-title">История дела</h2>
      <ErrorNote error={error} onRetry={load} />
      {!items && !error && <Loading label="Загружаем историю…" />}
      {items && items.length === 0 && <p className="muted">Записей пока нет.</p>}
      {items && (
        <ol className="audit">
          {items.map((e) => (
            <li key={e.id}>
              <time dateTime={e.occurred_at}>{dateTime(e.occurred_at)}</time>
              <div>
                <strong>
                  {e.from_status && e.to_status
                    ? `${bankStatusLabel[e.from_status]} → ${bankStatusLabel[e.to_status]}`
                    : (auditActionLabel[e.action] ?? (e.to_status ? bankStatusLabel[e.to_status] : e.action === "SECURITY_REVIEWED" ? "Проверено обеспечение" : "Событие по заявке"))}
                </strong>
                <p>{e.actor_type === "ANALYST" ? e.reason : systemMessage(e.reason)}</p>
                {e.agent_participation === "CONFIRMED_PACKAGE" && (
                  <p>{e.action === "INFO_PROVIDED" ? "Клиент подтвердил отправку пакета агента для этого ответа." : "Клиент подтвердил подачу заявки с пакетом агента."}</p>
                )}
                {e.agent_participation === "ACTIVE_GRANT" && <p>В момент {e.action === "INFO_PROVIDED" ? "ответа" : "подачи"} действовало сопровождение агента.</p>}
                <small>
                  {actorLabel[e.actor_type]}
                </small>
              </div>
            </li>
          ))}
        </ol>
      )}
      <ErrorNote error={pager.error} onRetry={more} />
      {cursor && (
        <button type="button" className="btn btn-quiet btn-sm" disabled={pager.busy} onClick={more}>
          {pager.busy ? "Загружаем…" : "Показать ещё"}
        </button>
      )}
    </section>
  );
}

type Prefill = { candidate: Candidate; nonce: number };

type FormProps = { documentDraft: DocumentRequestDraft | null; kase: BankCase; onUpdated: (c: BankCase) => void; reload: () => Promise<void>; prefill: Prefill | null; basis: OfferBasis };

function Actions({ documentDraft, kase, onUpdated, reload, prefill, basis }: FormProps) {
  const take = useAction();
  const takeIntent = useIntent();
  const canTake = kase.allowed_actions.includes("TAKE");
  const canDecide = kase.allowed_actions.includes("DECIDE");

  async function takeCase() {
    const next = await take.run(() =>
      takeIntent.send((key) =>
        call(
          bankApi.POST("/backoffice/applications/{application_id}/take", {
            params: { path: { application_id: kase.id }, header: { "Idempotency-Key": key, "If-Match": etag(kase.version) } },
          }),
        ),
      ),
    );
    if (next) onUpdated(next);
    else void reload();
  }

  if (canDecide) return <DecisionForm documentDraft={documentDraft} kase={kase} onUpdated={onUpdated} reload={reload} prefill={prefill} basis={basis} />;
  return (
    <div className="panel side-panel">
      <h2>Действия</h2>
      {canTake ? (
        <>
          {take.busy && <FormGuidance steps={[{ text: "Дождитесь подтверждения назначения дела." }]} />}
          <p>Дело ждёт ручного решения. Возьмите его, чтобы другой аналитик не начал работу параллельно.</p>
          <ErrorNote error={take.error} />
          <button type="button" id="help-target-take" className="btn btn-primary btn-block" disabled={take.busy} onClick={() => void takeCase()}>
            {take.busy ? "Назначаем…" : "Взять в работу"}
          </button>
        </>
      ) : kase.status === "MANUAL_REVIEW" ? (
        <p className="muted">{kase.assignee_id ? "Дело в работе у другого аналитика." : "Для этого дела вам доступен только просмотр."}</p>
      ) : automatic.has(kase.status) ? (
        <p className="pending">
          <span className="spinner" aria-hidden />
          Банк проверяет заявку.
        </p>
      ) : (
        <p className="muted">Ручных действий на этом этапе нет.</p>
      )}
    </div>
  );
}

type Outcome = AnalystDecisionRequest["outcome"];

const outcomes: { value: Outcome; label: string; hint: string }[] = [
  { value: "APPROVE", label: "Одобрить", hint: "Предложить запрошенные условия" },
  { value: "COUNTER", label: "Другие условия", hint: "Изменить сумму, срок или продукт" },
  { value: "REQUEST_INFO", label: "Запросить данные", hint: "Клиент дополнит заявку" },
  { value: "REJECT", label: "Отказать", hint: "Объяснить причину клиенту" },
];

const infoFields = Object.keys(infoFieldLabel) as InfoField[];
const documentTypes = Object.keys(documentLabel) as DocumentType[];

function limitDecisionText(value: string, max: number): string {
  return limitCodePoints(value.replaceAll("\0", ""), max);
}

function parsePercent(text: string): number | null {
  const m = /^(\d{1,3})(?:[.,](\d{1,2}))?$/.exec(text.trim());
  return m ? Number(m[1]) * 100 + Number((m[2] ?? "").padEnd(2, "0")) : null;
}

function DecisionForm({ documentDraft, kase, onUpdated, reload, prefill, basis }: FormProps) {
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const [appliedDocumentDraft, setAppliedDocumentDraft] = useState<DocumentRequestDraft | null>(null);
  const [products, setProducts] = useState<Product[] | null>(null);
  const [requirementIds, setRequirementIds] = useState<string[]>([]);
  const plan = kase.requirements_plan;
  const requestable = (item: (NonNullable<BankCase["requirements_plan"]>)["items"][number]) => item.kind !== "DOCUMENT" || item.status === "MISSING" || item.document_ids.length > 0;
  const selectedRequirements = plan?.items.filter((item) => requestable(item) && requirementIds.includes(item.id)).map((item) => item.id);
  const [terms, setTerms] = useState(() => initialTerms(kase));
  const [productsError, setProductsError] = useState<unknown>(null);
  const [productId, setProductId] = useState(kase.product_id);
  const [otherProduct, setOtherProduct] = useState("");
  const [amount, setAmount] = useState<number | null>(kase.application.amount.amount_kopecks);
  const [term, setTerm] = useState(String(kase.application.term_months));
  const [ratePct, setRatePct] = useState("");
  const [message, setMessage] = useState("");
  const [fields, setFields] = useState<InfoField[]>([]);
  const [docs, setDocs] = useState<DocumentType[]>([]);
  const [publicReason, setPublicReason] = useState("");
  const [comment, setComment] = useState("");
  const [shown, setShown] = useState(false);
  const [candidateId, setCandidateId] = useState<string | null>(null);
  const act = useAction();
  type DecisionAttempt = { body: AnalystDecisionRequest; version: number; key: string };
  const [attempt, setAttempt] = useState<DecisionAttempt | null>(null);

  const loadProducts = useCallback(async () => {
    try {
      const { items } = await call(bankApi.GET("/backoffice/products"));
      setProducts(items);
      setProductsError(null);
    } catch (e) { setProductsError(e); }
  }, []);
  useEffect(() => { void loadProducts(); }, [loadProducts]);

  function applyCandidate(c: Candidate) {
    const s = c.schedule;
    const same = c.product_id === kase.product_id && s.amount_kopecks === kase.application.amount.amount_kopecks && s.term_months === kase.application.term_months;
    setCandidateId(c.candidate_id);
    setOutcome(same ? "APPROVE" : "COUNTER");
    setProductId(c.product_id);
    setAmount(s.amount_kopecks);
    setTerm(String(s.term_months));
    setRatePct((s.rate_bps / 100).toLocaleString("ru-RU", { maximumFractionDigits: 2 }));
    setPublicReason((r) => r || (same ? "Банк одобрил заявку на запрошенных условиях." : "Банк рассчитал условия, которые бизнес сможет обслуживать по своему денежному потоку."));
    setComment((cm) => cm || `Подтверждён вариант на ${money(rub(s.amount_kopecks), true)}.`);
  }

  useEffect(() => {
    if (prefill && basis?.candidates.some((c) => c.candidate_id === prefill.candidate.candidate_id && Date.parse(c.valid_until) > Date.now())) {
      applyCandidate(prefill.candidate);
      const behavior = window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth";
      document.getElementById("bank-decision")?.scrollIntoView({ behavior, block: "start" });
    }
  }, [prefill?.nonce]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!documentDraft || documentDraft.applicationId !== kase.id || documentDraft.version !== kase.version) return;
    setOutcome("REQUEST_INFO");
    setMessage(previous => previous.includes(documentDraft.message) ? previous : [previous, documentDraft.message].filter(Boolean).join("\n"));
    setRequirementIds(previous => [...new Set([...previous, ...documentDraft.requirementIds])]);
    setDocs(previous => [...new Set([...previous, ...documentTypes.filter(type => documentDraft.documentTypes.includes(type))])]);
    setAppliedDocumentDraft(documentDraft);
  }, [documentDraft, kase.id, kase.version]);
  useEffect(() => {
    if (appliedDocumentDraft) openFormStep("d-msg");
  }, [appliedDocumentDraft]);

  const calculatedOffer = !!basis || !isMock;
  const candidates = basis?.candidates ?? [];
  const picked = candidates.find((c) => c.candidate_id === candidateId) ?? null;
  const missingTaxHistory = kase.triggered_rules?.includes("TAX_HISTORY_INCOMPLETE");
  const noCandidateMessage = !basis || basis.freshness === "PENDING"
    ? "Дождитесь завершения расчёта."
    : basis?.freshness === "STALE"
      ? "Оценка устарела. Пересчитайте её, чтобы получить актуальные варианты."
      : missingTaxHistory
        ? "Запросите у клиента сведения о налоговом режиме за пропущенный период."
        : basis?.freshness === "NOT_RUN" || basis?.status === "MANUAL_REVIEW" || basis?.status === "NEEDS_INFO"
          ? "Варианты для одобрения недоступны. Проверьте причины в оценке и при необходимости запросите данные."
          : "Расчёт не нашёл подходящих условий. Проверьте долги, денежный поток и ограничения клиента.";

  const withOffer = outcome === "APPROVE" || outcome === "COUNTER";
  const needsReason = outcome === "REJECT" || outcome === "COUNTER";
  const selectedProduct = !products || products.some((product) => product.id === productId) ? productId : "";
  const finalProduct = picked?.product_id ?? (selectedProduct === "other" ? otherProduct.trim() : selectedProduct);
  const rateBps = parsePercent(ratePct);
  const termN = Number(term);

  const problems: { field: string; message: string }[] = [];
  if (!outcome) problems.push({ field: "d-outcome", message: "Выберите решение." });
  if (withOffer && calculatedOffer) {
    if (!candidates.length) problems.push({ field: "d-candidate", message: noCandidateMessage });
    else if (!picked || Date.parse(picked.valid_until) <= Date.now()) problems.push({ field: "d-candidate", message: "Выберите расчётный вариант." });
  } else if (withOffer) {
    if (!isUuid(finalProduct)) problems.push({ field: selectedProduct === "other" ? "d-other" : "d-product", message: "Выберите продукт для предложения." });
    if (amount === null || amount <= 0) problems.push({ field: "d-amount", message: "Укажите сумму предложения." });
    if (!/^\d+$/.test(term) || termN < 1 || termN > 60) problems.push({ field: "d-term", message: "Укажите срок от 1 до 60 месяцев." });
    if (rateBps === null) problems.push({ field: "d-rate", message: "Укажите ставку, например 19 или 18,5." });
  }
  const offerProduct = products?.find(p => p.id === finalProduct);
  if (withOffer && !isMock) {
    const problem = offerTermsProblem(terms, offerProduct, termN);
    if (problem) problems.push({ field: "d-credit-terms", message: problem });
  }
  if (outcome === "REQUEST_INFO") {
    if (!message.trim()) problems.push({ field: "d-msg", message: "Напишите клиенту, что нужно уточнить." });
    else if ([...message].length > INFO_REQUEST_MESSAGE_MAX) problems.push({ field: "d-msg", message: `Сократите сообщение до ${INFO_REQUEST_MESSAGE_MAX} символов.` });
    if (selectedRequirements ? !selectedRequirements.length : !fields.length && !docs.length) {
      problems.push({ field: "d-requirements", message: "Отметьте хотя бы одно поле или документ." });
    }
  }
  if (needsReason && !publicReason.trim()) problems.push({ field: "d-public", message: "Для клиента нужна понятная причина решения." });
  if (!comment.trim()) problems.push({ field: "d-comment", message: "Добавьте внутренний комментарий." });
  const fieldError = (field: string) => shown ? problems.find((problem) => problem.field === field)?.message : undefined;

  async function submit(form: HTMLFormElement) {
    if (act.busy) return;
    setShown(true);
    const first = problems[0];
    if (first) {
      requestAnimationFrame(() => {
        const field = form.querySelector<HTMLElement>(`#${first.field}`);
        (field?.querySelector<HTMLElement>("input:enabled") ?? field)?.focus();
      });
      return;
    }
    if (!outcome) return;
    const body: AnalystDecisionRequest = {
      outcome,
      comment: comment.trim(),
      ...(outcome !== "REQUEST_INFO" && publicReason.trim() ? { public_reason: publicReason.trim() } : {}),
      ...(withOffer ? { offer: {
        product_id: finalProduct,
        amount: rub(picked?.schedule.amount_kopecks ?? amount!),
        term_months: picked?.schedule.term_months ?? termN,
        rate_bps: picked?.schedule.rate_bps ?? rateBps!,
        ...(!isMock ? { credit_terms: toOfferTerms(terms) } : {}),
      } } : {}),
      ...(outcome === "REQUEST_INFO"
        ? {
            info_request: selectedRequirements
              ? { message: message.trim(), required_fields: [], required_document_types: [], requirement_ids: selectedRequirements }
              : { message: message.trim(), required_fields: fields, required_document_types: docs },
          }
        : {}),
    };
    await send({ body, version: kase.version, key: uuid() });
  }

  async function send(command: DecisionAttempt) {
    await act.run(async () => {
      setAttempt(command);
      try {
        const next = await call(bankApi.POST("/backoffice/applications/{application_id}/decision", {
          params: { path: { application_id: kase.id }, header: { "Idempotency-Key": command.key, "If-Match": etag(command.version) } },
          body: command.body,
        }));
        onUpdated(next);
        setAttempt(null);
      } catch (e) {
        if (e instanceof ApiError && e.status >= 400 && e.status < 500) setAttempt(null);
        if (e instanceof ApiError && [403, 404, 409, 422].includes(e.status)) void reload();
        throw e;
      }
    });
  }

  if (attempt) return <section className="panel side-panel" id="bank-decision">
    <FormGuidance steps={[{ text: act.busy ? "Дождитесь подтверждения сохранения решения." : "Проверьте статус предыдущей отправки решения.", target: "bank-decision" }]} />
    <h2>Решение</h2>
    <p role="status">{act.busy ? "Сохраняем решение…" : "Банк не подтвердил получение решения. Можно повторить отправку с теми же данными."}</p>
    <ErrorNote error={act.error} />
    {!act.busy && <button type="button" className="btn btn-primary" onClick={() => void send(attempt)}>Повторить отправку решения</button>}
  </section>;

  const toggle = <T,>(list: T[], value: T) => (list.includes(value) ? list.filter((v) => v !== value) : [...list, value]);

  return (
    <form
      id="bank-decision"
      className="panel side-panel decision"
      noValidate
      onSubmit={(e) => {
        e.preventDefault();
        void submit(e.currentTarget);
      }}
    >
      <FormGuidance steps={!outcome ? [] : problems.length ? problems.map(p => ({ text: p.message, target: p.field }))
        : [{ text: "Проверьте заполненное решение и подтвердите его отправку.", target: "decision-submit" }]} />
      <fieldset id="d-outcome" className="group" aria-describedby={fieldError("d-outcome") ? "d-outcome-note" : undefined}>
        <legend>
          <h2>Решение</h2>
        </legend>
        <Choices
          name="outcome"
          className="outcomes"
          options={outcomes}
          value={outcome}
          optionClassName={(value, on) => `outcome-opt outcome-${value}${on ? " on" : ""}`}
          onChange={value => {
            setOutcome(value);
            if (value !== outcome) setCandidateId(null);
          }}
        />
        {fieldError("d-outcome") && <p id="d-outcome-note" className="field-error">{fieldError("d-outcome")}</p>}
      </fieldset>

      {withOffer && calculatedOffer && (
        <fieldset id="d-candidate" className="sub-form" tabIndex={-1} aria-describedby={!candidates.length || fieldError("d-candidate") ? "d-candidate-note" : undefined}>
          <legend>Расчётный вариант</legend>
          {candidates.length > 0 ? (
            <>
              <Choices
                name="candidate"
                className="candidate-picks"
                options={candidates.map((c) => ({
                  value: c.candidate_id,
                  label: money(rub(c.schedule.amount_kopecks)),
                  hint: `${months(c.schedule.term_months)}, ${rate(c.schedule.rate_bps)}, максимальный платёж ${money(rub(c.schedule.payment_kopecks), true)}. ${productName(c.product_name)}`,
                }))}
                value={picked?.candidate_id ?? null}
                optionClassName={(_, on) => `candidate-pick${on ? " on" : ""}`}
                onChange={(cid) => {
                  const c = candidates.find((x) => x.candidate_id === cid);
                  if (c) applyCandidate(c);
                }}
              />
              <p className="field-hint">Банк принимает оферту только с продуктом, суммой, сроком и ставкой из актуального расчёта.</p>
            </>
          ) : (
            <p id="d-candidate-note" className="note note-attention">{noCandidateMessage}</p>
          )}
          {candidates.length > 0 && fieldError("d-candidate") && <p id="d-candidate-note" className="field-error">{fieldError("d-candidate")}</p>}
        </fieldset>
      )}

      {withOffer && !calculatedOffer && (
        <fieldset className="sub-form">
          <legend>Условия оферты</legend>
          <Field label="Продукт" htmlFor="d-product" hint={selectedProduct ? undefined : "Продукт из заявки сейчас недоступен. Выберите другой из списка."} error={fieldError("d-product")}>
            <Select id="d-product" value={selectedProduct} aria-invalid={!!fieldError("d-product")} onChange={(e) => setProductId(e.target.value)}>
              <option value="" disabled>{products?.length === 0 ? "Нет доступных продуктов" : "Выберите продукт"}</option>
              {products ? (
                products.map((p) => (
                  <option key={p.id} value={p.id}>
                    {productName(p.name)}
                    {p.id === kase.product_id ? " (из заявки)" : ""}
                  </option>
                ))
              ) : (
                <>
                  <option value={kase.product_id}>{productName(kase.product_name)} (из заявки)</option>
                  {kase.offer && kase.offer.product_id !== kase.product_id && <option value={kase.offer.product_id}>{productName(kase.offer.product_name)}</option>}
                  <option value="other">Другой продукт…</option>
                </>
              )}
            </Select>
          </Field>
          {selectedProduct === "other" && (
            <Field label="ID продукта" htmlFor="d-other" hint="UUID продукта из каталога банка" error={fieldError("d-other")}>
              <BoundedInput id="d-other" limit={36} value={otherProduct} aria-invalid={!!fieldError("d-other")} onChange={(e) => setOtherProduct(e.target.value)} />
            </Field>
          )}
          <Field label="Сумма" htmlFor="d-amount" error={fieldError("d-amount")}>
            <MoneyInput id="d-amount" value={amount ?? undefined} invalid={!!fieldError("d-amount")} onChange={(v) => setAmount(v ?? null)} />
          </Field>
          <div className="form-row">
            <Field label="Срок, мес." htmlFor="d-term" error={fieldError("d-term")}>
              <BoundedInput id="d-term" limit={TERM_INPUT_LIMIT} digitsOnly inputMode="numeric" value={term} aria-invalid={!!fieldError("d-term")} onChange={(e) => setTerm(e.target.value)} />
            </Field>
            <Field label="Ставка, %" htmlFor="d-rate" error={fieldError("d-rate")}>
              <BoundedInput id="d-rate" limit={6} inputMode="decimal" placeholder="19" value={ratePct} aria-invalid={!!fieldError("d-rate")} onChange={(e) => setRatePct(e.target.value)} />
            </Field>
          </div>
        </fieldset>
      )}

      {withOffer && !isMock && <>
        <ErrorNote error={productsError} onRetry={loadProducts} />
        <OfferCreditTerms draft={terms} product={offerProduct} months={termN} error={fieldError("d-credit-terms")} onChange={setTerms} />
      </>}
      {outcome === "REQUEST_INFO" && (
        <fieldset className="sub-form">
          <legend>Что запросить</legend>
          {appliedDocumentDraft && appliedDocumentDraft.version !== kase.version && <p role="status">Дело обновилось после проверки документов. Сверьте черновик с актуальными вложениями.</p>}
          <Field label="Сообщение клиенту" htmlFor="d-msg" hint={`${[...message].length} из ${INFO_REQUEST_MESSAGE_MAX} символов`} error={fieldError("d-msg")}>
            <textarea
              id="d-msg"
              rows={3}
              maxLength={2 * INFO_REQUEST_MESSAGE_MAX}
              value={message}
              required
              aria-invalid={!!fieldError("d-msg")}
              onChange={(e) => setMessage([...message].length > INFO_REQUEST_MESSAGE_MAX ? e.target.value : limitDecisionText(e.target.value, INFO_REQUEST_MESSAGE_MAX))}
              placeholder="Пришлите, пожалуйста, выписку за последние 12 месяцев"
            />
          </Field>
          <div
            id="d-requirements"
            className="checks"
            role="group"
            aria-label="Поля и документы"
            tabIndex={-1}
            aria-describedby={fieldError("d-requirements") ? "d-requirements-note" : undefined}
          >
            {fieldError("d-requirements") && <p id="d-requirements-note" className="field-error">{fieldError("d-requirements")}</p>}
            {plan ? (
              plan.items.map((r) => (
                <label key={r.id} className="check">
                  <input type="checkbox" disabled={!requestable(r)} checked={requestable(r) && requirementIds.includes(r.id)} onChange={() => setRequirementIds(toggle(requirementIds, r.id))} />
                  <span>
                    {r.label}
                    {r.period ? ` (${r.period.from} — ${r.period.to})` : ""}
                    {r.status === "PROVIDED" && <em className="tag tag-ok">{r.kind === "DOCUMENT" && r.document_ids.length ? "есть · запросить замену" : "есть"}</em>}
                  </span>
                </label>
              ))
            ) : (
              <>
                {infoFields.map((f) => (
                  <label key={f} className="check">
                    <input type="checkbox" checked={fields.includes(f)} onChange={() => setFields(toggle(fields, f))} />
                    {infoFieldLabel[f]}
                  </label>
                ))}
                {documentTypes.map((d) => (
                  <label key={d} className="check">
                    <input type="checkbox" checked={docs.includes(d)} onChange={() => setDocs(toggle(docs, d))} />
                    {documentLabel[d]}
                  </label>
                ))}
              </>
            )}
          </div>
        </fieldset>
      )}

      {outcome && outcome !== "REQUEST_INFO" && (
        <Field label={needsReason ? "Причина для клиента" : "Пояснение для клиента, необязательно"} htmlFor="d-public" hint={`${[...publicReason].length} из ${BANK_PUBLIC_REASON_MAX} символов. Клиент увидит этот текст. Внутренние детали укажите в комментарии.`} error={fieldError("d-public")}>
          <textarea id="d-public" rows={3} maxLength={2 * BANK_PUBLIC_REASON_MAX} value={publicReason} required={needsReason} aria-invalid={!!fieldError("d-public")} onChange={(e) => setPublicReason(limitDecisionText(e.target.value, BANK_PUBLIC_REASON_MAX))} />
        </Field>
      )}
      <Field label="Внутренний комментарий" htmlFor="d-comment" hint={`${[...comment].length} из ${BANK_DECISION_COMMENT_MAX} символов. Только для банка.`} error={fieldError("d-comment")}>
        <textarea id="d-comment" rows={3} maxLength={2 * BANK_DECISION_COMMENT_MAX} value={comment} required aria-invalid={!!fieldError("d-comment")} onChange={(e) => setComment(limitDecisionText(e.target.value, BANK_DECISION_COMMENT_MAX))} />
      </Field>

      {shown && problems.length > 0 && (
        <p className="note note-attention" role="status">Проверьте отмеченные поля.</p>
      )}
      <ErrorNote error={act.error} />
      <button type="submit" id="decision-submit" className="btn btn-primary btn-block" disabled={act.busy}>
        {act.busy ? "Сохраняем…" : "Зафиксировать решение"}
      </button>
    </form>
  );
}
