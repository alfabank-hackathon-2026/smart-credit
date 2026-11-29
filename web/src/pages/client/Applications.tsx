import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { ActiveFilters } from "../../components/ActiveFilters";
import { clientApi } from "../../api/http";
import { assertPage, call } from "../../api/problem";
import type { ApplicationListItem, ClientStatus } from "../../api/types";
import { Archive, Badge, ErrorNote, Loading, Select, useAction, useTitle } from "../../components/ui";
import { date, moneyShort } from "../../lib/format";
import { clientStatusLabel, clientStatusTone } from "../../lib/labels";
import { appendPage, usePolling } from "../../lib/util";
import { useProductNames } from "./products";
import { productName, systemMessage } from "../../lib/presentation";

const archived = new Set(["DISBURSED", "REJECTED", "CLOSED"]);
const yourMove = new Set(["NEEDS_INFO", "OFFER_AVAILABLE", "FORMALIZING"]);

export function ApplicationsPage() {
  const [params, setParams] = useSearchParams();
  const raw = params.get("status");
  const status = raw && Object.hasOwn(clientStatusLabel, raw) ? raw as ClientStatus : undefined;
  const restoreStatusFocus = useRef(false);
  useLayoutEffect(() => {
    if (restoreStatusFocus.current) {
      document.getElementById("application-status")?.focus({ preventScroll: true });
      restoreStatusFocus.current = false;
    }
  }, [status]);
  return <ApplicationList key={status ?? ""} status={status} onStatus={value => {
    restoreStatusFocus.current = true;
    const next = new URLSearchParams(params);
    if (value) next.set("status", value);
    else next.delete("status");
    setParams(next);
  }} />;
}

function ApplicationList({ status, onStatus }: { status?: ClientStatus; onStatus: (value: string) => void }) {
  const [items, setItems] = useState<ApplicationListItem[] | null>(null);
  const [cursor, setCursor] = useState<string | null>(null);
  const [error, setError] = useState<unknown>(null);
  const products = useProductNames();
  useTitle("Мои заявки");

  const loadedPages = useRef(1);
  const sequence = useRef(0);
  const loadingMore = useRef(false);
  const pager = useAction();

  const fetchPage = useCallback((cursor?: string) => call(clientApi.GET("/client/applications", { params: { query: { limit: 50, cursor, status } } })).then(assertPage), [status]);
  const load = useCallback(async () => {
    if (loadingMore.current) return;
    const request = ++sequence.current;
    try {
      let page = await fetchPage();
      let fresh = page.items;
      for (let index = 1; index < loadedPages.current && page.next_cursor && request === sequence.current; index++) {
        page = await fetchPage(page.next_cursor);
        fresh = appendPage(fresh, page.items);
      }
      if (request !== sequence.current) return;
      setItems(fresh);
      setCursor(page.next_cursor ?? null);
      setError(null);
    } catch (e) {
      if (request === sequence.current) setError(e);
    }
  }, [fetchPage]);

  useEffect(() => { void load(); return () => { sequence.current++; }; }, [load]);
  usePolling(load, 5000, !!items?.some((i) => i.status !== "DRAFT" && !archived.has(i.status)));

  function more() {
    if (!cursor || loadingMore.current) return;
    loadingMore.current = true;
    const request = ++sequence.current;
    void pager.run(async () => {
      const page = await fetchPage(cursor);
      if (request !== sequence.current) return;
      loadedPages.current++;
      setItems((prev) => appendPage(prev, page.items));
      setCursor(page.next_cursor ?? null);
    }).finally(() => { loadingMore.current = false; });
  }

  function list(rows: ApplicationListItem[], urgent = false) {
    return (
      <ul className="app-list">
        {rows.map((item) => (
          <li key={item.id}>
            <Link to={`/cabinet/applications/${item.id}`} className={`app-row${urgent ? " app-row-urgent" : ""}`}>
              <span className="app-row-amount">{moneyShort(item.amount)}</span>
              <span className="app-row-main">
                <strong>{productName(products[item.product_id]?.name ?? "Кредит")}</strong>
                <span>{item.status === "DRAFT" ? "Продолжить заполнение" : systemMessage(item.next_action)}</span>
              </span>
              <span className="app-row-status">
                <Badge tone={clientStatusTone[item.status]}>{clientStatusLabel[item.status]}</Badge>
              </span>
              <span className="app-row-date">{date(item.created_at)}</span>
            </Link>
          </li>
        ))}
      </ul>
    );
  }

  const working = items?.filter(item => !archived.has(item.status)) ?? [];
  const history = items?.filter(item => archived.has(item.status)) ?? [];
  const showFirstApplication = items?.length === 0 && !status && !cursor && !error;
  return (
    <>
      <div className="page-head">
        <h1>Мои заявки</h1>
        <div className="form-actions">
          <button type="button" className="btn btn-secondary" disabled={pager.busy} onClick={() => void load()}>Обновить</button>
          {!showFirstApplication && <Link to="/cabinet/products" className="btn btn-primary">Новая заявка</Link>}
        </div>
      </div>
      <div className="filters"><label>Статус заявки
        <Select id="application-status" value={status ?? ""} onChange={e => onStatus(e.target.value)}>
          <option value="">Все статусы</option>
          {Object.entries(clientStatusLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </Select>
      </label></div>
      <ActiveFilters
        filters={[{ key: "status", label: "Статус заявки", value: status && clientStatusLabel[status], controlId: "application-status", onRemove: () => onStatus("") }]}
        onReset={() => onStatus("")} resetControlId="application-status"
      />
      <ErrorNote error={error} onRetry={load} />
      <ErrorNote error={pager.error} onRetry={more} />
      {!items && !error && <Loading />}
      {items?.length === 0 && status && <p className="panel">Заявок со статусом «{clientStatusLabel[status]}» нет.</p>}
      {showFirstApplication && (
        <section className="first-application" aria-labelledby="first-application-title">
          <div className="first-application-content">
            <h2 id="first-application-title">Заявок пока нет</h2>
            <p>Подберите кредит для бизнеса и оформите первую заявку.</p>
            <Link to="/cabinet/products" className="btn btn-primary">Подобрать кредит</Link>
          </div>
        </section>
      )}
      {items && items.length > 0 && <>
        {[
          { title: "Нужно ваше действие", rows: working.filter(item => yourMove.has(item.status)), urgent: true },
          { title: "В работе", rows: working.filter(item => !yourMove.has(item.status)), urgent: false },
        ].map(group => group.rows.length > 0 && <section key={group.title} className="app-group">
          <h2>{group.title}</h2>
          {list(group.rows, group.urgent)}
        </section>)}
        {!working.length && !status && <p className="panel muted">{cursor ? "Среди загруженных заявок все завершены." : "Заявок в работе пока нет."}</p>}
        {history.length > 0 && (status ? list(history) : <Archive label="Архив заявок">{list(history)}</Archive>)}
      </>}
      {cursor && (
        <button type="button" className="btn btn-secondary" disabled={pager.busy} onClick={more}>
          {pager.busy ? "Загружаем…" : "Показать ещё"}
        </button>
      )}
    </>
  );
}
