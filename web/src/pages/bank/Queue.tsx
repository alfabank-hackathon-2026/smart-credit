import { useCallback, useEffect, useState } from "react";
import { Link, useLocation, useSearchParams } from "react-router-dom";
import { IntakeQueue } from "../partner/BankCollection";
import { bankApi } from "../../api/http";
import { assertPage, call } from "../../api/problem";
import type { BankStatus, Product } from "../../api/types";
import { useSession } from "../../auth/session";
import { Select, Badge, ErrorNote, Loading, useTitle } from "../../components/ui";
import { ActiveFilters } from "../../components/ActiveFilters";
import { age, money, date } from "../../lib/format";
import { bankStatusLabel, bankStatusTone } from "../../lib/labels";
import { isUuid } from "../../lib/util";
import { productName } from "../../lib/presentation";
import { useBankPages } from "./useBankPages";
import { QueueSummary, isStale } from "./QueueSummary";
import "./bank.css";

const statuses = Object.keys(bankStatusLabel) as BankStatus[];

export function QueuePage() {
  const { user } = useSession();
  const [params, setParams] = useSearchParams();
  const workingOnly = !params.has("status");
  const status = statuses.find((value) => value === params.get("status"));
  const assigneeParam = params.get("assignee") ?? "";
  const assignee = assigneeParam === "me" || assigneeParam === "unassigned" ? assigneeParam : undefined;
  const productParam = params.get("product_id") ?? "";
  const productId = isUuid(productParam) ? productParam : undefined;
  const stale = status === "MANUAL_REVIEW" && params.get("waiting") === "day";
  const [overviewOpen, setOverviewOpen] = useState(false);
  const [products, setProducts] = useState<Product[] | null>(null);
  const [productError, setProductError] = useState<unknown>(null);
  useTitle("Очередь дел");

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

  function resetFilters() {
    const next = new URLSearchParams(params);
    for (const key of ["status", "assignee", "product_id", "waiting"]) next.delete(key);
    setParams(next);
  }

  const product = products?.find(item => item.id === productId);
  const selectedProductName = product ? productName(product.name) : "Выбранный продукт";

  return (
    <>
      <div className="page-head">
        <h1>Очередь дел</h1>
      </div>
      {user?.role === "ANALYST" && <IntakeQueue />}
      <div className="filters bank-queue-filters">
        <label>
          Статус
          <Select id="queue-status" value={workingOnly ? "" : status ?? "all"} onChange={(e) => filter("status", e.target.value)}>
            <option value="">В работе</option>
            <option value="all">Все</option>
            {statuses.map((s) => (
              <option key={s} value={s}>
                {bankStatusLabel[s]}
              </option>
            ))}
          </Select>
        </label>
        <label>
          Исполнитель
          <Select id="queue-assignee" value={assignee ?? ""} onChange={(e) => filter("assignee", e.target.value)}>
            <option value="">Все</option>
            <option value="me">Мои</option>
            <option value="unassigned">Свободные</option>
          </Select>
        </label>
        <label>
          Продукт
          <Select id="queue-product" value={productId ?? ""} disabled={!products && !productId} onChange={(e) => filter("product_id", e.target.value)}>
            <option value="">Все продукты</option>
            {products?.map((product) => <option key={product.id} value={product.id}>{productName(product.name)}</option>)}
            {productId && !product && <option value={productId}>{selectedProductName}</option>}
          </Select>
        </label>
      </div>
      <ActiveFilters resetControlId="queue-status" onReset={resetFilters} filters={[
        { key: "status", label: "Статус", value: !workingOnly && (status ? bankStatusLabel[status] : "Все"), controlId: "queue-status", onRemove: () => filter("status", "") },
        { key: "assignee", label: "Исполнитель", value: assignee && (assignee === "me" ? "Мои" : "Свободные"), controlId: "queue-assignee", onRemove: () => filter("assignee", "") },
        { key: "product", label: "Продукт", value: productId && selectedProductName, controlId: "queue-product", onRemove: () => filter("product_id", "") },
        { key: "waiting", label: "Ожидание", value: stale && "Больше суток", controlId: "queue-status", onRemove: () => filter("waiting", "") },
      ]} />
      <ErrorNote error={productError} onRetry={loadProducts} />
      <details className="queue-overview" onToggle={(event) => setOverviewOpen(event.currentTarget.open)}>
        <summary>Сводка очереди</summary>
        {overviewOpen && <QueueOverview me={user?.id} onFilter={f => {
          setParams({ ...(f.status ? { status: f.status } : {}), ...(f.assignee ? { assignee: f.assignee } : {}), ...(f.stale ? { waiting: "day" } : {}) });
        }} />}
      </details>
      {stale && (
        <p className="note note-attention">
          Показаны дела на ручном разборе, которые ждут больше суток, — сначала самые старые.
          <button type="button" className="btn btn-quiet btn-sm" onClick={() => filter("waiting", "")}>
            Показать все
          </button>
        </p>
      )}
      <QueueResults key={JSON.stringify([status, assignee, productId])} workingOnly={workingOnly} status={status} assignee={assignee} productId={productId} stale={stale} me={user?.id} />
    </>
  );
}

type QueueQuery = { status?: BankStatus; assignee?: string; productId?: string; limit: number };

function useQueuePages({ status, assignee, productId, limit }: QueueQuery, interval: number) {
  const fetchPage = useCallback((cursor?: string) =>
    call(bankApi.GET("/backoffice/applications", { params: { query: { limit, status, assignee, product_id: productId, cursor } } })).then(assertPage),
  [status, assignee, productId, limit]);

  return useBankPages(fetchPage, interval);
}

function QueueOverview({ me, onFilter }: Pick<Parameters<typeof QueueSummary>[0], "me" | "onFilter">) {
  const { items, cursor, error, load, pager, more } = useQueuePages({ limit: 100 }, 30_000);
  return <>
    <ErrorNote error={error} onRetry={load} />
    <ErrorNote error={pager.error} onRetry={more} />
    {!items && !error && <Loading label="Загружаем сводку…" />}
    {items && <QueueSummary items={items} partial={!!cursor} me={me} onFilter={onFilter} />}
    {cursor && <button type="button" className="btn btn-quiet btn-sm" disabled={pager.busy} onClick={more}>Загрузить ещё дела в сводку</button>}
  </>;
}

function QueueResults({ workingOnly, status, assignee, productId, stale, me }: { workingOnly: boolean; status?: BankStatus; assignee?: string; productId?: string; stale: boolean; me?: string }) {
  const { search } = useLocation();
  const { items, cursor, error, load, pager, more, pollInterval } = useQueuePages({ status, assignee, productId, limit: 50 }, 8_000);
  const filtered = workingOnly ? items?.filter(c => !["DISBURSED", "REJECTED", "CANCELLED", "EXPIRED"].includes(c.status)) : items;
  const rows = stale ? filtered?.filter(c => isStale(c)).sort((a, b) => a.created_at.localeCompare(b.created_at)) : filtered;
  return (
    <>
      <ErrorNote error={error} onRetry={load} />
      <ErrorNote error={pager.error} onRetry={more} />
      {!items && !error && <Loading />}
      {rows && rows.length === 0 && <p className="empty panel">
        {stale && cursor ? "Среди загруженных дел нет тех, что ждут больше суток. Откройте следующую страницу." : cursor ? "На этой странице подходящих дел нет. Откройте следующую." : "Под эти фильтры дел нет."}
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
                    <Link to={{ pathname: `/bank/cases/${c.id}`, search }}>{c.company_name || "Открыть дело"}</Link>
                    <small>{date(c.created_at)}</small>
                  </td>
                  <td role="cell" className="num"><span className="queue-cell-label" aria-hidden="true">Сумма</span>{money(c.requested_amount)}</td>
                  <td role="cell">
                    <span className="queue-cell-label" aria-hidden="true">Этап</span>
                    <Badge tone={bankStatusTone[c.status]}>{bankStatusLabel[c.status]}</Badge>
                  </td>
                  <td role="cell"><span className="queue-cell-label" aria-hidden="true">Исполнитель</span>{!c.assignee_id ? <span className="muted">свободно</span> : c.assignee_id === me ? "вы" : <span className="muted">другой аналитик</span>}</td>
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
