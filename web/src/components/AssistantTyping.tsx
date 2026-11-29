import { useEffect, useRef, useState } from "react";

const typingDurationMs = 2500;

export function useTypingTurn() {
  const [turn, setTurn] = useState<number | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  function start(id: number) {
    window.clearTimeout(timer.current);
    setTurn(id);
    timer.current = window.setTimeout(() => setTurn(null), typingDurationMs);
  }

  function stop() {
    window.clearTimeout(timer.current);
    setTurn(null);
  }

  return { turn, start, stop };
}

export function AssistantTyping() {
  return <span className="assistant-typing">
    <span className="visually-hidden">Помощник печатает…</span>
    <span aria-hidden="true" /><span aria-hidden="true" /><span aria-hidden="true" />
  </span>;
}
