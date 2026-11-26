import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, assertPage } from "../api/problem";

type CursorPage = { items: unknown[]; next_cursor?: string | null };

export function useCursorPage<P extends CursorPage>(
  fetchPage: (cursor: string | undefined, signal: AbortSignal) => Promise<P>,
  keyOf: (item: P["items"][number]) => string,
) {
  const [page, setPage] = useState<P | null>(null);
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
      if (!cursor) cursors.current.clear();
      if (next.next_cursor && (next.next_cursor === cursor || cursors.current.has(next.next_cursor))) {
        throw new ApiError(502, "Не удалось загрузить продолжение списка.");
      }
      if (cursor) cursors.current.add(cursor);
      setPage(previous => {
        if (!cursor || !previous) return next;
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
  }, [fetchPage, keyOf]);

  useEffect(() => {
    setPage(null);
    void load();
    return () => pending.current?.abort();
  }, [load]);

  return { page, loading, failure, load };
}
