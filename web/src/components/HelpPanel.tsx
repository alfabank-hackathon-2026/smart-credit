import { useState } from "react";
import { assessmentApi } from "../api/http";
import { ApiError, call } from "../api/problem";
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
};

export function HelpPanel({ applicationId, audience, modes, onOpenProfile }: Props) {
  const [answer, setAnswer] = useState<{ mode: Mode; response: HelpResponse } | null>(null);
  const [question, setQuestion] = useState("");
  const [detail, setDetail] = useState<HelpSelectionRequest["detail"]>("DETAILED");
  const [picker, setPicker] = useState<{ mode: Mode; context: HelpContext; ids: string[] } | null>(null);
  const act = useAction();
  const path = audience === "client" ? "/client/applications/{application_id}/help" : "/backoffice/applications/{application_id}/help";

  async function context(): Promise<HelpContext> {
    return call(assessmentApi.GET(path, { params: { path: { application_id: applicationId } } }));
  }

  async function ask(mode: Mode, text?: string, selected?: string[], initialContext?: HelpContext) {
    if (act.busy) return;
    if (!initialContext) setPicker(null);
    setAnswer(null);
    const response = await act.run(async () => {
      const send = async (c: HelpContext) => {
        const rule = modeTargets[mode];
        const targets = (c.targets ?? []).filter(t => t.id && (!rule || t.kind === rule.kind));
        if (rule && targets.length < rule.min) throw new ApiError(422, rule.missing);
        if (rule && !selected && targets.length) {
          const ids = targets.length === rule.min ? targets.map(t => t.id!) : [];
          setPicker({ mode, context: c, ids });
          return;
        }
        if (selected?.some(id => !targets.some(t => t.id === id))) {
          if (rule) setPicker({ mode, context: c, ids: [] });
          throw new ApiError(409, "Данные заявки изменились. Выберите актуальные сведения.");
        }
        if (c.catalog_version !== "smart-credit-help-v1" || !c.context_id || !c.source_revision) {
          throw new ApiError(409, "Версия данных помощника изменилась. Обновите страницу.");
        }
        return call(assessmentApi.POST(path, {
          params: { path: { application_id: applicationId } },
          body: { context_id: c.context_id, source_revision: c.source_revision, catalog_version: c.catalog_version,
            mode, detail, target_ids: selected ?? [], ...(text ? { question: text } : {}) },
        }));
      };
      try {
        return await send(initialContext ?? await context());
      } catch (e) {
        if (e instanceof ApiError && e.code === "CONTEXT_STALE") return send(await context());
        throw e;
      }
    });
    if (response) {
      setPicker(null);
      setAnswer({ mode, response });
    }
  }

  function open(kind: string | undefined, id?: string) {
    if (kind === "ACTION_KIND_OPEN_PROFILE" && onOpenProfile) return onOpenProfile();
    const target = actionTarget(kind, id);
    if (target) {
      const behavior = window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth";
      const enclosing = target.closest("details");
      if (enclosing) enclosing.open = true;
      if (!target.hasAttribute("tabindex")) target.tabIndex = -1;
      target.focus({ preventScroll: true });
      target.scrollIntoView({ behavior, block: "start" });
    }
  }

  const response = answer?.response;
  const actions = (response?.actions ?? []).filter(a =>
    (a.kind === "ACTION_KIND_OPEN_PROFILE" && onOpenProfile) || actionTarget(a.kind, a.target_id) !== null);
  const rule = picker ? modeTargets[picker.mode] : undefined;
  return (
    <section className="panel helper" aria-labelledby={`helper-${audience}`}>
      <div className="helper-head">
        <h2 id={`helper-${audience}`}>Помощник</h2>
        <p className="muted">Объясняет уже рассчитанные банком данные. Не меняет решение и условия.</p>
      </div>
      <label>Подробность ответа<Select value={detail} disabled={act.busy} onChange={e => setDetail(e.target.value as HelpSelectionRequest["detail"])}>
        <option value="DETAILED">Подробно</option><option value="CONCISE">Кратко</option>
      </Select></label>
      <div className="helper-modes" role="group" aria-label="Что объяснить">
        {modes.map((m) => (
          <button key={m.mode} type="button" className={`chip${answer?.mode === m.mode ? " chip-on" : ""}`} disabled={act.busy} onClick={() => void ask(m.mode)}>
            {m.label}
          </button>
        ))}
      </div>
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
          onClick={() => void ask(picker.mode, undefined, picker.ids, picker.context)}>Получить объяснение</button>
      </fieldset>}
      <form
        className="helper-question"
        onSubmit={(e) => {
          e.preventDefault();
          if (question.trim() && isBoundedText(question, QUESTION_MAX_LENGTH)) void ask("QUESTION", question.trim());
        }}
      >
        <label className="visually-hidden" htmlFor={`helper-q-${audience}`}>
          Свой вопрос
        </label>
        <input id={`helper-q-${audience}`} placeholder={audience === "client" ? "Спросите о своей заявке, например: почему сумма меньше?" : "Вопрос по делу, например: что сильнее всего снижает сумму?"} maxLength={2 * QUESTION_MAX_LENGTH} value={question} onChange={(e) => setQuestion(limitCodePoints(e.target.value, QUESTION_MAX_LENGTH))} />
        <button className="btn btn-secondary btn-sm" disabled={act.busy || !question.trim() || !isBoundedText(question, QUESTION_MAX_LENGTH)}>
          Спросить
        </button>
      </form>
      <ErrorNote error={act.error} />
      {act.busy && (
        <p className="pending" role="status">
          <span className="spinner" aria-hidden />
          Помощник готовит ответ…
        </p>
      )}
      {response && !act.busy && (
        <div className="helper-answer" aria-live="polite">
          {tidyBlocks(response.blocks ?? []).map(({ block, title }, i) => (
            <div key={i} className="helper-block">
              {title && <h3>{title}</h3>}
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
          {answer?.mode === "QUESTION" && (response.clarify_targets ?? []).map(target =>
            <button className="btn btn-secondary btn-sm" type="button" key={target.id} disabled={!question.trim() || !target.id}
              onClick={() => void ask("QUESTION", question.trim(), [target.id!])}>{target.label}</button>)}
          {!!response.evidence?.length && <details><summary>На чём основан ответ</summary>
            <ul>{response.evidence.map(item => <li key={item.id}>{item.label ?? item.source_ref}{item.period_from && ` · ${item.period_from} — ${item.period_to ?? ""}`}</li>)}</ul>
          </details>}
          <p className="helper-source">{response.source === "RESPONSE_SOURCE_MODEL" ? "Ответ помощника" : "Ответ по шаблону банка"}</p>
        </div>
      )}
    </section>
  );
}
