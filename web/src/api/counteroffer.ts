import { useCallback, useEffect, useRef, useState } from "react";
import { useAction } from "../components/ui";
import { etag, usePolling, uuid } from "../lib/util";
import { ApiError } from "./problem";

export function useCounterofferRead<T>(fetchReview: (signal: AbortSignal) => Promise<T>, poll: boolean, refreshKey?: string) {
  const [state, setState] = useState<{ data?: T; error?: unknown; missing?: boolean; checkedKey?: string }>({});
  const active = useRef<AbortController | null>(null);
  const reload = useCallback(async () => {
    active.current?.abort();
    const request = new AbortController();
    active.current = request;
    try {
      const data = await fetchReview(request.signal);
      if (!request.signal.aborted) setState({ data, checkedKey: refreshKey });
    } catch (error) {
      if (request.signal.aborted) return;
      if (error instanceof ApiError && error.status === 404) setState({ missing: true, checkedKey: refreshKey });
      else if (error instanceof ApiError && (error.status === 401 || error.status === 403)) setState({ error, checkedKey: refreshKey });
      else setState(previous => ({ data: previous.data, error, checkedKey: refreshKey }));
    }
  }, [fetchReview, refreshKey]);
  useEffect(() => {
    void reload();
    return () => active.current?.abort();
  }, [reload]);
  usePolling(reload, 3000, poll);
  return { data: state.data, error: state.error, missing: state.checkedKey === refreshKey && state.missing, reload };
}

type Attempt<T> = { body: T; version: number; key: string };
type CommandHeaders = { "Idempotency-Key": string; "If-Match": string };

export function useCounterofferCommand<T, R>(
  submit: (body: T, header: CommandHeaders) => Promise<R>,
  onAccepted: (result: R) => void,
  onRejected: (error: ApiError) => Promise<void>,
) {
  const [attempt, setAttempt] = useState<Attempt<T> | null>(null);
  const action = useAction();
  const { setError } = action;
  const clearAttempt = useCallback(() => { setAttempt(null); setError(null); }, [setError]);

  function send(next: Attempt<T>) {
    return action.run(async () => {
      setAttempt(next);
      let result: R;
      try {
        result = await submit(next.body, { "Idempotency-Key": next.key, "If-Match": etag(next.version) });
      } catch (error) {
        if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
          setAttempt(null);
          await onRejected(error);
        }
        throw error;
      }
      setAttempt(null);
      onAccepted(result);
    });
  }

  return {
    busy: action.busy,
    error: action.error,
    attempt,
    clearAttempt,
    start: (body: T, version: number) => send({ body, version, key: uuid() }),
    retry: () => { if (attempt) void send(attempt); },
  };
}
