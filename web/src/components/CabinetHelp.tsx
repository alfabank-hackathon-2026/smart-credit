import { Fragment, useEffect, useId, useRef, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { assessmentApi, isMock } from "../api/http";
import { ApiError, call, errorMessage } from "../api/problem";
import { cabinetAnswer, cabinetAnswers, type CabinetAnswer, type CabinetLink } from "../assistant/cabinetHelp";
import { guideForPage, publicAnswer, publicQuestions, type PublicHelpPage } from "../assistant/pageHelp";
import { cabinetCases } from "../assistant/cabinetCases";
import { useCabinetQuestion, type CabinetQuestion } from "../assistant/cabinetQuestion";
import { useSession } from "../auth/session";
import { AssistantTyping, useTypingTurn } from "./AssistantTyping";
import { AssistantComposer } from "./AssistantComposer";
import { useAction } from "./ui";

interface Props {
  open: boolean;
  onClose: () => void;
  navigation: readonly CabinetLink[];
  publicPage?: PublicHelpPage;
}

type Choices = Awaited<ReturnType<typeof cabinetCases>>;
type Turn = { prompt: string; answers: CabinetAnswer[]; working?: boolean; error?: string; caseQuestion?: string; choices?: Choices };

export function CabinetHelp({ open, onClose, navigation, publicPage }: Props) {
  const { user } = useSession();
  const { pathname } = useLocation();
  const handoff = useCabinetQuestion();
  const [question, setQuestion] = useState("");
  const [turns, setTurns] = useState<Turn[]>([]);
  const requests = useRef<AbortController | null>(null);
  const log = useRef<HTMLDivElement>(null);
  const heading = useId();
  const act = useAction();
  const typing = useTypingTurn();
  const busy = act.busy || typing.turn !== null;
  useEffect(() => () => requests.current?.abort(), []);
  useEffect(() => {
    if (open || !requests.current) return;
    requests.current.abort();
    setTurns(previous => previous.map(turn => turn.working ? { ...turn, working: false, error: "Запрос остановлен." } : turn));
  }, [open]);
  useEffect(() => {
    if (log.current) log.current.scrollTop = log.current.scrollHeight;
  }, [turns, typing.turn]);
  if (!publicPage && !user) return null;
  const role = publicPage ? undefined : user?.role;
  const guide = role ? guideForPage(pathname, isMock) : undefined;
  const homeQuestion = role === "CLIENT" ? "Где найти мои заявки?" :
    role === "AGENT" ? "Где найти дела агентства?" : "Где найти очередь дел?";
  const suggestions = publicPage ? publicQuestions(publicPage) : guide ? [guide.question, homeQuestion] :
    [homeQuestion, role === "AGENT" ? "Где посмотреть начисления?" : "Где проверить документы?"];
  const home = navigation[0];
  const endpoint = role === "CLIENT" ? "/client/help" : role === "AGENT" ? "/agent/help" : "/backoffice/help";

  function update(index: number, changes: Partial<Turn>) {
    setTurns(previous => previous.map((turn, i) => i === index ? { ...turn, ...changes } : turn));
  }

  function failed(index: number, error: unknown) {
    typing.stop();
    if (error instanceof ApiError && (error.status === 401 || error.status === 403)) {
      setTurns([{ prompt: "", answers: [{ text: "Доступ к кабинету изменился." }] }]);
      setQuestion("");
    } else {
      update(index, { working: false, error: errorMessage(error) });
    }
  }

  function openCase(id: string, incoming: CabinetQuestion) {
    const path = role === "CLIENT" ? "/cabinet/applications/" : "/bank/cases/";
    handoff?.open(path + id, incoming);
  }

  async function chooseCase(index: number, incoming: CabinetQuestion, signal: AbortSignal, previous?: Choices) {
    if (!role) return;
    const page = await cabinetCases(role, signal, previous?.cursor ?? undefined);
    if (signal.aborted) return;
    if (!previous && !page.cursor && page.items.length === 1) {
      openCase(page.items[0].id, incoming);
      return;
    }
    const items = [...(previous?.items ?? [])];
    for (const item of page.items) if (!items.some(row => row.id === item.id)) items.push(item);
    if (!items.length && !page.cursor) {
      update(index, { working: false, caseQuestion: undefined, answers: [...incoming.answers, { text: "В кабинете пока нет доступных заявок." }] });
    } else {
      update(index, { working: false, choices: { items, cursor: page.cursor }, caseQuestion: incoming.question });
    }
  }

  function ask(prompt: string, retryIndex?: number) {
    const label = prompt.trim();
    if (!label) return;
    const localText = publicPage ? publicAnswer(label, publicPage) : label === guide?.question ? guide.answer : undefined;
    const index = retryIndex ?? turns.length;
    if (localText) {
      const link = publicPage === "recovery" ? { to: "/login", label: "Перейти ко входу" } : undefined;
      typing.start(index);
      setTurns(previous => [...previous, { prompt: label, answers: [{ text: localText, link }] }]);
      return;
    }
    if (!role) return;
    void act.run(async () => {
      const request = new AbortController();
      requests.current = request;
      typing.start(index);
      if (retryIndex === undefined) {
        setTurns(previous => [...previous, { prompt: label, answers: [], working: true }]);
      } else {
        update(index, { working: true, error: undefined });
      }
      try {
        if (isMock) {
          update(index, { answers: cabinetAnswers(role, pathname, navigation, true, label), working: false });
          return;
        }
        const { parts } = await call(assessmentApi.POST(endpoint, { body: { question: label }, signal: request.signal }));
        if (request.signal.aborted) return;
        if (!Array.isArray(parts) || !parts.length) throw new ApiError(502, "Помощник вернул пустой ответ. Повторите вопрос.");
        const answers: CabinetAnswer[] = [];
        const scoped: string[] = [];
        for (const part of parts) {
          const navigational = /(?:где (?:найти|посмотреть|проверить|открыть|находится)|как (?:открыть|найти|перейти)|в каком разделе|перейди(?:те)? в)/iu.test(part.question);
          const nav = navigational || part.kind === "outside" ? cabinetAnswer(role, pathname, navigation, false, part.question) : undefined;
          if (nav?.link && (part.kind === "outside" || part.kind === "application")) {
            answers.push(nav);
          } else if (part.kind === "application") {
            if (role === "AGENT") answers.push({ text: "Сведения по конкретному клиенту доступны в его сопровождении.", link: home });
            else scoped.push(part.question);
          } else if (part.kind === "outside") {
            answers.push({ text: part.text || nav?.text || "Могу помочь с заявкой или работой в кабинете." });
          } else {
            answers.push({ text: part.text, link: part.kind === "answer" ? nav?.link : undefined });
          }
        }
        if (!scoped.length) {
          update(index, { working: false, answers });
          return;
        }
        const caseQuestion = scoped.length === parts.length ? label : scoped.join("? ");
        update(index, { answers, caseQuestion });
        await chooseCase(index, { label, question: caseQuestion, answers }, request.signal);
      } catch (error) {
        if (!request.signal.aborted) failed(index, error);
      }
    });
  }

  function loadChoices(index: number, turn: Turn) {
    if (!turn.caseQuestion) return;
    const incoming = { label: turn.prompt, answers: turn.answers, question: turn.caseQuestion };
    void act.run(async () => {
      const request = new AbortController();
      requests.current = request;
      update(index, { error: undefined, working: true });
      try { await chooseCase(index, incoming, request.signal, turn.choices); }
      catch (error) { if (!request.signal.aborted) failed(index, error); }
    });
  }

  return <section className="panel helper" aria-labelledby={heading}>
    <div className="helper-toolbar">
      <div className="helper-head"><h2 id={heading}>Помощник</h2></div>
      <button type="button" className="btn btn-quiet case-help-close" aria-label="Закрыть" onClick={onClose}>×</button>
    </div>
    <div ref={log} className="helper-log" role="log" aria-label="Переписка с помощником" tabIndex={0}>
      {turns.length === 0 && <div className="helper-bubble"><span className="helper-sender">Помощник</span>
        <p>{publicPage ? "Чем помочь со входом?" : "Что вы хотите узнать?"}</p></div>}
      {turns.map((turn, index) => <Fragment key={index}>
        {turn.prompt && <div className="helper-bubble helper-own"><span className="helper-sender">Вы</span><p>{turn.prompt}</p></div>}
        <div className="helper-bubble"><span className="helper-sender">Помощник</span>
          {(turn.working || typing.turn === index) && !turn.error && <AssistantTyping />}
          <div className="helper-reply-body" hidden={typing.turn === index && !turn.error}>
            {turn.answers.map((answer, i) => <Fragment key={i}><p>{answer.text}</p>
              {answer.link && <Link className="helper-field-link" to={answer.link.to} onClick={onClose}>{answer.link.label}</Link>}
            </Fragment>)}
            {turn.choices && turn.caseQuestion && <label>По какой заявке посмотреть сведения?
              <select value="" disabled={busy} onChange={event => {
                const choice = turn.choices?.items.find(row => row.id === event.target.value);
                if (choice && turn.caseQuestion) openCase(choice.id, { label: turn.prompt, question: turn.caseQuestion, answers: turn.answers });
              }}>
                <option value="" disabled>Выберите заявку</option>
                {turn.choices.items.map(row => <option key={row.id} value={row.id}>{row.label}</option>)}
              </select>
            </label>}
            {turn.choices?.cursor && !turn.error && <button className="btn btn-quiet btn-sm" disabled={busy} type="button" onClick={() => loadChoices(index, turn)}>Показать ещё заявки</button>}
          </div>
          {turn.error && <><p role="alert">{turn.error}</p><button type="button" className="btn btn-secondary btn-sm" disabled={busy}
            onClick={() => turn.caseQuestion ? loadChoices(index, turn) : ask(turn.prompt, index)}>Повторить</button></>}
        </div>
      </Fragment>)}
    </div>
    <AssistantComposer draft={question} onDraftChange={setQuestion} onAsk={ask} busy={busy}
      placeholder={publicPage ? "Вопрос о входе" : "Вопрос о кабинете"} suggestions={suggestions} />
  </section>;
}
