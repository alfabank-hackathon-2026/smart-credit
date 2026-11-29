import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { ActiveFilters } from "../../components/ActiveFilters";
import type { components, operations } from "../../api/generated/agent";
import type { components as workflow } from "../../api/generated/assistance-workflow";
import { agentAssignmentApi, workflowApi } from "../../api/http";
import { ApiError, assertPage, call } from "../../api/problem";
import { Archive, Badge, ErrorNote, Loading, Select, useAction, useNow, useTitle } from "../../components/ui";
import { dateTime } from "../../lib/format";
import { assistanceHistoryLabel, type Tone } from "../../lib/labels";
import { systemMessage } from "../../lib/presentation";
import { etag, useIntents, usePolling } from "../../lib/util";
import { offerExpired, remainingAssignmentTime } from "./agentWorkflow";
import "./agent.css";

type Assignment = components["schemas"]["Assignment"];
type AssignmentPage = operations["listAgentAssignments"]["responses"][200]["content"]["application/json"];
type Decision = "accept" | "decline";
type Workspace = workflow["schemas"]["Workspace"];

const statusCopy: Record<Assignment["status"], { label: string; tone: Tone; note?: string }> = {
  OFFERED: { label: "Ждёт ответа", tone: "attention" },
  PENDING_ACTIVATION: { label: "Ждёт доступа", tone: "progress", note: "Назначение принято. Ждём, когда откроется доступ к данным клиента." },
  ACTIVE: { label: "В работе", tone: "progress" },
  DECLINED: { label: "Отклонено", tone: "muted" },
  EXPIRED: { label: "Срок истёк", tone: "muted", note: "Время на ответ закончилось. Следующее назначение появится в списке." },
  ACTIVATION_REJECTED: { label: "Доступ не открыт", tone: "muted", note: "Доступ к данным клиента подтвердить не удалось." },
  CLOSED: { label: "Завершено", tone: "muted" },
};

const assignmentStatuses = Object.keys(statusCopy) as Assignment["status"][];

function visibleStatus(assignment: Assignment, now: number) {
  return assignment.status === "OFFERED" && offerExpired(assignment.expires_at, now) ? "EXPIRED" : assignment.status;
}

function caseReference(assignment: Assignment) {
  return assignment.scope.application_id ?? assignment.scope.need_id ?? assignment.assignment_id;
}

function portfolioSummary(workspace: Workspace) {
  const app = workspace.application;
  const summary = { company: workspace.profile.name, stage: app ? systemMessage(app.stage_label) : "Подбор кредита" };
  if (app?.pending_action) return { ...summary, next: "Дождитесь обработки отправленного действия." };
  if (workspace.change_set?.status === "AWAITING_CLIENT") return { ...summary, next: "Проверьте пакет и отправьте его в банк." };
  if (workspace.recommendation?.status === "AWAITING_CLIENT") return { ...summary, next: "Выберите продукт и продолжите подготовку заявки." };
  if (!app) return { ...summary, next: "Подберите продукт и подготовьте рекомендацию." };
  if (app.status === "NEEDS_INFO") return { ...summary, next: "Ответьте на доступные позиции запроса. Приватные сведения клиент передаст банку напрямую." };
  if (app.status === "DRAFT") return { ...summary, next: "Подготовьте пакет и отправьте заявку в банк." };
  if (app.status === "OFFER_AVAILABLE") return { ...summary, next: "Примите или отклоните предложение банка." };
  if (app.status === "FORMALIZING") return { ...summary, next: "Передайте клиенту ссылку на документы для подписи." };
  return { ...summary, next: systemMessage(app.next_action) };
}

function ActiveCaseDetails({ assignment, title }: { assignment: Assignment; title: string }) {
  const [summary, setSummary] = useState<ReturnType<typeof portfolioSummary>>();
  const [failure, setFailure] = useState<unknown>();
  useEffect(() => {
    const request = new AbortController();
    async function load() {
      try {
        const workspace = await call(workflowApi.GET("/agent/assignments/{assignment_id}/workspace", {
          params: { path: { assignment_id: assignment.assignment_id } }, signal: request.signal,
        }));
        if (request.signal.aborted) return;
        const { assistance } = workspace;
        if (assistance.lifecycle !== "OPEN" || assistance.assistance_id !== assignment.assistance_id ||
            assistance.org_id !== assignment.org_id || assistance.scope.need_id !== assignment.scope.need_id ||
            assistance.scope.application_id !== assignment.scope.application_id || workspace.application?.id !== assignment.scope.application_id) {
          throw new ApiError(409, "Сопровождение изменилось. Обновите список.");
        }
        setSummary(portfolioSummary(workspace));
        setFailure(undefined);
      } catch (error) {
        if (!request.signal.aborted) {
          setSummary(undefined);
          setFailure(error);
        }
      }
    }
    void load();
    return () => request.abort();
  }, [assignment]);

  const revoked = failure instanceof ApiError && [401, 403, 404, 409, 410].includes(failure.status);
  return <>
    {summary && <div className="agent-case-summary"><strong>{summary.company}</strong>
      <p>{summary.stage}</p><p>{summary.next}</p>
    </div>}
    {failure ? <p className="muted">{revoked ? "Доступ к делу изменился. Обновите список." : "Не удалось загрузить сведения о деле."}</p> : null}
    {!revoked && <Link className="btn btn-primary" to={`/agent/assignments/${assignment.assignment_id}/workspace`}
      aria-label={`Открыть сопровождение · ${summary ? summary.company + " · " : ""}${title}`}>Открыть сопровождение</Link>}
  </>;
}

function LiveAssignment({ assignment, reference, now, onUpdate }: {
  assignment: Assignment;
  reference: string;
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
  const applicationId = assignment.scope.application_id;
  const title = `${applicationId ? "Помощь с заявкой" : "Подбор кредита"} · ${reference}`;
  const note = assignment.reason === "DRAFT_DELETED"
    ? "Клиент удалил черновик."
    : assignment.reason === "CLIENT_CANCELLED" ? "Клиент прекратил помощь." : copy.note;

  return (
    <article className="panel agent-incoming" aria-labelledby={`case-${assignmentId}`}>
      <div className="agent-case-heading">
        <h2 id={`case-${assignmentId}`}>{title}</h2>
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
      {status === "ACTIVE" && <ActiveCaseDetails key={`${assignment.scope.need_id}:${applicationId}:${assignment.grant_id}:${assignment.grant_version}`} assignment={assignment} title={title} />}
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
  function updateStatus(value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set("status", value);
    else next.delete("status");
    setParams(next, { preventScrollReset: true });
  }
  return <div className="agent-page">
    <header className="page-head agent-head"><h1>Кабинет агента</h1><Link className="btn btn-primary" to="/agent/portfolio">Дела агентства</Link></header>
    <section className="agent-section" aria-labelledby="assignments-title">
      <h2 id="assignments-title">Мои сопровождения</h2>
      <label className="field assignment-filter">
        Статус сопровождения
        <Select id="assignment-status" value={status ?? ""} onChange={event => updateStatus(event.target.value)}>
          <option value="">Все статусы</option>
          {assignmentStatuses.map(value => <option key={value} value={value}>{statusCopy[value].label}</option>)}
        </Select>
      </label>
      <ActiveFilters
        filters={[{ key: "status", label: "Статус сопровождения", value: status && statusCopy[status].label, controlId: "assignment-status", onRemove: () => updateStatus("") }]}
        onReset={() => updateStatus("")} resetControlId="assignment-status"
      />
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
      if (!cursor || (reason instanceof ApiError && [401, 403, 404, 503].includes(reason.status))) setPage(null);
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
  const referenceCounts = new Map<string, number>();
  for (const item of items) {
    const suffix = caseReference(item).slice(-8);
    referenceCounts.set(suffix, (referenceCounts.get(suffix) ?? 0) + 1);
  }
  for (const item of current) {
    const key = item.status === "ACTIVE" && item.org_id ? item.org_id : item.assignment_id;
    const group = groups.get(key);
    if (group) group.push(item);
    else groups.set(key, [item]);
  }
  function assignmentCard(item: Assignment) {
    const reference = caseReference(item);
    const suffix = reference.slice(-8);
    return <LiveAssignment key={item.assignment_id} assignment={item}
      reference={referenceCounts.get(suffix) === 1 ? suffix : reference} now={now} onUpdate={update} />;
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
              <h3>Дела одной компании ({group.length})</h3>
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
