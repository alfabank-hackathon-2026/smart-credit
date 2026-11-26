import { lazy, useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { clientAssistanceApi, isMock } from "../../api/http";
import type { components } from "../../api/generated/assistance-common";
import { ApiError, call } from "../../api/problem";
import type { ClientApplication } from "../../api/types";
import { ASSISTANCE_CONSENT_VERSION, type NeedFields } from "../../assistance/model";
import { useSession } from "../../auth/session";
import { ErrorNote, Loading, useAction, useTitle } from "../../components/ui";
import { caseNumber, dateTime } from "../../lib/format";
import { etag, isUuid, useIntents, usePolling } from "../../lib/util";
import { AssistanceWorkspace } from "./AssistanceWorkspace";
import { AssistanceRequestStart } from "./AssistanceRequestStart";
import { ConsentScope } from "./AssistanceNeedForm";
import { assistanceHref, readAssistanceRefs, rememberAssistance, type AssistanceReference } from "./clientAssistanceState";
import "./clientAssistance.css";

const DemoPage = isMock ? lazy(() => import("./ClientAssistanceDemo").then((m) => ({ default: m.ClientAssistanceDemo }))) : null;

export type AssistancePageLocation = {
  id?: string;
  draftId?: string;
  initial: NeedFields;
  newRequest: boolean;
};

export function ClientAssistancePage() {
  useTitle("Помощь с кредитом");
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
  return (
    <div className="application-page client-assistance">
      <Link className="back" to={draftId ? `/cabinet/applications/${encodeURIComponent(draftId)}` : "/cabinet/products"}>
        {draftId ? "К заявке" : "К подбору кредита"}
      </Link>
      <header className="page-head">
        <h1>{id ? "Помощь с кредитом" : "Помогите подобрать кредит"}</h1>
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
  const { user } = useSession();
  const orgId = user?.organization?.id;
  const refs = orgId ? readAssistanceRefs(orgId) : [];
  const forDraft = draftId && !newRequest ? refs.find((candidate) => candidate.applicationId === draftId) : undefined;
  const viewedId = id ?? forDraft?.id;

  if (viewedId) return <LiveAssistanceDetails id={viewedId} />;
  return <LiveAssistanceStart draftId={draftId} initial={initial} refs={refs} />;
}

function LiveAssistanceStart({ draftId, initial, refs }: { draftId?: string; initial: NeedFields; refs: AssistanceReference[] }) {
  const { user } = useSession();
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
    if (user?.organization) {
      rememberAssistance(user.organization.id, { id: result.assistance_id, applicationId: result.scope.application_id, createdAt: result.created_at });
    }
    navigate(assistanceHref({ id: result.assistance_id }), { replace: true });
  }

  return (
    <AssistanceRequestStart draftId={draftId} initial={initial} request={request}>
      {!draftId && (
        <section className="panel assistance-panel">
          <h2>Мои запросы</h2>
          <p className="muted">Здесь только ссылки, сохранённые в этом браузере в текущей сессии. После выхода история очищается. Ранее созданный запрос можно открыть по его сохранённой ссылке; если ссылки нет, обратитесь в банк.</p>
          {refs.length === 0 && <p>В этой сессии нет сохранённых ссылок.</p>}
          <ul className="assistance-history">
            {refs.map((ref) => (
              <li key={ref.id}>
                <Link to={assistanceHref({ id: ref.id })}>{ref.applicationId ? `Помощь с заявкой №${caseNumber(ref.applicationId)}` : "Подбор кредита"}</Link>
                {ref.createdAt && <time dateTime={ref.createdAt}>{dateTime(ref.createdAt)}</time>}
              </li>
            ))}
          </ul>
        </section>
      )}
    </AssistanceRequestStart>
  );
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
    case "ACTIVE": return ["Агент работает с вашим запросом", "Можно проверить заявку или отозвать доступ."];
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

  useEffect(() => {
    const org = user?.organization;
    if (!org || !item) return;
    const old = readAssistanceRefs(org.id).find((row) => row.id === item.assistance_id);
    if (!old || old.applicationId !== item.scope.application_id) {
      rememberAssistance(org.id, { id: item.assistance_id, applicationId: item.scope.application_id, createdAt: item.created_at });
    }
  }, [user, item]);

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
  return (
    <>
      <section className="panel assistance-panel">
        <div aria-live="polite"><h2>{title}</h2><p>{note}</p></div>
        <ErrorNote error={error} onRetry={load} />
        <div className="form-actions">
          {item.close_reason !== "DRAFT_DELETED" && applicationId
            ? <Link to={`/cabinet/applications/${applicationId}`} className="btn btn-primary">Открыть заявку</Link>
            : <Link to="/cabinet/products" className="btn btn-primary">Продолжить самостоятельно</Link>}
          {item.lifecycle === "OPEN" && <button type="button" className="btn btn-secondary" disabled={cancel.busy} onClick={() => void load()}>Обновить статус</button>}
          {item.lifecycle === "OPEN" && !confirming && <button type="button" className="btn btn-quiet" onClick={() => setConfirming(true)}>Прекратить помощь</button>}
          {item.lifecycle === "CLOSED" && applicationId && item.close_reason === "CLIENT_CANCELLED" &&
            <Link className="btn btn-secondary" to={assistanceHref({ draft: applicationId, new: "1" })}>Запросить помощь снова</Link>}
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
      {item.lifecycle === "OPEN" && <AssistanceWorkspace id={item.assistance_id} agent={false} />}
      <section className="panel assistance-panel"><ConsentScope applicationId={applicationId} company={user?.organization?.name} closed={item.lifecycle === "CLOSED"} /></section>
    </>
  );
}
