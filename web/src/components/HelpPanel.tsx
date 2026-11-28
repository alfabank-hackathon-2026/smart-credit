import { Link } from "react-router-dom";
import { useCabinetQuestion, type CabinetQuestion } from "../assistant/cabinetQuestion";
import { FinancialEvidence } from "../assistant/FinancialEvidence";
import { analysisAccessLost, type DocumentAccessNotice } from "../assistant/documentAnalysis";
import questionPolicy from "../../../pkg/assistanthelp/question-policy.json";
import { Fragment, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import { focusHelpTarget, isFormGuidanceQuestion, openFormStep, useCurrentSteps, type FormStep, type ReviewFormValues } from "../assistant/formGuidance";
import { DocumentReviewAnswer, type DocumentRequestDraft } from "../assistant/DocumentReviewAnswer";
import { isStatusQuestion, planQuestion } from "../assistant/advisorQuestion";
import { isDocumentContinuation, refersToEarlierDocument, selectReviewDocuments, type DocumentSelection } from "../assistant/documentSelection";
import { assessmentApi, getSessionEpoch, isMock } from "../api/http";
import { ApiError, call, errorMessage } from "../api/problem";
import { systemMessage } from "../lib/presentation";
import type { BankCase, ClientApplication, HelpContext, HelpResponse, HelpSelectionRequest } from "../api/types";
import { tidyBlocks } from "../lib/helpBlocks";
import { isBoundedText, limitCodePoints } from "../lib/applicationValidation";
import { ErrorNote, Select, useAction } from "./ui";

type Mode = HelpSelectionRequest["mode"];
const QUESTION_MAX_LENGTH = 1000;
const serverOnlyQuestions = [...questionPolicy.deny, ...questionPolicy.clarify].map(pattern => new RegExp(pattern, "iu"));
const advisorEnabled = import.meta.env.VITE_ASSISTANT_ADVISOR_ENABLED !== "false";

// Specific questions keep their full text. A request for a whole view can use its structured selection.
function selectionMode(question: string, audience: Props["audience"]): Mode {
  const text = question.toLocaleLowerCase("ru").replace(/[?.!]+$/u, "").trim();
  if (/^(?:разобрать|разбери(?:те)?|объясни(?:те)?|поясни(?:те)?) (?:мне )?(?:требование|запрос)(?: банка)?$/u.test(text)) return "REQUIREMENT";
  if (/^(?:сравнить|сравни(?:те)?) (?:варианты|предложения)(?: банка)?$/u.test(text)) return "COMPARE_OPTIONS";
  if (/^(?:что изменилось|покажи(?:те)? изменения)(?: (?:в|по) заявке)?$/u.test(text)) return "CHANGES";
  if (/^(?:разбор оценки|разбери(?:те)? оценку|как банк оценил заявку)$/u.test(text)) return "ASSESSMENT";
  if (audience === "analyst" && /^(?:(?:покажи(?:те)?|дай(?:те)?) )?(?:обзор|резюме|сводку) (?:по делу|дела|по заявке)$/u.test(text)) return "CASE_SUMMARY";
  return "QUESTION";
}

const actionAnchor: Record<string, string> = {
  ACTION_KIND_OPEN_REQUIREMENT: "requirements",
  ACTION_KIND_OPEN_PROFILE: "case-company",
  ACTION_KIND_OPEN_FACTOR: "assessment",
  ACTION_KIND_OPEN_OPTIONS: "options",
  ACTION_KIND_OPEN_OFFER: "offer",
  ACTION_KIND_OPEN_TIMELINE: "timeline",
};

function actionTarget(kind: string | undefined, targetId?: string) {
  const exact = targetId && document.getElementById(`help-target-${targetId}`);
  if (exact) return exact;
  const fields: Record<string, string> = { "field:amount": "amount", "field:term": "term", "field:purpose": "draft-purpose",
    "field:description": "purpose-description", "field:company": "draft-company-profile", "info-financials": "info-financials",
    "info-company-profile": "info-company-profile", assessment: "assessment", offer: "offer", timeline: "timeline" };
  if (targetId?.startsWith("document-type:")) return document.getElementById("document-" + targetId.slice("document-type:".length));
  if (targetId && /^info-(?:APPLICATION_(?:AMOUNT|TERM_MONTHS|PURPOSE)|COMPANY_(?:REVENUE_12M|PROFIT_12M|OBLIGATIONS))$/.test(targetId)) return document.getElementById(targetId);
  if (targetId && fields[targetId]) {
    const field = document.getElementById(fields[targetId]);
    if (field) return field;
  }
  if (kind === "ACTION_KIND_OPEN_PROFILE" && targetId && targetId !== "profile") return null;
  const anchor = kind ? actionAnchor[kind] : undefined;
  return anchor ? document.getElementById(anchor) ?? (anchor === "assessment" ? document.getElementById("bank-risk") : null) : null;
}

const modeTargets: Partial<Record<Mode, { kind: string; min: number; max: number; missing: string }>> = {
  ASSESSMENT: { kind: "TARGET_KIND_FACTOR", min: 0, max: 1, missing: "" },
  COMPARE_OPTIONS: { kind: "TARGET_KIND_OPTION", min: 2, max: 3, missing: "Для сравнения нужно хотя бы два рассчитанных варианта." },
  REQUIREMENT: { kind: "TARGET_KIND_REQUIREMENT", min: 1, max: 1, missing: "Сейчас банк не запрашивает документов." },
  CHANGES: { kind: "TARGET_KIND_CHANGE", min: 1, max: 1, missing: "С прошлого расчёта ничего не изменилось." },
};

type Props = {
  applicationId: string;
  audience: "client" | "analyst";
  onOpenProfile?: () => void;
  dialog?: { open: boolean; onClose: () => void };
  record?: ClientApplication | BankCase;
  onAccessLost?: () => void;
  onDocumentDraft?: (draft: DocumentRequestDraft) => void;
};

type Prompt = { answers?: CabinetQuestion["answers"]; mode: Mode; label: string; detail: HelpSelectionRequest["detail"]; question?: string; targets?: string[] };
type Reply = { status: "pending" } | { status: "answered"; response: HelpResponse; contextId: string; revision: string; question: string } | { status: "failed"; message: string }
  | { status: "local" };
type LocalAnswer = { skipped?: boolean; steps?: readonly FormStep[]; documents?: { version: number; selection: DocumentSelection; formValues?: ReviewFormValues } };
type Turn = { id: number; prompt: Prompt; reply: Reply; local?: LocalAnswer };

function GuidanceAnswer({ steps, onNavigate }: { steps: readonly FormStep[]; onNavigate?: () => void }) {
  const [missing, setMissing] = useState(false);
  return <><ol className="helper-steps">{steps.map(({ text, target }, i) => <li key={i}>
    {target ? <a className="helper-field-link" href={`#${encodeURIComponent(target)}`} onClick={event => {
      event.preventDefault();
      onNavigate?.();
      setMissing(!openFormStep(target));
    }}>{text}</a> : text}
  </li>)}</ol>{missing && <p role="status">Форма изменилась. Спросите ещё раз, чтобы увидеть актуальный шаг.</p>}</>;
}

function Answer({ response, prompt, busy, onClarify, onOpenProfile, onNavigate, audience, record, binding, onAccessLost }: {
  record?: Props["record"]; binding: { contextId: string; revision: string }; onAccessLost: () => void;
  audience: Props["audience"];
  response: HelpResponse; prompt: Prompt; busy: boolean; onClarify: (id: string, label: string) => void;
  onOpenProfile?: () => void;
  onNavigate?: () => void;
}) {
  function open(kind: string | undefined, id?: string) {
    const target = actionTarget(kind, id);
    if (!target && kind === "ACTION_KIND_OPEN_PROFILE" && (!id || id === "profile") && onOpenProfile) {
      onNavigate?.();
      return onOpenProfile();
    }
    if (target) {
      onNavigate?.();
      focusHelpTarget(target);
    }
  }

  const actions = (response.actions ?? []).filter(a =>
    (a.kind === "ACTION_KIND_OPEN_PROFILE" && (!a.target_id || a.target_id === "profile") && onOpenProfile) || actionTarget(a.kind, a.target_id) !== null);
  function financialSource(ref: string | undefined) {
    return audience === "client" && record && ref &&
      ((ref.startsWith("offer:") && "offer" in record && record.offer && ref === "offer:" + record.offer.id) ||
        ref === "assessment-input:" + binding.revision);
  }
  const evidence = (response.evidence ?? []).filter(e =>
    !e.source_ref?.startsWith("rule:") && !e.id?.startsWith("rule:") && (audience === "analyst" || financialSource(e.source_ref)));
  const next = actions.find(action => action.id === "open:application");
  const destination = next && actionTarget(next.kind, next.target_id);
  const linked = destination && response.blocks?.some(block => block.items?.some(item => item.statement_id === "s:application" && item.text));
  return <>
    {tidyBlocks(response.blocks ?? []).map(({ block, title }, i) => (
      <div key={i} className="helper-block">
        {title && (audience === "analyst" || block.kind !== "BLOCK_KIND_LIMITATIONS") && <h3>{title}</h3>}
        {(block.items ?? []).map((item, j) => (
          <p key={item.statement_id ?? j}>{linked && item.statement_id === "s:application" && item.text
            ? <a className="helper-field-link" href={`#${encodeURIComponent(destination.id)}`} onClick={event => { event.preventDefault(); open(next.kind, next.target_id); }}>{systemMessage(item.text)}</a>
            : item.text ? systemMessage(item.text) : ""}</p>
        ))}
      </div>
    ))}
    {(response.blocks ?? []).length === 0 && <p className="muted">По этому вопросу у банка пока нет данных для объяснения.</p>}
    {actions.length > 0 && (
      <div className="helper-actions">
        {actions.filter(a => !linked || a !== next).map((a) => (
          <button key={a.id} type="button" className="btn btn-quiet btn-sm" onClick={() => open(a.kind, a.target_id)}>
            {a.label}
          </button>
        ))}
      </div>
    )}
    {prompt.mode === "QUESTION" && (response.clarify_targets ?? []).map(target =>
      <button className="btn btn-secondary btn-sm" type="button" key={target.id} disabled={busy || !target.id}
        onClick={() => onClarify(target.id!, target.label ?? "Уточнить вопрос")}>{target.label}</button>)}
    {!!evidence.length && <details><summary>На чём основан ответ</summary>
      <ul>{evidence.map(item => <li key={item.id}>{record && item.source_ref && financialSource(item.source_ref)
        ? <FinancialEvidence applicationId={record.id} version={record.version} contextId={binding.contextId} revision={binding.revision}
            source={item.source_ref} label={item.label ?? "Данные заявки"} onAccessLost={onAccessLost} />
        : item.label ?? item.source_ref}{item.period_from && ` · ${item.period_from} — ${item.period_to ?? ""}`}</li>)}</ul>
    </details>}
    {audience === "analyst" && <p className="helper-source">{response.source === "RESPONSE_SOURCE_MODEL" ? "Ответ помощника" : "Ответ по шаблону банка"}</p>}
  </>;
}

export function HelpPanel(props: Props) {
  const key = JSON.stringify([getSessionEpoch(), props.applicationId, props.audience, props.record?.version, props.record && "audit_version" in props.record ? props.record.audit_version : undefined,
    props.record?.documents.map(doc => [doc.id, doc.sha256])]);
  return <ScopedHelpPanel key={key} {...props} />;
}

type Projection = "metadata" | "status" | "assessment" | "requirements" | "options" | "changes";
const pickerProjection: Partial<Record<Mode, Projection>> = {
  ASSESSMENT: "assessment", REQUIREMENT: "requirements", COMPARE_OPTIONS: "options", CHANGES: "changes",
};

function ScopedHelpPanel({ applicationId, audience, onOpenProfile, record, onDocumentDraft, onAccessLost, dialog }: Props) {
  const formSteps = useCurrentSteps();
  const sessionEpoch = useRef(getSessionEpoch());
  const [turns, setTurns] = useState<Turn[]>([]);
  const requests = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    requests.current = controller;
    return () => requests.current?.abort();
  }, []);
  const [accessNotice, setAccessNotice] = useState("");
  const lastBinding = useRef("");
  const unavailableIds = useRef(new Set<string>());
  const [question, setQuestion] = useState("");
  const [detail, setDetail] = useState<Prompt["detail"]>(audience === "client" ? "CONCISE" : "DETAILED");
  const [picker, setPicker] = useState<{ mode: Mode; label: string; context: HelpContext; ids: string[] } | null>(null);
  const log = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const nextId = useRef(0);
  const act = useAction();
  const path = audience === "client" ? "/client/applications/{application_id}/help" : "/backoffice/applications/{application_id}/help";
  const visible = dialog?.open ?? true;
  const resizable = dialog !== undefined;

  useLayoutEffect(() => {
    if (visible && following.current && log.current) log.current.scrollTop = log.current.scrollHeight;
  }, [turns, visible]);

  useEffect(() => {
    const element = log.current;
    if (!resizable || !visible || !element) return;
    const observer = new ResizeObserver(() => {
      if (following.current) element.scrollTop = element.scrollHeight;
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [resizable, visible]);

  const forgetUnavailableSource = useEffectEvent((documentId: string) => {
    unavailableIds.current.add(documentId);
    if (!turns.some(turn => turn.local?.documents)) return;
    requests.current?.abort();
    requests.current = new AbortController();
    setPicker(null);
    lastBinding.current = "";
    // A mixed answer may contain details derived from the unavailable source.
    const current = turns.at(-1);
    const selection = current?.local?.documents?.selection;
    if (current?.local?.documents && selection?.kind === "review" && (!selection.limited || !selection.ids.includes(documentId))) {
      setTurns([{ ...current, local: { documents: current.local.documents }, reply: { status: "local" } }]);
    } else {
      setTurns([]);
      setAccessNotice("Документ недоступен");
    }
  });
  useEffect(() => {
    function forgetDocument(event: Event) {
      const detail = (event as CustomEvent<DocumentAccessNotice>).detail;
      if (detail.fileOnly && detail.audience === audience && detail.applicationId === applicationId) forgetUnavailableSource(detail.documentId);
    }
    window.addEventListener(analysisAccessLost, forgetDocument);
    return () => window.removeEventListener(analysisAccessLost, forgetDocument);
  }, [audience, applicationId]);

  const params = { path: { application_id: applicationId } };
  const context = (projection: Projection) => call(assessmentApi.GET(path, {
    params: { ...params, query: { projection } }, signal: requests.current?.signal,
  }));

  function lostAccess(message = "Доступ к заявке изменился.") {
    setAccessNotice(message);
    lastBinding.current = "";
    requests.current?.abort();
    requests.current = new AbortController();
    setTurns([]);
    setQuestion("");
    setPicker(null);
    onAccessLost?.();
  }

  async function send(prompt: Prompt, initialContext?: HelpContext, retryId?: number, local?: LocalAnswer, remoteQuestion = prompt.question) {
    const status = advisorEnabled && prompt.mode === "QUESTION" && !prompt.targets?.length && !!prompt.question && isStatusQuestion(prompt.question);
    const signal = requests.current?.signal;
    const projection = status ? "status" : pickerProjection[prompt.mode] ?? "metadata";
    const id = retryId ?? ++nextId.current;
    function update(reply: Reply) {
      if (signal?.aborted) return;
      setTurns(previous => previous.map(turn => turn.id === id ? { ...turn, reply } : turn));
    }
    if (retryId === undefined) {
      following.current = true;
      log.current?.scrollIntoView({ block: "nearest", behavior: "instant" });
      setTurns(previous => [...previous, { id, prompt, local, reply: { status: "pending" } }]);
    } else {
      update({ status: "pending" });
    }

    async function post(c: HelpContext) {
      signal?.throwIfAborted();
      if (c.catalog_version !== "smart-credit-help-v1" || !c.context_id || !c.source_revision) {
        throw new ApiError(409, "Версия данных помощника изменилась. Обновите страницу.");
      }
      const binding = JSON.stringify([c.context_id,c.source_revision]);
      if (lastBinding.current && lastBinding.current !== binding) {
        setTurns(previous => previous.filter(turn => turn.id === id).map(turn => ({ ...turn, local: undefined })));
        setPicker(null);
      }
      lastBinding.current = binding;
      const rule = modeTargets[prompt.mode];
      const targets = (c.targets ?? []).filter(t => t.id && (!rule || t.kind === rule.kind));
      if (rule && targets.length < rule.min) throw new ApiError(422, rule.missing);
      if (rule && prompt.targets?.some(selected => !targets.some(t => t.id === selected))) {
        if (rule) setPicker({ mode: prompt.mode, label: prompt.label, context: c, ids: [] });
        throw new ApiError(409, "Данные заявки изменились. Выберите актуальные сведения.");
      }
      const response = await call(assessmentApi.POST(path, {
        signal, params: status ? { ...params, query: { projection: "status" } } : params, body: { context_id: c.context_id, source_revision: c.source_revision, catalog_version: c.catalog_version,
          mode: prompt.mode, detail: prompt.detail, target_ids: prompt.targets ?? [], ...(remoteQuestion ? { question: remoteQuestion } : {}) },
      }));
      if ((response.context_id && response.context_id !== c.context_id) || (response.source_revision && response.source_revision !== c.source_revision)) {
        throw new ApiError(409, "Ответ относится к предыдущей версии заявки.", "CONTEXT_STALE");
      }
      return { status: "answered" as const, response, contextId: c.context_id, revision: c.source_revision, question: remoteQuestion ?? prompt.label };
    }
    try {
      let response;
      try {
        response = await post(initialContext ?? await context(projection));
      } catch (error) {
        if (!(error instanceof ApiError && error.code === "CONTEXT_STALE")) throw error;
        signal?.throwIfAborted();
        setTurns(previous => previous.filter(turn => turn.id === id).map(turn => ({ ...turn, local: undefined })));
        setPicker(null);
        response = await post(await context(projection));
      }
      update(response);
    } catch (error) {
      if (signal?.aborted) return;
      if (error instanceof ApiError && [401, 403, 404].includes(error.status)) {
        lostAccess();
        throw error;
      }
      update({ status: "failed", message: errorMessage(error) });
    }
  }

  function ask(prompt: Prompt, initialContext?: HelpContext, retryId?: number) {
    void act.run(async () => {
      if (sessionEpoch.current !== getSessionEpoch()) {
        lostAccess();
        return;
      }
      setPicker(null);
      setAccessNotice("");
      if (prompt.question && serverOnlyQuestions.some(re => re.test(prompt.question!.trim().replace(/\s+/gu, " ")))) {
        await send(prompt, initialContext, retryId);
        return;
      }
      const currentSteps = formSteps?.current.steps ?? [];
      const scopedRecord = record?.id === applicationId ? record : undefined;
      const available = scopedRecord?.documents.filter(doc => !unavailableIds.current.has(doc.id)) ?? [];
      const priorCount = retryId === undefined ? turns.length : turns.findIndex(turn => turn.id === retryId);
      let selection = turns[priorCount - 1]?.local?.documents?.selection;
      if (!selection && refersToEarlierDocument(prompt.question ?? "")) {
        for (let index = priorCount - 2; index >= 0; index--) {
          const last = turns[index].local?.documents?.selection;
          if (!last) continue;
          if (last.kind === "review" && last.limited && last.ids.length === 1) selection = last;
          break;
        }
      }
      const previous = selection && (selection.kind === "missing" || selection.ids.every(id => available.some(doc => doc.id === id))) ? selection : undefined;
      const plan = planQuestion(prompt.question ?? "", !!scopedRecord, part => currentSteps.length > 0 && isFormGuidanceQuestion(part), advisorEnabled,
        part => isDocumentContinuation(part, previous, available));
      const steps = (plan.guidance || (prompt.mode === "NEXT_STEP" && currentSteps.length)) ? currentSteps.slice(0, prompt.detail === "CONCISE" ? 1 : 3) : undefined;
      const target = plan.documents && scopedRecord ? selectReviewDocuments(plan.documentParts, available, previous) : undefined;
      // An explicit whole-package check revalidates the current record, including previously unavailable files.
      if (target?.kind === "review" && !target.limited && scopedRecord) target.ids = scopedRecord.documents.map(doc => doc.id);
      const documents = target && scopedRecord ? { version: scopedRecord.version, selection: target, formValues: formSteps?.current.formValues } : undefined;
      if (documents || steps || plan.skipped) {
        const local = { documents, steps, skipped: plan.skipped };
        if (plan.remaining) await send(prompt, initialContext, retryId, local, plan.remaining);
        else {
          following.current = true;
          const turn: Turn = { id: retryId ?? ++nextId.current, prompt, local, reply: { status: "local" } };
          setTurns(previous => retryId === undefined ? [...previous, turn] : previous.map(t => t.id === retryId ? turn : t));
        }
        return;
      }
      const rule = modeTargets[prompt.mode];
      if (rule && !prompt.targets) {
        const signal = requests.current?.signal;
        let current;
        try {
          current = await context(pickerProjection[prompt.mode] ?? "metadata");
        } catch (error) {
          if (!signal?.aborted && error instanceof ApiError && [401, 403, 404].includes(error.status)) lostAccess();
          throw error;
        }
        signal?.throwIfAborted();
        const targets = (current.targets ?? []).filter(t => t.id && t.kind === rule.kind);
        if (targets.length < rule.min) throw new ApiError(422, rule.missing);
        if (targets.length) {
          setPicker({ mode: prompt.mode, label: prompt.label, context: current, ids: targets.length === rule.min ? targets.map(t => t.id!) : [] });
          return;
        }
        await send({ ...prompt, targets: [] }, current);
        return;
      }
      await send(prompt, initialContext, retryId);
    });
  }

  const handoff = useCabinetQuestion();
  const incoming = handoff?.pending;
  const startIncoming = useEffectEvent(() => {
    if (!incoming) return;
    handoff?.consumed();
    ask({ mode: "QUESTION", detail, ...incoming });
  });
  useEffect(() => {
    if (!incoming || !visible) return;
    // Defer until mount completes so a discarded StrictMode effect sends nothing.
    let active = true;
    queueMicrotask(() => { if (active) startIncoming(); });
    return () => { active = false; };
  }, [incoming, visible]);

  const rule = picker ? modeTargets[picker.mode] : undefined;
  return (
    <section className="panel helper" aria-labelledby={`helper-${audience}`}>
      <div className="helper-toolbar">
        <div className="helper-head">
          <h2 id={`helper-${audience}`}>Помощник</h2>
          {!dialog && <p className="muted">Подсказывает следующий шаг и по вашему запросу проверяет документы заявки.</p>}
        </div>
        {dialog && <button type="button" className="btn btn-quiet case-help-close" aria-label="Закрыть" onClick={dialog.onClose}>×</button>}
        <label className="helper-detail">Подробность ответа
          <Select value={detail} disabled={act.busy} onChange={e => setDetail(e.target.value as Prompt["detail"])}>
            <option value="DETAILED">Подробно</option><option value="CONCISE">Кратко</option>
          </Select>
        </label>
      </div>
      <div className="helper-log" role="log" aria-label="Переписка с помощником" aria-relevant="additions text" tabIndex={0} ref={log}
        onScroll={event => {
          const el = event.currentTarget;
          following.current = el.scrollHeight - el.clientHeight - el.scrollTop < 24;
        }}>
        {turns.length === 0 && <div className="helper-bubble"><span className="helper-sender">Помощник</span>
          <p>{accessNotice || "Что вы хотите узнать о заявке?"}</p></div>}
        {turns.map(({ id, prompt, reply, local }) => <Fragment key={id}>
          <div className="helper-bubble helper-own"><span className="helper-sender">Вы</span><p>{prompt.label}</p></div>
          <div className="helper-bubble"><span className="helper-sender">Помощник</span>
            {prompt.answers?.map((answer, i) => <Fragment key={i}><p>{answer.text}</p>
              {answer.link && <Link className="helper-field-link" to={answer.link.to} onClick={dialog?.onClose}>{answer.link.label}</Link>}
            </Fragment>)}
            {reply.status === "pending" && <p className="muted">Готовлю ответ…</p>}
            {local?.skipped && <p>Проверка файлов пропущена по вашему запросу.</p>}
            {local?.steps && <GuidanceAnswer steps={local.steps} onNavigate={dialog?.onClose} />}
            {local?.documents && record && (local.documents.selection.kind === "review"
              ? <DocumentReviewAnswer record={record} audience={audience} version={local.documents.version} selection={local.documents.selection} detailed={prompt.detail === "DETAILED"} formValues={local.documents.formValues} onDraft={onDocumentDraft} onAccessLost={() => lostAccess("Документ недоступен")}
                  onAvailable={ids => ids.forEach(id => unavailableIds.current.delete(id))} onNavigate={dialog?.onClose} />
              : <p style={{ whiteSpace: "pre-line" }}>{local.documents.selection.message}</p>)}
            {reply.status === "failed" && <><p>{reply.message}</p>
              <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy}
                onClick={() => ask(prompt, undefined, id)}>Повторить</button></>}
            {reply.status === "answered" && <Answer audience={audience} record={record} binding={reply} onAccessLost={lostAccess} response={reply.response} prompt={prompt} busy={act.busy} onOpenProfile={onOpenProfile}
              onNavigate={dialog?.onClose}
              onClarify={(target, label) => ask({ ...prompt, label, targets: [target] })} />}
          </div>
        </Fragment>)}
      </div>
      <ErrorNote error={act.error} />
      {picker && rule && <fieldset className="sub-form">
        <legend>{picker.label}</legend>
        <p>{rule.min === 0 ? "Можно выбрать один фактор или получить общий разбор." : rule.max > 1 ? "Выберите от двух до трёх вариантов." : "Выберите один пункт."}</p>
        {(picker.context.targets ?? []).filter(t => t.kind === rule.kind && t.id).map(target => {
          const id = target.id!;
          const checked = picker.ids.includes(id);
          const statement = picker.context.statements?.find(s => s.target_id === id)?.variants?.find(v => v.text);
          const repeatedLabel = (picker.context.targets ?? []).some(t => t.id !== id && t.label === target.label);
          return <label className="check" key={id}><input type="checkbox" checked={checked}
            disabled={act.busy || (!checked && rule.max > 1 && picker.ids.length >= rule.max)}
            onChange={() => setPicker({ ...picker, ids: checked ? picker.ids.filter(value => value !== id) : rule.max === 1 ? [id] : [...picker.ids, id] })} />
            {repeatedLabel && statement?.text ? systemMessage(statement.text) : target.label ?? id}</label>;
        })}
        <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy || picker.ids.length < rule.min}
          onClick={() => {
            const labels = picker.context.targets?.filter(t => t.id && picker.ids.includes(t.id)).map(t => t.label).filter(Boolean) ?? [];
            ask({ mode: picker.mode, label: [picker.label, ...labels].join(" · "), detail, targets: picker.ids }, picker.context);
          }}>Получить объяснение</button>
      </fieldset>}
      <form className="helper-question" onSubmit={event => {
        event.preventDefault();
        const text = question.trim();
        if (act.busy || !text || !isBoundedText(question, QUESTION_MAX_LENGTH)) return;
        const mode = isMock ? "QUESTION" : selectionMode(text, audience);
        ask({ mode, label: text, question: mode === "QUESTION" ? text : undefined, detail });
        setQuestion("");
      }}>
        <label className="visually-hidden" htmlFor={`helper-q-${audience}`}>Свой вопрос</label>
        <input id={`helper-q-${audience}`} placeholder={audience === "client" ? "Вопрос о вашей заявке" : "Вопрос по делу"}
          maxLength={2 * QUESTION_MAX_LENGTH} value={question} onChange={e => setQuestion(limitCodePoints(e.target.value, QUESTION_MAX_LENGTH))} />
        <button className="btn btn-primary" disabled={act.busy || !question.trim()}>Отправить</button>
      </form>
    </section>
  );
}
