import { lazy, useCallback, useEffect, useRef, useState } from "react";
import { Link, Navigate, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { clientAssistanceApi, isMock } from "../../api/http";
import type { components } from "../../api/generated/assistance-common";
import { ApiError, call } from "../../api/problem";
import type { ClientApplication } from "../../api/types";
import { ASSISTANCE_CONSENT_VERSION, type NeedFields } from "../../assistance/model";
import { useSession } from "../../auth/session";
import { Archive, ErrorNote, Loading, useAction, useTitle } from "../../components/ui";
import { dateTime } from "../../lib/format";
import { etag, isUuid, useIntents, usePolling } from "../../lib/util";
import { AssistanceWorkspace } from "./AssistanceWorkspace";
import { AssistanceRequestStart } from "./AssistanceRequestStart";
import { type Schema, usePartnerRead } from "../partner/api";
import { ConsentScope } from "./AssistanceNeedForm";
import { assistanceHref } from "./clientAssistanceState";
import { useClientAssistances } from "./useClientAssistances";
import "./clientAssistance.css";

const DemoPage = isMock ? lazy(() => import("./ClientAssistanceDemo").then((m) => ({ default: m.ClientAssistanceDemo }))) : null;

export type AssistancePageLocation = {
  id?: string;
  draftId?: string;
  initial: NeedFields;
  newRequest: boolean;
};

export function ClientAssistancePage() {
  const [search] = useSearchParams();
  const location = useLocation();
  const id = search.get("id") ?? undefined;
  const draftId = search.get("draft") ?? undefined;
  const props: AssistancePageLocation = {
    id,
    draftId,
    initial: location.state?.assistanceNeed ?? {},
    newRequest: search.get("new") === "1",
  };
  const list = !isMock && !id && !draftId && !props.newRequest;
  const title = list ? "Мои сопровождения" : id ? "Помощь с кредитом" : "Помогите подобрать кредит";
  useTitle(title);
  return (
    <div className="application-page client-assistance">
      <Link className="back" to={draftId ? `/cabinet/applications/${encodeURIComponent(draftId)}` : id && !isMock ? "/cabinet/assistance" : "/cabinet/products"}>
        {draftId ? "К заявке" : id && !isMock ? "К своим сопровождениям" : "К подбору кредита"}
      </Link>
      <header className="page-head">
        <h1>{title}</h1>
        {list && <Link className="btn btn-primary" to="/cabinet/assistance?new=1">Запросить помощь</Link>}
      </header>
      {(id && !isUuid(id)) || (draftId && !isUuid(draftId))
        ? <MissingAssistance />
        : DemoPage ? <DemoPage key={location.key} {...props} /> : <LiveAssistance key={location.key} {...props} />}
    </div>
  );
}

function MissingAssistance() {
  return <section className="panel empty"><h2>Запрос недоступен</h2><p>Запрос не найден или принадлежит другой компании.</p><Link to="/cabinet/assistance" className="btn btn-secondary">К своим запросам</Link></section>;
}

type Assistance = components["schemas"]["Assistance"];
type Need = components["schemas"]["Need"];

function LiveAssistance({ id, draftId, initial, newRequest }: AssistancePageLocation) {
  if (id) return <LiveAssistanceDetails id={id} />;
  if (newRequest) return <LiveAssistanceStart draftId={draftId} initial={initial} />;
  if (draftId) return <DraftAssistance draftId={draftId} initial={initial} />;
  return <AssistanceList />;
}

function DraftAssistance({ draftId, initial }: { draftId: string; initial: NeedFields }) {
  const { page, failure, load } = useClientAssistances(draftId);
  if (failure) return <ErrorNote error={failure.error} onRetry={() => void load()} />;
  if (!page) return <Loading label="Проверяем сопровождение заявки…" />;
  if (page.items[0]) return <Navigate replace to={assistanceHref({ id: page.items[0].assistance_id })} />;
  return <LiveAssistanceStart draftId={draftId} initial={initial} />;
}

function AssistanceList() {
  const { page, failure, loading, load } = useClientAssistances();
  const open = page?.items.filter(item => item.lifecycle === "OPEN") ?? [];
  const closed = page?.items.filter(item => item.lifecycle === "CLOSED") ?? [];
  function list(rows: Assistance[]) {
    return <ul className="assistance-history">
      {rows.map(item => (
        <li key={item.assistance_id}>
          <div>
            <Link to={assistanceHref({ id: item.assistance_id })}>
              {item.scope.application_id ? "Помощь с заявкой" : "Подбор кредита"}
            </Link>
            <p>{liveStep(item)[0]}</p>
          </div>
          <time dateTime={item.created_at}>{dateTime(item.created_at)}</time>
        </li>
      ))}
    </ul>;
  }
  return (
    <section className="panel assistance-panel" aria-label="Список сопровождений">
      {failure && <ErrorNote error={failure.error} onRetry={() => void load(failure.cursor)} />}
      {!page && loading && <Loading label="Загружаем сопровождения…" />}
      {page && (page.items.length === 0
        ? <p>Сопровождений пока нет. Вы можете попросить агента подобрать кредит.</p>
        : <>
          {open.length > 0 ? list(open) : <p className="muted">{page.next_cursor ? "Среди загруженных сопровождений все завершены." : "Открытых сопровождений нет."}</p>}
          {closed.length > 0 && <Archive label="Архив сопровождений">{list(closed)}</Archive>}
        </>)}
      {page?.next_cursor && !failure &&
        <button type="button" className="btn btn-secondary" disabled={loading} onClick={() => void load(page.next_cursor)}>
          {loading ? "Загружаем…" : "Ещё сопровождения"}
        </button>}
    </section>
  );
}

function LiveAssistanceStart({ draftId, initial }: { draftId?: string; initial: NeedFields }) {
  const linked = usePartnerRead<Schema["CollectionTaskList"]>(draftId ? "/client/applications/" + draftId + "/partner-collection" : undefined, true);
  const navigate = useNavigate();
  const intentFor = useIntents();
  const needRef = useRef<{ fields: string; need: Need }>(undefined);

  async function request(need: NeedFields, draft?: ClientApplication) {
    let body: components["schemas"]["AssistanceRequest"];
    if (draft) {
      body = { application_id: draft.id, expected_application_version: draft.version, consent_version: ASSISTANCE_CONSENT_VERSION };
    } else {
      const snapshot = JSON.stringify(need);
      if (needRef.current?.fields !== snapshot) {
        const created = await intentFor(`need:${snapshot}`).send((key) =>
          call(clientAssistanceApi.POST("/client/needs", { params: { header: { "Idempotency-Key": key } }, body: need })),
        );
        needRef.current = { fields: snapshot, need: created };
      }
      body = { need_id: needRef.current.need.need_id, expected_need_version: needRef.current.need.need_version, consent_version: ASSISTANCE_CONSENT_VERSION };
    }

    const result = await intentFor(`request:${JSON.stringify(body)}`).send((key) =>
      call(clientAssistanceApi.POST("/client/assistance-requests", { params: { header: { "Idempotency-Key": key } }, body })),
    );
    navigate(assistanceHref({ id: result.assistance_id }), { replace: true });
  }

  if (draftId) {
    if (linked.error) return <ErrorNote error={linked.error} onRetry={linked.reload} />;
    if (linked.missing) return <p>Эта заявка обслуживается напрямую банком.</p>;
    if (!linked.data) return <Loading />;
    return <Link to={`/cabinet/applications/${draftId}`}>Вернуться к папке и разрешениям заявки</Link>;
  }
  return <AssistanceRequestStart draftId={draftId} initial={initial} request={request} />;
}

function liveStep(item: Assistance): [string, string] {
  if (item.lifecycle === "CLOSED") {
    if (item.close_reason === "DRAFT_DELETED") return ["Черновик удалён", "Помощь завершена. При необходимости создайте новую заявку."];
    if (item.close_reason === "CLIENT_CANCELLED") return ["Доступ отозван", "Агент больше не может открывать этот запрос или заявку."];
    return ["Помощь завершена", "Изменения, которые вы подтвердили, сохранены."];
  }
  switch (item.assignment?.status) {
    case "OFFERED": return ["Ждём ответа агента", "Можете продолжить подбор или заполнение заявки самостоятельно."];
    case "PENDING_ACTIVATION": return ["Агент принял запрос", "Проверяем, что помощь ещё нужна. Агент получит доступ после проверки."];
    case "ACTIVE": return ["Сопровождение открыто", "Агент получил доступ к вашему запросу."];
    case "EXPIRED": return ["Агент не ответил вовремя", "Вы можете продолжить самостоятельно, пока ищем другого агента."];
    case "DECLINED": return ["Ищем другого агента", "Первый агент не смог помочь. Можно продолжить самостоятельно."];
    case "ACTIVATION_REJECTED": return ["Агенту не удалось открыть запрос", "Обновите статус. Если помощь больше не нужна, отмените запрос."];
    default: return ["Ищем агента", "Запрос принят. Вы можете продолжить самостоятельно в любое время."];
  }
}

function LiveAssistanceDetails({ id }: { id: string }) {
  const { user } = useSession();
  const [item, setItem] = useState<Assistance>();
  const [error, setError] = useState<unknown>();
  const [confirming, setConfirming] = useState(false);
  const [showHistory, setShowHistory] = useState(false);
  const abort = useRef<AbortController>(undefined);
  const cancel = useAction();
  const intentFor = useIntents();

  const load = useCallback(async () => {
    abort.current?.abort();
    const controller = new AbortController();
    abort.current = controller;
    try {
      const next = await call(clientAssistanceApi.GET("/client/assistances/{assistance_id}", {
        params: { path: { assistance_id: id } }, signal: controller.signal,
      }));
      if (controller.signal.aborted) return;
      setItem((prev) => !prev || next.request_version >= prev.request_version ? next : prev);
      setError(null);
    } catch (e) {
      if (!controller.signal.aborted) setError(e);
    }
  }, [id]);

  useEffect(() => {
    void load();
    return () => abort.current?.abort();
  }, [load]);
  usePolling(load, 5000, !!item && item.lifecycle === "OPEN" && !cancel.busy);

  async function revoke(version: number) {
    abort.current?.abort();
    const next = await cancel.run(() => intentFor(`cancel:${version}`).send((key) =>
      call(clientAssistanceApi.POST("/client/assistances/{assistance_id}/cancel", {
        params: { path: { assistance_id: id }, header: { "Idempotency-Key": key, "If-Match": etag(version) } },
      })),
    ));
    if (next) {
      setItem(next);
      setConfirming(false);
      setError(null);
    } else {
      await load();
    }
  }

  if (error instanceof ApiError && (error.status === 404 || error.status === 403)) return <MissingAssistance />;
  if (!item) return error ? <ErrorNote error={error} onRetry={load} /> : <Loading label="Проверяем статус помощи…" />;

  const applicationId = item.scope.application_id;
  const [title, note] = liveStep(item);
  const controls = (
    <section className="panel assistance-panel">
      <div aria-live="polite"><h2>{title}</h2><p>{note}</p></div>
      <ErrorNote error={error} onRetry={load} />
      <div className="form-actions">
        {item.close_reason !== "DRAFT_DELETED" && applicationId
          ? <Link to={`/cabinet/applications/${applicationId}`} className="btn btn-primary">Открыть заявку</Link>
          : <Link to="/cabinet/products" className="btn btn-primary">Продолжить самостоятельно</Link>}
        {item.lifecycle === "OPEN" && <button type="button" className="btn btn-secondary" disabled={cancel.busy} onClick={() => void load()}>Обновить статус</button>}
        {item.lifecycle === "OPEN" && !confirming && <button type="button" className="btn btn-quiet" onClick={() => setConfirming(true)}>Прекратить помощь</button>}
      </div>
      {confirming && item.lifecycle === "OPEN" && (
        <div className="assistance-confirm">
          <h3>Прекратить помощь?</h3><p>Агент потеряет доступ. Уже подтверждённые данные сохранятся.</p>
          <div className="form-actions">
            <button type="button" className="btn btn-danger" disabled={cancel.busy} onClick={() => void revoke(item.request_version)}>Отозвать доступ</button>
            <button type="button" className="btn btn-quiet" disabled={cancel.busy} onClick={() => { setConfirming(false); cancel.setError(null); }}>Отмена</button>
          </div>
        </div>
      )}
      <ErrorNote error={cancel.error} />
    </section>
  );
  const assigned = item.assignment?.status === "ACTIVE";
  return <>
    {!assigned && controls}
    {item.lifecycle === "OPEN" && <AssistanceWorkspace id={item.assistance_id} agent={false} />}
    {item.lifecycle === "CLOSED" && item.close_reason !== "DRAFT_DELETED" && <details className="panel" onToggle={event => setShowHistory(event.currentTarget.open)}>
      <summary>История сопровождения</summary>
      {showHistory && <AssistanceWorkspace id={item.assistance_id} agent={false} />}
    </details>}
    {assigned && controls}
    <section className="panel assistance-panel"><ConsentScope applicationId={applicationId} company={user?.organization?.name} closed={item.lifecycle === "CLOSED"} /></section>
  </>;
}
