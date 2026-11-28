import { Fragment, useEffect, useLayoutEffect, useRef, useState } from "react";
import { assessmentApi } from "../api/http";
import { ApiError, call, errorMessage } from "../api/problem";
import { systemMessage } from "../lib/presentation";
import type { HelpContext, HelpResponse, HelpSelectionRequest } from "../api/types";
import { tidyBlocks } from "../lib/helpBlocks";
import { isBoundedText, limitCodePoints } from "../lib/applicationValidation";
import { ErrorNote, Select, useAction } from "./ui";

type Mode = HelpSelectionRequest["mode"];
const QUESTION_MAX_LENGTH = 1000;

export const clientModes: { mode: Mode; label: string }[] = [
  { mode: "NEXT_STEP", label: "Что делать дальше" },
  { mode: "REQUIREMENT", label: "Зачем эти документы" },
  { mode: "ASSESSMENT", label: "Как банк оценил заявку" },
  { mode: "COMPARE_OPTIONS", label: "Сравнить варианты" },
  { mode: "DECISION", label: "Почему такое решение" },
  { mode: "CHANGES", label: "Что изменилось" },
];

export const analystModes: { mode: Mode; label: string }[] = [
  { mode: "CASE_SUMMARY", label: "Обзор дела" },
  { mode: "REQUIREMENT", label: "Разобрать требование" },
  { mode: "DECISION", label: "Объяснить решение" },
  { mode: "ASSESSMENT", label: "Разбор оценки" },
  { mode: "COMPARE_OPTIONS", label: "Сравнить варианты" },
  { mode: "CHANGES", label: "Что изменилось" },
  { mode: "NEXT_STEP", label: "Следующий шаг" },
];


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
  const anchor = kind ? actionAnchor[kind] : undefined;
  return anchor ? document.getElementById(anchor) : null;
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
  modes: { mode: Mode; label: string }[];
  onOpenProfile?: () => void;
  dialog?: { open: boolean; onClose: () => void };
};

type Prompt = { mode: Mode; label: string; detail: HelpSelectionRequest["detail"]; question?: string; targets?: string[] };
type Reply = { status: "pending" } | { status: "answered"; response: HelpResponse } | { status: "failed"; message: string };
type Turn = { id: number; prompt: Prompt; reply: Reply };

function Answer({ response, prompt, busy, onClarify, onOpenProfile, onNavigate, audience }: {
  audience: Props["audience"];
  response: HelpResponse; prompt: Prompt; busy: boolean; onClarify: (id: string, label: string) => void;
  onOpenProfile?: () => void;
  onNavigate?: () => void;
}) {
  function open(kind: string | undefined, id?: string) {
    const target = actionTarget(kind, id);
    if (!target && kind === "ACTION_KIND_OPEN_PROFILE" && onOpenProfile) {
      onNavigate?.();
      return onOpenProfile();
    }
    if (target) {
      onNavigate?.();
      const behavior = window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth";
      const enclosing = target.closest("details");
      if (enclosing) enclosing.open = true;
      if (!target.hasAttribute("tabindex")) target.tabIndex = -1;
      target.focus({ preventScroll: true });
      target.scrollIntoView({ behavior, block: "start" });
    }
  }

  const actions = (response.actions ?? []).filter(a =>
    (a.kind === "ACTION_KIND_OPEN_PROFILE" && onOpenProfile) || actionTarget(a.kind, a.target_id) !== null);
  return <>
    {tidyBlocks(response.blocks ?? []).map(({ block, title }, i) => (
      <div key={i} className="helper-block">
        {title && (audience === "analyst" || block.kind !== "BLOCK_KIND_LIMITATIONS") && <h3>{title}</h3>}
        {(block.items ?? []).map((item, j) => (
          <p key={item.statement_id ?? j}>{item.text ? systemMessage(item.text) : ""}</p>
        ))}
      </div>
    ))}
    {(response.blocks ?? []).length === 0 && <p className="muted">По этому вопросу у банка пока нет данных для объяснения.</p>}
    {actions.length > 0 && (
      <div className="helper-actions">
        {actions.map((a) => (
          <button key={a.id} type="button" className="btn btn-quiet btn-sm" onClick={() => open(a.kind, a.target_id)}>
            {a.label}
          </button>
        ))}
      </div>
    )}
    {prompt.mode === "QUESTION" && (response.clarify_targets ?? []).map(target =>
      <button className="btn btn-secondary btn-sm" type="button" key={target.id} disabled={busy || !target.id}
        onClick={() => onClarify(target.id!, target.label ?? "Уточнить вопрос")}>{target.label}</button>)}
    {audience === "analyst" && !!response.evidence?.length && <details><summary>На чём основан ответ</summary>
      <ul>{response.evidence.map(item => <li key={item.id}>{item.label ?? item.source_ref}{item.period_from && ` · ${item.period_from} — ${item.period_to ?? ""}`}</li>)}</ul>
    </details>}
    {audience === "analyst" && <p className="helper-source">{response.source === "RESPONSE_SOURCE_MODEL" ? "Ответ помощника" : "Ответ по шаблону банка"}</p>}
  </>;
}

export function HelpPanel({ applicationId, audience, modes, onOpenProfile, dialog }: Props) {
  const [turns, setTurns] = useState<Turn[]>([]);
  const lastRevision = useRef<string | undefined>(undefined);
  useEffect(() => {setTurns([]); setQuestion(""); lastRevision.current = undefined;}, [applicationId, audience]);
  const [question, setQuestion] = useState("");
  const [detail, setDetail] = useState<Prompt["detail"]>(audience === "client" ? "CONCISE" : "DETAILED");
  const [picker, setPicker] = useState<{ mode: Mode; context: HelpContext; ids: string[] } | null>(null);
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

  const params = { path: { application_id: applicationId } };
  const context = () => call(assessmentApi.GET(path, { params }));

  async function send(prompt: Prompt, initialContext?: HelpContext, retryId?: number) {
    const id = retryId ?? ++nextId.current;
    function update(reply: Reply) {
      setTurns(previous => previous.map(turn => turn.id === id ? { ...turn, reply } : turn));
    }
    if (retryId === undefined) {
      following.current = true;
      log.current?.scrollIntoView({ block: "nearest", behavior: "instant" });
      setTurns(previous => [...previous, { id, prompt, reply: { status: "pending" } }]);
    } else {
      update({ status: "pending" });
    }

    async function post(c: HelpContext) {
      if (c.catalog_version !== "smart-credit-help-v1" || !c.context_id || !c.source_revision) {
        throw new ApiError(409, "Версия данных помощника изменилась. Обновите страницу.");
      }
      const rule = modeTargets[prompt.mode];
      const targets = (c.targets ?? []).filter(t => t.id && (!rule || t.kind === rule.kind));
      if (rule && targets.length < rule.min) throw new ApiError(422, rule.missing);
      if (prompt.targets?.some(selected => !targets.some(t => t.id === selected))) {
        if (rule) setPicker({ mode: prompt.mode, context: c, ids: [] });
        throw new ApiError(409, "Данные заявки изменились. Выберите актуальные сведения.");
      }
      const history = lastRevision.current === c.source_revision ? turns.filter(t => t.reply.status === "answered").slice(-3).flatMap(t => [
        {role:"user" as const,text:limitCodePoints(t.prompt.question ?? t.prompt.label,1000)},
        {role:"assistant" as const,text:limitCodePoints(t.reply.status === "answered" ? (t.reply.response.blocks ?? []).flatMap(b => (b.items ?? []).map(i => i.text ?? "")).join("\n") : "",1000)},
      ]).filter(m => m.text.trim()) : [];
      const observations = (c.interface_context?.fields ?? []).flatMap(field => {
        const domId = field.id === "purpose" ? "draft-purpose" : field.id;
        const control = domId ? document.getElementById(domId) : null;
        if (!(control instanceof HTMLInputElement || control instanceof HTMLSelectElement || control instanceof HTMLTextAreaElement) || !field.id) return [];
        const value = control instanceof HTMLSelectElement ? control.selectedOptions[0]?.text ?? control.value : control.value;
        const error = control.getAttribute("aria-invalid") === "true" ? (control.getAttribute("aria-describedby") ?? "").split(" ").map(id => document.getElementById(id)?.textContent ?? "").join(" ") : "";
        return [{field_id:field.id,value:limitCodePoints(value,300),error:limitCodePoints(error,300)}];
      }).slice(0,20);
      lastRevision.current = c.source_revision;
      return call(assessmentApi.POST(path, {
        params, body: { context_id: c.context_id, source_revision: c.source_revision, catalog_version: c.catalog_version,
          untrusted_screen:{screen_id:audience === "analyst" ? "ANALYST_CASE" : "APPLICATION_DETAILS",source_revision:c.source_revision!,fields:observations},
          untrusted_history:history,
          mode: prompt.mode, detail: prompt.detail, target_ids: prompt.targets ?? [], ...(prompt.question ? { question: prompt.question } : {}) },
      }));
    }
    try {
      let response;
      try {
        response = await post(initialContext ?? await context());
      } catch (error) {
        if (!(error instanceof ApiError && error.code === "CONTEXT_STALE")) throw error;
        response = await post(await context());
      }
      update({ status: "answered", response });
    } catch (error) {
      update({ status: "failed", message: errorMessage(error) });
    }
  }

  function ask(prompt: Prompt, initialContext?: HelpContext, retryId?: number) {
    void act.run(async () => {
      setPicker(null);
      const rule = modeTargets[prompt.mode];
      if (rule && !prompt.targets) {
        const current = await context();
        const targets = (current.targets ?? []).filter(t => t.id && t.kind === rule.kind);
        if (targets.length < rule.min) throw new ApiError(422, rule.missing);
        if (targets.length) {
          setPicker({ mode: prompt.mode, context: current, ids: targets.length === rule.min ? targets.map(t => t.id!) : [] });
          return;
        }
        await send({ ...prompt, targets: [] }, current);
        return;
      }
      await send(prompt, initialContext, retryId);
    });
  }

  const rule = picker ? modeTargets[picker.mode] : undefined;
  return (
    <section className="panel helper" aria-labelledby={`helper-${audience}`}>
      <div className="helper-toolbar">
        <div className="helper-head">
          <h2 id={`helper-${audience}`}>Помощник</h2>
          {!dialog && <p className="muted">Объясняет расчёты и решения банка по этой заявке.</p>}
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
          <p>Что вы хотите узнать о заявке?</p></div>}
        {turns.map(({ id, prompt, reply }) => <Fragment key={id}>
          <div className="helper-bubble helper-own"><span className="helper-sender">Вы</span><p>{prompt.label}</p></div>
          <div className="helper-bubble"><span className="helper-sender">Помощник</span>
            {reply.status === "pending" && <p className="muted">Готовлю ответ…</p>}
            {reply.status === "failed" && <><p>{reply.message}</p>
              <button type="button" className="btn btn-secondary btn-sm" disabled={act.busy}
                onClick={() => ask(prompt, undefined, id)}>Повторить</button></>}
            {reply.status === "answered" && <Answer audience={audience} response={reply.response} prompt={prompt} busy={act.busy} onOpenProfile={onOpenProfile}
              onNavigate={dialog?.onClose}
              onClarify={(target, label) => ask({ ...prompt, label, targets: [target] })} />}
          </div>
        </Fragment>)}
      </div>
      <div className="helper-modes" role="group" aria-label="Что объяснить">
        {modes.map(({ mode, label }) => (
          <button key={mode} type="button" className={`chip${picker?.mode === mode ? " chip-on" : ""}`} disabled={act.busy}
            onClick={() => ask({ mode, label, detail })}>{label}</button>
        ))}
      </div>
      <ErrorNote error={act.error} />
      {picker && rule && <fieldset className="sub-form">
        <legend>{modes.find(m => m.mode === picker.mode)?.label}</legend>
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
            const topic = modes.find(m => m.mode === picker.mode)!.label;
            const labels = picker.context.targets?.filter(t => t.id && picker.ids.includes(t.id)).map(t => t.label).filter(Boolean) ?? [];
            ask({ mode: picker.mode, label: [topic, ...labels].join(" · "), detail, targets: picker.ids }, picker.context);
          }}>Получить объяснение</button>
      </fieldset>}
      <form className="helper-question" onSubmit={event => {
        event.preventDefault();
        const text = question.trim();
        if (act.busy || !text || !isBoundedText(question, QUESTION_MAX_LENGTH)) return;
        ask({ mode: "QUESTION", label: text, question: text, detail });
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
