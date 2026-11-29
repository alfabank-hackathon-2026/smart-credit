import { trackScenarioAction } from "../demo/scenarios";
import { cloneElement, Component, isValidElement, useEffect, useId, useRef, useState, type ComponentPropsWithoutRef, type ReactNode } from "react";
import { errorMessage } from "../api/problem";
import type { Tone } from "../lib/labels";

export function Archive({ label, children }: { label: string; children: ReactNode }) {
  return <details className="archive">
    <summary>{label}</summary>
    <div className="archive-items">{children}</div>
  </details>;
}

export function Badge({ tone, children }: { tone: Tone; children: ReactNode }) {
  return <span className={`badge badge-${tone}`}>{children}</span>;
}

export function ErrorNote({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null;
  return (
    <div className="note note-danger" role="alert">
      <span>{errorMessage(error)}</span>
      {onRetry && (
        <button type="button" className="btn btn-quiet btn-sm" onClick={onRetry}>
          Повторить
        </button>
      )}
    </div>
  );
}

export function Loading({ label = "Загружаем…" }: { label?: string }) {
  return (
    <div className="loading" role="status">
      <span className="spinner" aria-hidden />
      {label}
    </div>
  );
}

export function Select(props: ComponentPropsWithoutRef<"select">) {
  return <span className="select-control"><select {...props} /></span>;
}

export function Field({
  label,
  hint,
  error,
  children,
  htmlFor,
  group,
}: {
  label: string;
  hint?: ReactNode;
  error?: string | null;
  children: ReactNode;
  htmlFor?: string;
  group?: boolean;
}) {
  const generatedId = useId();
  const noteId = htmlFor ? `${htmlFor}-note` : generatedId;
  const note = error ? (
    <p id={noteId} className="field-error">
      {error}
    </p>
  ) : hint ? (
    <p id={noteId} className="field-hint">
      {hint}
    </p>
  ) : null;
  const control =
    !group && isValidElement<{ "aria-describedby"?: string; "aria-invalid"?: boolean | "true" | "false" }>(children)
      ? cloneElement(children, {
          "aria-describedby": [children.props["aria-describedby"], note && noteId].filter(Boolean).join(" ") || undefined,
          "aria-invalid": error ? true : children.props["aria-invalid"],
        })
      : children;
  if (group) {
    return (
      <fieldset className={`field group${error ? " field-invalid" : ""}`} aria-describedby={note ? noteId : undefined} aria-invalid={error ? true : undefined}>
        <legend>{label}</legend>
        {control}
        {note}
      </fieldset>
    );
  }
  return (
    <div className={`field${error ? " field-invalid" : ""}`}>
      <label htmlFor={htmlFor}>{label}</label>
      {control}
      {note}
    </div>
  );
}

type ChoiceProps<T extends string> = {
  name: string;
  options: { value: T; label: ReactNode; hint?: ReactNode; disabled?: boolean }[];
  value: T | null | undefined;
  onChange: (value: T) => void;
  className: string;
  optionClassName: (value: T, checked: boolean) => string;
};

export function Choices<T extends string>({ name, options, value, onChange, className, optionClassName }: ChoiceProps<T>) {
  return (
    <div className={className}>
      {options.map((o) => (
        <label key={o.value} className={`choice ${optionClassName(o.value, value === o.value)}`}>
          <input type="radio" name={name} value={o.value} checked={value === o.value} disabled={o.disabled} onChange={() => onChange(o.value)} />
          {typeof o.label === "string" ? <strong>{o.label}</strong> : o.label}
          {o.hint && <span>{o.hint}</span>}
        </label>
      ))}
    </div>
  );
}

export function useTitle(title: string | undefined) {
  useEffect(() => {
    if (title) document.title = `${title} — Кредитный кабинет`;
  }, [title]);
}

type BoundaryState = { error: Error | null };

export class ErrorBoundary extends Component<{ children: ReactNode }, BoundaryState> {
  state: BoundaryState = { error: null };

  static getDerivedStateFromError(error: Error): BoundaryState {
    return { error };
  }

  render() {
    if (!this.state.error) return this.props.children;
    return (
      <div className="crash panel" role="alert">
        <h1>Экран не открылся</h1>
        <p>Обновите страницу. Несохранённые изменения могут быть потеряны; если ошибка повторится, вернитесь на главную.</p>
        <div className="form-actions">
          <button type="button" className="btn btn-primary" onClick={() => window.location.reload()}>
            Обновить страницу
          </button>
          <a className="btn btn-secondary" href="/">
            На главную
          </a>
        </div>
      </div>
    );
  }
}

export function Dl({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="dl">
      {items.map(([term, value]) => (
        <div key={term}>
          <dt>{term}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  );
}

export function useAction() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const active = useRef(false);
  async function run<T>(fn: () => Promise<T>): Promise<T | undefined> {
    if (active.current) return undefined;
    active.current = true;
    setBusy(true);
    setError(null);
    try {
      return await trackScenarioAction(fn());
    } catch (e) {
      setError(e);
      return undefined;
    } finally {
      active.current = false;
      setBusy(false);
    }
  }
  return { busy, error, setError, run };
}

export function useNow(intervalMs = 30000) {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(id);
  }, [intervalMs]);
  return now;
}
