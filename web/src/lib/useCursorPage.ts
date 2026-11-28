import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, assertPage } from "../api/problem";

type CursorPage = { items: unknown[]; next_cursor?: string | null };
type PagePosition = { number: number; cursor?: string; previousCursor?: string };

export function useCursorPage<P extends CursorPage>(
  fetchPage: (cursor: string | undefined, signal: AbortSignal) => Promise<P>,
  keyOf: (item: P["items"][number]) => string,
  mode: "append" | "replace" = "append",
) {
  const [page, setPage] = useState<P | null>(null);
  const [position, setPosition] = useState<PagePosition>({ number: 1 });
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState<{ error: unknown; cursor?: string } | null>(null);
  const pending = useRef<AbortController | null>(null);
  const cursors = useRef(new Set<string>());

  const load = useCallback(async (cursor?: string) => {
    pending.current?.abort();
    const request = new AbortController();
    pending.current = request;
    setLoading(true);
    setFailure(null);
    try {
      let next: P;
      try {
        next = assertPage(await fetchPage(cursor, request.signal));
      } catch (error) {
        if (!cursor || request.signal.aborted || !(error instanceof ApiError && error.status === 409)) throw error;
        cursor = undefined;
        next = assertPage(await fetchPage(cursor, request.signal));
      }
      if (request.signal.aborted) return;
      let history = cursor ? cursors.current : new Set<string>();
      if (mode === "replace" && cursor && history.has(cursor)) {
        const visited = [...history];
        history = new Set(visited.slice(0, visited.indexOf(cursor)));
      }
      if (next.next_cursor && (next.next_cursor === cursor || history.has(next.next_cursor))) {
        throw new ApiError(502, "Не удалось загрузить продолжение списка.");
      }
      const previousCursor = mode === "replace" ? [...history].at(-1) : undefined;
      if (cursor) history.add(cursor);
      cursors.current = history;
      if (mode === "replace") setPosition({ number: history.size + 1, cursor, previousCursor });
      setPage(previous => {
        if (mode === "replace" || !cursor || !previous) return next;
        const merged = new Map<string, P["items"][number]>();
        for (const item of [...previous.items, ...next.items]) merged.set(keyOf(item), item);
        return { ...next, items: Array.from(merged.values()) };
      });
    } catch (error) {
      if (request.signal.aborted) return;
      const unavailable = error instanceof ApiError && [401, 403, 404].includes(error.status);
      if (unavailable) setPage(null);
      setFailure({ error, cursor: unavailable ? undefined : cursor });
    } finally {
      if (!request.signal.aborted) setLoading(false);
    }
  }, [fetchPage, keyOf, mode]);

  useEffect(() => {
    setPage(null);
    setPosition({ number: 1 });
    void load();
    return () => pending.current?.abort();
  }, [load]);

  return { page, position, loading, failure, load };
}
