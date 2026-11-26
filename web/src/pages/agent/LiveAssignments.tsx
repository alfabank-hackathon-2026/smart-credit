import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import type { components, operations } from "../../api/generated/agent";
import { agentAssignmentApi } from "../../api/http";
import { ApiError, assertPage, call } from "../../api/problem";
import { Badge, ErrorNote, Loading, useAction, useNow, useTitle } from "../../components/ui";
import { dateTime } from "../../lib/format";
import type { Tone } from "../../lib/labels";
import { etag, useIntents, usePolling } from "../../lib/util";
import { offerExpired, remainingAssignmentTime } from "./agentWorkflow";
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
  const status = assignment.status === "OFFERED" && offerExpired(assignment.expires_at, now) ? "EXPIRED" : assignment.status;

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
      {!!assignment.history?.length && <details><summary>История работы</summary>{assignment.history.map((entry)=><p key={entry.stage+":"+entry.resource_id}>{dateTime(entry.occurred_at)} · {{RECOMMENDATION_ACCEPTED:"Клиент подтвердил продукт",PACKAGE_APPLIED:"Клиент подтвердил пакет",APPLICATION_SUBMITTED:"Заявка отправлена в банк",INFO_PROVIDED:"Ответ отправлен банку",APPLICATION_TERMINAL:"Получен итог банка"}[entry.stage]}</p>)}</details>}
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
      params: { query: { limit: 20, cursor: nextCursor } }, signal: request.signal,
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
  }, []);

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

  return (
    <div className="agent-page">
      <header className="page-head agent-head">
        <h1>Кабинет агента</h1>
        {page && !failure && <button type="button" className="btn btn-secondary" disabled={loading} onClick={() => void load()}>Обновить</button>}
      </header>
      {failure && <ErrorNote error={failure.error} onRetry={() => void load(failure.cursor)} />}
      {!page && loading && <Loading label="Загружаем назначения…" />}
      {page && (
        <section className="agent-section" aria-label="Мои назначения">
          {page.items.length === 0 && <p className="panel muted">Назначений пока нет.</p>}
          {page.items.map((assignment) => <LiveAssignment key={assignment.assignment_id} assignment={assignment} now={now} onUpdate={update} />)}
          {page.next_cursor && !failure && (
            <div><button type="button" className="btn btn-secondary" disabled={loading} onClick={() => void load(page.next_cursor)}>
              {loading ? "Загружаем…" : "Показать ещё"}
            </button></div>
          )}
        </section>
      )}
    </div>
  );
}
