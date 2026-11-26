import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { bankApi } from "../../api/http";
import { assertPage, call } from "../../api/problem";
import type { BankStatus, CaseListItem, Product } from "../../api/types";
import { useSession } from "../../auth/session";
import { Select, Badge, ErrorNote, Loading, useAction, useTitle } from "../../components/ui";
import { age, money, caseNumber, shortId } from "../../lib/format";
import { bankStatusLabel, bankStatusTone } from "../../lib/labels";
import { appendPage, isUuid, usePolling } from "../../lib/util";
import { productName } from "../../lib/presentation";
import { QueueSummary, isStale } from "./QueueSummary";
import "./bank.css";

const statuses = Object.keys(bankStatusLabel) as BankStatus[];

export function QueuePage() {
  const { user } = useSession();
  const [params, setParams] = useSearchParams();
  const status = statuses.find((value) => value === params.get("status"));
  const assigneeParam = params.get("assignee") ?? "";
  const assignedToAnalyst = isUuid(assigneeParam);
  const assignee = assignedToAnalyst || assigneeParam === "me" || assigneeParam === "unassigned" ? assigneeParam : undefined;
  const productParam = params.get("product_id") ?? "";
  const productId = isUuid(productParam) ? productParam : undefined;
  const stale = status === "MANUAL_REVIEW" && params.get("waiting") === "day";
  const [all, setAll] = useState<{ items: CaseListItem[]; partial: boolean } | null>(null);
  const [overviewOpen, setOverviewOpen] = useState(false);
  const [overviewError, setOverviewError] = useState<unknown>(null);
  const [products, setProducts] = useState<Product[] | null>(null);
  const [productError, setProductError] = useState<unknown>(null);
  useTitle("Очередь дел");

  const loadOverview = useCallback(async () => {
    try {
      const overview = assertPage(await call(bankApi.GET("/backoffice/applications", { params: { query: { limit: 100 } } })));
      setAll({ items: overview.items, partial: !!overview.next_cursor });
      setOverviewError(null);
    } catch (error) {
      setOverviewError(error);
    }
  }, []);
  useEffect(() => { if (overviewOpen) void loadOverview(); }, [overviewOpen, loadOverview]);
  usePolling(loadOverview, 30_000, overviewOpen);

  const loadProducts = useCallback(async () => {
    try {
      const { items } = await call(bankApi.GET("/backoffice/products"));
      setProducts(items);
      setProductError(null);
    } catch (error) {
      setProductError(error);
    }
  }, []);
  useEffect(() => void loadProducts(), [loadProducts]);

  function filter(key: string, value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    if (key === "status") next.delete("waiting");
    setParams(next);
  }

  return (
    <>
      <div className="page-head">
        <h1>Очередь дел</h1>
      </div>
      <div className="filters bank-queue-filters">
        <label>
          Статус
          <Select value={status ?? ""} onChange={(e) => filter("status", e.target.value)}>
            <option value="">Все</option>
            {statuses.map((s) => (
              <option key={s} value={s}>
                {bankStatusLabel[s]}
              </option>
            ))}
          </Select>
        </label>
        <label>
          Исполнитель
          <Select value={assignee ?? ""} onChange={(e) => filter("assignee", e.target.value)}>
            <option value="">Все</option>
            <option value="me">Мои</option>
            <option value="unassigned">Свободные</option>
            {assignedToAnalyst && <option value={assigneeParam}>Выбранный аналитик</option>}
          </Select>
        </label>
        <label>
          Продукт
          <Select value={productId ?? ""} disabled={!products && !productId} onChange={(e) => filter("product_id", e.target.value)}>
            <option value="">Все продукты</option>
            {products?.map((product) => <option key={product.id} value={product.id}>{productName(product.name)}</option>)}
            {productId && !products?.some((product) => product.id === productId) && <option value={productId}>Выбранный продукт</option>}
          </Select>
        </label>
      </div>
      <ErrorNote error={productError} onRetry={loadProducts} />
      <details className="queue-overview" onToggle={(event) => setOverviewOpen(event.currentTarget.open)}>
        <summary>Сводка очереди</summary>
        {overviewOpen && (
          <>
            <ErrorNote error={overviewError} onRetry={loadOverview} />
            {!all && !overviewError && <Loading label="Загружаем сводку…" />}
            {all && <QueueSummary
              items={all.items}
              partial={all.partial}
              me={user?.id}
              onFilter={(f) => setParams({ ...(f.status ? { status: f.status } : {}), ...(f.assignee ? { assignee: f.assignee } : {}), ...(f.stale ? { waiting: "day" } : {}) })}
            />}
          </>
        )}
      </details>
      {stale && (
        <p className="note note-attention">
          Показаны дела на ручном разборе, которые ждут больше суток, — сначала самые старые.
          <button type="button" className="btn btn-quiet btn-sm" onClick={() => filter("waiting", "")}>
            Показать все
          </button>
        </p>
      )}
      <QueueResults key={JSON.stringify([status, assignee, productId])} status={status} assignee={assignee} productId={productId} stale={stale} me={user?.id} />
    </>
  );
}

function QueueResults({ status, assignee, productId, stale, me }: { status?: BankStatus; assignee?: string; productId?: string; stale: boolean; me?: string }) {
  const [items, setItems] = useState<CaseListItem[] | null>(null);
  const [cursor, setCursor] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const loadedPages = useRef(1);
  const [pollInterval, setPollInterval] = useState(8_000);
  const requestVersion = useRef(0);
  const loadingMore = useRef(false);
  const pager = useAction();

  const fetchPage = useCallback((cursor?: string) =>
    call(bankApi.GET("/backoffice/applications", { params: { query: { limit: 50, status, assignee, product_id: productId, cursor } } })).then(assertPage),
  [status, assignee, productId]);

  const load = useCallback(async () => {
    if (loadingMore.current) return;
    const request = ++requestVersion.current;
    try {
      let page = await fetchPage();
      let fresh = page.items;
      for (let loaded = 1; loaded < loadedPages.current && page.next_cursor && request === requestVersion.current; loaded += 1) {
        page = await fetchPage(page.next_cursor);
        fresh = appendPage(fresh, page.items);
      }
      if (request !== requestVersion.current) return;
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
  }, [load]);
  usePolling(load, pollInterval, true);

  function more() {
    if (!cursor || loadingMore.current) return;
    loadingMore.current = true;
    requestVersion.current += 1;
    void pager.run(async () => {
      const page = await fetchPage(cursor);
      loadedPages.current += 1;
      setPollInterval(Math.min(60_000, 8_000 * loadedPages.current));
      setItems((prev) => appendPage(prev, page.items));
      setCursor(page.next_cursor ?? null);
    }).finally(() => { loadingMore.current = false; });
  }

  const rows = items && stale ? items.filter((c) => isStale(c)).sort((a, b) => a.created_at.localeCompare(b.created_at)) : items;
  return (
    <>
      <ErrorNote error={error} onRetry={load} />
      <ErrorNote error={pager.error} onRetry={more} />
      {!items && !error && <Loading />}
      {rows && rows.length === 0 && <p className="empty panel">
        {stale && cursor ? "Среди загруженных дел нет тех, что ждут больше суток. Откройте следующую страницу." : "Под эти фильтры дел нет."}
      </p>}
      {items && <div className="form-actions"><button type="button" className="btn btn-secondary btn-sm" disabled={pager.busy} onClick={() => void load()}>Обновить очередь</button><span className="muted">Показано {rows?.length ?? 0}{cursor ? "; есть ещё дела" : ""}. Автообновление до {pollInterval / 1000} сек. при открытой вкладке.</span></div>}
      {rows && rows.length > 0 && (
        <div className="table-wrap panel">
          <table className="cases queue-cases" role="table" aria-label="Дела в очереди">
            <thead role="rowgroup">
              <tr role="row">
                <th scope="col" role="columnheader">Компания</th>
                <th scope="col" role="columnheader" className="num">Сумма</th>
                <th scope="col" role="columnheader">Этап</th>
                <th scope="col" role="columnheader">Исполнитель</th>
                <th scope="col" role="columnheader" className="num">В работе</th>
              </tr>
            </thead>
            <tbody role="rowgroup">
              {rows.map((c) => (
                <tr role="row" key={c.id} className={c.status === "MANUAL_REVIEW" ? "row-manual" : ""}>
                  <td role="cell">
                    <Link to={`/bank/cases/${c.id}`}>{c.company_name ?? `Дело ${shortId(c.id)}`}</Link>
                    <small>№ {caseNumber(c.id)}</small>
                  </td>
                  <td role="cell" className="num"><span className="queue-cell-label" aria-hidden="true">Сумма</span>{money(c.requested_amount)}</td>
                  <td role="cell">
                    <span className="queue-cell-label" aria-hidden="true">Этап</span>
                    <Badge tone={bankStatusTone[c.status]}>{bankStatusLabel[c.status]}</Badge>
                  </td>
                  <td role="cell"><span className="queue-cell-label" aria-hidden="true">Исполнитель</span>{!c.assignee_id ? <span className="muted">свободно</span> : c.assignee_id === me ? "вы" : "другой аналитик"}</td>
                  <td role="cell" className="num"><span className="queue-cell-label" aria-hidden="true">В работе</span>{age(c.created_at)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {cursor && (
        <button type="button" className="btn btn-secondary" disabled={pager.busy} onClick={more}>
          {pager.busy ? "Загружаем…" : "Показать ещё"}
        </button>
      )}
    </>
  );
}
