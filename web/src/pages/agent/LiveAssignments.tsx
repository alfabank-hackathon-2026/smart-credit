import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import type { components, operations } from "../../api/generated/agent";
import { agentAssignmentApi } from "../../api/http";
import { ApiError, assertPage, call } from "../../api/problem";
import { Archive, Badge, ErrorNote, Loading, Select, useAction, useNow, useTitle } from "../../components/ui";
import { dateTime } from "../../lib/format";
import { assistanceHistoryLabel, type Tone } from "../../lib/labels";
import { etag, useIntents, usePolling } from "../../lib/util";
import { offerExpired, remainingAssignmentTime } from "./agentWorkflow";
import { AgentCoinLedger } from "./AgentCoinLedger";
import "./agent.css";

type Assignment = components["schemas"]["Assignment"];
type AssignmentPage = operations["listAgentAssignments"]["responses"][200]["content"]["application/json"];
type Decision = "accept" | "decline";

const statusCopy: Record<Assignment["status"], { label: string; tone: Tone; note?: string }> = {
  OFFERED: { label: "Ждёт ответа", tone: "attention" },
  PENDING_ACTIVATION: { label: "Ждёт доступа", tone: "progress", note: "Назначение принято. Ждём, когда откроется доступ к данным клиента." },
  ACTIVE: { label: "В работе", tone: "progress", note: "Доступ подтверждён. Откройте сопровождение для подготовки рекомендации или пакета." },
  DECLINED: { label: "Отклонено", tone: "muted" },
  EXPIRED: { label: "Срок истёк", tone: "muted", note: "Время на ответ закончилось. Следующее назначение появится в списке." },
  ACTIVATION_REJECTED: { label: "Доступ не открыт", tone: "muted", note: "Доступ к данным клиента подтвердить не удалось." },
  CLOSED: { label: "Завершено", tone: "muted" },
};

const assignmentStatuses = Object.keys(statusCopy) as Assignment["status"][];

function visibleStatus(assignment: Assignment, now: number) {
  return assignment.status === "OFFERED" && offerExpired(assignment.expires_at, now) ? "EXPIRED" : assignment.status;
}

function LiveAssignment({ assignment, now, onUpdate }: {
  assignment: Assignment;
  now: number;
  onUpdate: (assignment: Assignment) => void;
}) {
  const action = useAction();
  const intentFor = useIntents();
  const [readError, setReadError] = useState<unknown>(null);
  const [unavailable, setUnavailable] = useState(false);
  const assignmentId = assignment.assignment_id;
  const status = visibleStatus(assignment, now);

  async function refresh() {
    try {
      const next = await call(agentAssignmentApi.GET("/agent/assignments/{assignment_id}", {
        params: { path: { assignment_id: assignmentId } },
      }));
      onUpdate(next);
      setReadError(null);
      setUnavailable(false);
    } catch (error) {
      setUnavailable(error instanceof ApiError && (error.status === 403 || error.status === 404));
      setReadError(error);
    }
  }

  usePolling(refresh, 4000, status === "PENDING_ACTIVATION" && !unavailable);

  async function decide(decision: Decision) {
    if (action.busy || assignment.status !== "OFFERED" || offerExpired(assignment.expires_at, Date.now())) return;
    const next = await action.run(async () => {
      try {
        return await intentFor(`${decision}:${assignment.assignment_version}`).send((key) =>
          call(agentAssignmentApi.POST(decision === "accept" ? "/agent/assignments/{assignment_id}/accept" : "/agent/assignments/{assignment_id}/decline", {
            params: {
              path: { assignment_id: assignmentId },
              header: { "Idempotency-Key": key, "If-Match": etag(assignment.assignment_version) },
            },
          })),
        );
      } catch (error) {
        if (error instanceof ApiError && (error.status === 404 || error.status === 409)) await refresh();
        throw error;
      }
    });
    if (next) onUpdate(next);
  }

  if (unavailable) return <div className="panel"><p>Назначение больше недоступно.</p></div>;

  const copy = statusCopy[status];
  const note = assignment.reason === "DRAFT_DELETED"
    ? "Клиент удалил черновик."
    : assignment.reason === "CLIENT_CANCELLED" ? "Клиент прекратил помощь." : copy.note;

  return (
    <article className="panel agent-incoming">
      <div className="agent-case-heading">
        <h2>{assignment.scope.application_id ? "Помощь с заявкой" : "Подбор кредита"}</h2>
        <Badge tone={copy.tone}>{copy.label}</Badge>
      </div>
      <p className="muted">Получено {dateTime(assignment.offered_at)}</p>
      {note && <p>{note}</p>}
      {!!assignment.history?.length && <details>
        <summary>История работы</summary>
        {assignment.history.map(entry => <p key={entry.stage + ":" + entry.resource_id}>
          {dateTime(entry.occurred_at)} · {assistanceHistoryLabel[entry.stage]}
        </p>)}
      </details>}
      {status === "ACTIVE" && <Link className="btn btn-primary" to={`/agent/assignments/${assignmentId}/workspace`}>Открыть сопровождение</Link>}
      {status === "OFFERED" && (
        <>
          <p>Ответить за <strong>{remainingAssignmentTime(assignment.expires_at, now)}</strong></p>
          <div className="agent-buttons">
            <button type="button" className="btn btn-primary" disabled={action.busy} onClick={() => void decide("accept")}>Принять назначение</button>
            <button type="button" className="btn btn-secondary" disabled={action.busy} onClick={() => void decide("decline")}>Отклонить</button>
          </div>
          <ErrorNote error={action.error} />
        </>
      )}
      <ErrorNote error={readError} onRetry={() => void refresh()} />
    </article>
  );
}

export function LiveAssignments() {
  useTitle("Кабинет агента");
  const [params, setParams] = useSearchParams();
  const status = assignmentStatuses.find(value => value === params.get("status"));
  return <div className="agent-page">
    <header className="page-head agent-head"><h1>Кабинет агента</h1></header>
    <AgentCoinLedger />
    <section className="agent-section" aria-labelledby="assignments-title">
      <h2 id="assignments-title">Мои сопровождения</h2>
      <label className="field assignment-filter">
        Статус сопровождения
        <Select value={status ?? ""} onChange={event => {
          const next = new URLSearchParams(params);
          if (event.target.value) next.set("status", event.target.value);
          else next.delete("status");
          setParams(next, { preventScrollReset: true });
        }}>
          <option value="">Все статусы</option>
          {assignmentStatuses.map(value => <option key={value} value={value}>{statusCopy[value].label}</option>)}
        </Select>
      </label>
      <AssignmentResults key={status ?? "all"} status={status} />
    </section>
  </div>;
}

function AssignmentResults({ status }: { status?: Assignment["status"] }) {
  const now = useNow(1000);
  const [page, setPage] = useState<AssignmentPage | null>(null);
  const [loading, setLoading] = useState(true);
  const [failure, setFailure] = useState<{ error: unknown; cursor?: string } | null>(null);
  const pending = useRef<AbortController | null>(null);
  const loadedPages = useRef(1);

  const load = useCallback(async (cursor?: string, background = false) => {
    if (background && pending.current) return;
    pending.current?.abort();
    const request = new AbortController();
    pending.current = request;
    if (!background) setLoading(true);
    if (!background) setFailure(null);
    const fetchPage = (nextCursor?: string) => call(agentAssignmentApi.GET("/agent/assignments", {
      params: { query: { limit: 20, cursor: nextCursor, status, skip_revoked: true } }, signal: request.signal,
    })).then(assertPage);
    try {
      let next = await fetchPage(cursor);
      const fresh = [...next.items];
      if (!cursor) {
        for (let index = 1; index < loadedPages.current && next.next_cursor && !request.signal.aborted; index++) {
          next = await fetchPage(next.next_cursor);
          fresh.push(...next.items);
        }
      }
      if (request.signal.aborted) return;
      if (cursor) loadedPages.current++;
      setPage(previous => {
        const old = new Map((previous?.items ?? []).map(item => [item.assignment_id, item]));
        const items = cursor ? new Map(old) : new Map<string, Assignment>();
        for (const item of fresh) {
          const existing = old.get(item.assignment_id);
          const value = existing && existing.assignment_version > item.assignment_version ? existing : item;
          const duplicate = items.get(item.assignment_id);
          if (!duplicate || value.assignment_version >= duplicate.assignment_version) items.set(item.assignment_id, value);
        }
        return { ...next, items: [...items.values()] };
      });
      setFailure(null);
    } catch (reason) {
      if (request.signal.aborted) return;
      if (reason instanceof ApiError && [401, 403, 404].includes(reason.status)) setPage(null);
      const error = reason instanceof ApiError && [404, 501, 503].includes(reason.status)
        ? new ApiError(reason.status, "Назначения пока недоступны. Попробуйте загрузить список снова.")
        : reason;
      setFailure({ error, cursor });
    } finally {
      if (pending.current === request) {
        pending.current = null;
        setLoading(false);
      }
    }
  }, [status]);

  useEffect(() => {
    void load();
    return () => pending.current?.abort();
  }, [load]);

  usePolling(() => load(undefined, true), 10_000, !!page);

  function update(item: Assignment) {
    setPage((previous) => previous && {
      ...previous,
      items: previous.items.map((entry) =>
        entry.assignment_id === item.assignment_id && item.assignment_version >= entry.assignment_version ? item : entry),
    });
  }

  const items = page?.items ?? [];
  const archived = (item: Assignment) => !["OFFERED", "PENDING_ACTIVATION", "ACTIVE"].includes(visibleStatus(item, now));
  const current = items.filter(item => status ? visibleStatus(item, now) === status : !archived(item));
  const history = status ? [] : items.filter(archived);
  const groups = new Map<string, Assignment[]>();
  for (const item of current) {
    const key = item.status === "ACTIVE" && item.org_id ? item.org_id : item.assignment_id;
    const group = groups.get(key);
    if (group) group.push(item);
    else groups.set(key, [item]);
  }
  function assignmentCard(item: Assignment) {
    return <LiveAssignment key={item.assignment_id} assignment={item} now={now} onUpdate={update} />;
  }

  return (
    <>
      {failure && <ErrorNote error={failure.error} onRetry={() => void load(failure.cursor)} />}
      {!page && loading && <Loading label="Загружаем назначения…" />}
      {page && (
        <>
          {!current.length && !history.length && <p className="panel muted">{status
            ? (page.next_cursor ? "На этой странице сопровождений с таким статусом нет." : "Сопровождений с таким статусом нет.")
            : "Назначений пока нет."}</p>}
          {[...groups.entries()].map(([key, group]) => group.length === 1 ? assignmentCard(group[0]) :
            <section key={key} className="agent-section">
              <h3>Сопровождения компании · {key.slice(0, 8)}</h3>
              {group.map(assignmentCard)}
            </section>)}
          {!current.length && history.length > 0 && <p className="panel muted">{page.next_cursor ? "Среди загруженных назначений нет активных." : "Активных назначений нет."}</p>}
          {history.length > 0 && <Archive label="Архив назначений">{history.map(assignmentCard)}</Archive>}
          {!failure && <div className="agent-list-actions">
            {page.next_cursor && <button type="button" className="btn btn-secondary" disabled={loading} onClick={() => void load(page.next_cursor)}>
              {loading ? "Загружаем…" : "Показать ещё"}
            </button>}
            <button type="button" className="btn btn-quiet" disabled={loading} onClick={() => void load()}>Обновить</button>
          </div>}
        </>
      )}
    </>
  );
}
