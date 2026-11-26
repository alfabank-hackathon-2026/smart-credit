import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError } from "../../api/problem";
import { useAction } from "../../components/ui";
import { appendPage, usePolling } from "../../lib/util";

export function useBankPages<T extends { id: string }>(
  fetchPage: (cursor?: string) => Promise<{ items: T[]; next_cursor?: string | null }>,
  interval: number,
  revision?: number,
) {
  const [items, setItems] = useState<T[] | null>(null);
  const [cursor, setCursor] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const loadedPages = useRef(1);
  const cursors = useRef(new Set<string>());
  const [pollInterval, setPollInterval] = useState(interval);
  const requestVersion = useRef(0);
  const loadingMore = useRef(false);
  const refreshAfterMore = useRef(false);
  const pager = useAction();

  const load = useCallback(async () => {
    if (loadingMore.current) { refreshAfterMore.current = true; return; }
    const request = ++requestVersion.current;
    try {
      let page = await fetchPage();
      let fresh = page.items;
      const visited = new Set<string>();
      for (let loaded = 1; loaded < loadedPages.current && page.next_cursor && request === requestVersion.current; loaded += 1) {
        visited.add(page.next_cursor);
        page = await fetchPage(page.next_cursor);
        if (page.next_cursor && visited.has(page.next_cursor)) throw new ApiError(502, "Сервер повторил страницу списка.");
        fresh = appendPage(fresh, page.items);
      }
      if (request !== requestVersion.current) return;
      cursors.current = visited;
      setItems(fresh);
      setCursor(page.next_cursor ?? null);
      setError(null);
    } catch (e) {
      if (request === requestVersion.current) setError(e);
    }
  }, [fetchPage]);

  useEffect(() => {
    void load();
    return () => { requestVersion.current += 1; };
  }, [load, revision]);
  usePolling(load, pollInterval, interval > 0);

  function more() {
    if (!cursor || loadingMore.current) return;
    loadingMore.current = true;
    requestVersion.current += 1;
    void pager.run(async () => {
      const page = await fetchPage(cursor);
      if (page.next_cursor === cursor || (page.next_cursor && cursors.current.has(page.next_cursor))) throw new ApiError(502, "Сервер повторил страницу списка.");
      cursors.current.add(cursor);
      loadedPages.current += 1;
      setPollInterval(Math.min(60_000, interval * loadedPages.current));
      setItems((prev) => appendPage(prev, page.items));
      setCursor(page.next_cursor ?? null);
    }).finally(() => {
      loadingMore.current = false;
      if (refreshAfterMore.current) {
        refreshAfterMore.current = false;
        void load();
      }
    });
  }

  return { items, cursor, error, load, pager, more, pollInterval };
}
