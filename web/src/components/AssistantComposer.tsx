import { useId } from "react";
import { isBoundedText, limitCodePoints } from "../lib/applicationValidation";

const questionLimit = 1000;

interface Props {
  draft: string;
  onDraftChange: (value: string) => void;
  onAsk: (question: string) => void;
  suggestions: readonly string[];
  placeholder: string;
  busy: boolean;
}

export function AssistantComposer({ draft, onDraftChange, onAsk, suggestions, placeholder, busy }: Props) {
  const inputId = useId();
  return <div className="assistant-composer">
    {suggestions.length > 0 && <div className="assistant-quick-replies" role="group" aria-label="Быстрые вопросы">
      {suggestions.map(text => <button key={text} type="button" disabled={busy} onClick={() => onAsk(text)}>{text}</button>)}
    </div>}
    <form className="helper-question" onSubmit={event => {
      event.preventDefault();
      if (busy || !draft.trim() || !isBoundedText(draft, questionLimit)) return;
      onAsk(draft.trim());
      onDraftChange("");
    }}>
      <label className="visually-hidden" htmlFor={inputId}>Свой вопрос</label>
      <input id={inputId} placeholder={placeholder} value={draft} maxLength={2 * questionLimit}
        onChange={event => onDraftChange(limitCodePoints(event.target.value, questionLimit))} />
      <button type="submit" className="btn btn-primary assistant-send" aria-label="Отправить" disabled={busy || !draft.trim()}>
        <span aria-hidden="true">↑</span>
      </button>
    </form>
  </div>;
}
