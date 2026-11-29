import { AttachmentRegister } from "../../components/AttachmentRegister";
import { CompanySnapshot } from "../../components/CompanySnapshot";
import { AgentApplication } from "../partner/AgentApplication";
import { AgentCollection } from "../partner/Collection";
import { AttachmentRow } from "../../components/AttachmentRow";
import { useCallback, useEffect, useRef, useState } from "react";
import { ActiveFilters } from "../../components/ActiveFilters";
import { Link, useParams } from "react-router-dom";
import { workflowApi } from "../../api/http";
import type { components } from "../../api/generated/assistance-workflow";
import { ApiError, call } from "../../api/problem";
import { useSession } from "../../auth/session";
import { MoneyInput, TermInput } from "../../components/inputs";
import { Dl, ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { date, dateTime, money, months, rub, moneyInputIssueMessage, type MoneyInputIssue } from "../../lib/format";
import { limitCodePoints, PURPOSE_DESCRIPTION_MAX, uploadPeriodFits, validatePurposeDescription } from "../../lib/applicationValidation";
import { assistanceHistoryLabel, documentLabel, purposeLabel, purposeOrder, legalFormLabel, taxRegimeLabel, financialBasisLabel, infoFieldLabel } from "../../lib/labels";
import { productName } from "../../lib/presentation";
import { etag, useIntents, usePolling } from "../../lib/util";
import { MAX_COMPARISON } from "../agent/agentWorkflow";
import { DocumentViewer } from "../../components/DocumentViewer";
import { DocumentRequests } from "./DocumentRequests";
import { AssistanceDocumentUpload } from "./AssistanceDocumentUpload";
import { RecommendationCard, RecommendationReason, recommendationTerms } from "./AssistanceRecommendation";
import { ReturnForm } from "./ReturnForm";
import { CreditRequestEditor } from "./CreditRequest";
import { isCompanyReplyField, mergeRequestedProfile } from "./clientInfoReply";
import "./clientAssistance.css";
import { AssistanceNeedForm, NeedSummary } from "./AssistanceNeedForm";

type S = components["schemas"];
type Workspace = S["Workspace"];
type Mutation = (operation: "need" | "recommendations" | "recommendation-review" | "packages" | "package-review" | "complete" | "document-requests" | "document-review", version: number, body?: S["CreateNeed"] | S["RecommendationInput"] | S["RecommendationReview"] | S["PackageInput"] | S["PackageReview"] | S["DocumentRequestInput"] | S["DocumentReview"]) => Promise<void>;
const status = { AWAITING_CLIENT: "Подготовлено к решению агента", ACCEPTED: "Выбор подтверждён", REJECTED: "Возвращено агенту", STALE: "Устарело — нужна новая версия", CANCELLED: "Отменено", APPLIED: "Изменения применены" };
const publicBase = "/client/assistances/{assistance_id}/workspace";
const agentBase = "/agent/assignments/{assignment_id}/workspace";

export function AgentWorkspacePage() {
  const { id = "" } = useParams();
  useTitle("Сопровождение клиента");
  return <><Link className="back" to="/agent/assignments">Все сопровождения</Link><h1>Сопровождение клиента</h1><AssistanceWorkspace id={id} agent /></>;
}

export function AssistanceWorkspace({ id, agent }: { id: string; agent: boolean }) {
  return <WorkspaceContents key={`${agent}:${id}`} id={id} agent={agent} />;
}

function WorkspaceContents({ id, agent }: { id: string; agent: boolean }) {
  const [workspace, setWorkspace] = useState<Workspace | null>(null);
  const [error, setError] = useState<unknown>(null);
  const revision = useRef(0);
  const action = useAction();
  const intents = useIntents();
  const path = { assistance_id: id, assignment_id: id };
  const load = useCallback(async () => {
    const current = ++revision.current;
    try {
      const next = await call(workflowApi.GET(agent ? agentBase : publicBase, { params: { path: { assistance_id: id, assignment_id: id } } }));
      if (current === revision.current) { setWorkspace(next); setError(null); }
    } catch (e) {
      if (current !== revision.current) return;
      setError(e);
      if (e instanceof ApiError && e.status >= 400 && e.status < 500 && ![408, 429].includes(e.status)) setWorkspace(null);
    }
  }, [id, agent]);
  useEffect(() => { setWorkspace(null); void load(); return () => { revision.current++; }; }, [load]);
  usePolling(load, 5000, !action.busy && workspace?.assistance.lifecycle !== "CLOSED");

  const mutate: Mutation = async (operation, version, body) => {
    await action.run(async () => {
      try {
        const identity = `${operation}:${version}:${JSON.stringify(body ?? {})}`;
        await intents(identity).send(async (key) => {
          const params = { path, header: { "Idempotency-Key": key, "If-Match": etag(version) } };
          switch (operation) {
            case "document-requests": return call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/document-requests", { params, body: body as S["DocumentRequestInput"] }));
            case "document-review": return call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/document-review", { params, body: body as S["DocumentReview"] }));
            case "need": return call(workflowApi.PUT("/client/assistances/{assistance_id}/workspace/need", { params, body: body as S["CreateNeed"] }));
            case "recommendations": return call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/recommendations", { params, body: body as S["RecommendationInput"] }));
            case "recommendation-review": return call(workflowApi.POST(agent ? "/agent/assignments/{assignment_id}/workspace/recommendation-review" : "/client/assistances/{assistance_id}/workspace/recommendation-review", { params, body: body as S["RecommendationReview"] }));
            case "packages": return call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/packages", { params, body: body as S["PackageInput"] }));
            case "package-review": return call(workflowApi.POST(agent ? "/agent/assignments/{assignment_id}/workspace/package-review" : "/client/assistances/{assistance_id}/workspace/package-review", { params, body: body as S["PackageReview"] }));
            case "complete": return call(workflowApi.POST("/client/assistances/{assistance_id}/workspace/complete", { params }));
          }
        });
      } catch (e) {
        if (e instanceof ApiError && ([401, 403, 404, 409, 410, 412].includes(e.status) || operation === "recommendations" && e.status === 422)) await load();
        throw e;
      }
      await load();
    });
  };
  async function loadDocument(document: S["DocumentMetadata"], download: boolean) {
    return call(workflowApi.GET(agent ? "/agent/assignments/{assignment_id}/workspace/documents/{document_id}" : "/client/assistances/{assistance_id}/workspace/documents/{document_id}", { params: { path: { ...path, document_id: document.id }, query: { download } }, parseAs: "blob" }));
  }
  const profileIssue = [error, action.error].some(failure => failure instanceof ApiError &&
    ["COMPANY_NOT_FOUND", "INVALID_PROFILE", "INVALID_COMPANY_PROFILE"].includes(failure.code ?? ""));
  const profileLink = !agent && profileIssue && <Link to="/cabinet/company">Дополнить профиль компании</Link>;
  if (!workspace) return error ? <><ErrorNote error={error} onRetry={load} />{profileLink}</> : <Loading label="Загружаем данные сопровождения…" />;
  const active = workspace.assistance.lifecycle === "OPEN";
  const busy = action.busy || !!error;
  const app = workspace.application;
  const editable = active && app && !app.pending_action && (app.status === "DRAFT" || app.status === "NEEDS_INFO" && !!app.info_request);
  if (!active) return <section className="panel">
    <h2>История работы</h2>
    {workspace.history?.length ? <ul>{workspace.history.map(entry =>
      <li key={entry.stage + ":" + entry.resource_id}>{dateTime(entry.occurred_at)} · {assistanceHistoryLabel[entry.stage]}</li>)}</ul>
      : <p>Подтверждённых действий по заявке ещё нет.</p>}
  </section>;
  const recommendation = workspace.recommendation && <RecommendationReview key={workspace.recommendation.id} workspace={workspace} agent={agent} busy={busy} mutate={mutate} />;
  return <div className="assistance-workspace">
    <ErrorNote error={error} onRetry={load} /><ErrorNote error={action.error} />{profileLink}
    {agent && workspace.application && <><AgentApplication caseId={id} base={`/agent/assignments/${id}/workspace/application`} /><AgentCollection id={workspace.assistance.assistance_id} company={workspace.application.company} path={`/agent/assignments/${id}/workspace/collection`} /></>}
    {workspace.recommendation?.status === "AWAITING_CLIENT" && recommendation}
    {workspace.change_set && <PackageReview key={workspace.change_set.id} workspace={workspace} agent={agent} busy={busy} mutate={mutate} />}
    {workspace.recommendation?.status !== "AWAITING_CLIENT" && recommendation}
    <section className="panel"><h2>{workspace.profile.name}</h2><NeedSummary need={workspace.need} />
      {agent && <details><summary>Сведения о компании</summary><CompanySnapshot company={workspace.profile} /></details>}
      {workspace.application && <p>{agent ? "Заявка" : <Link to={`/cabinet/applications/${workspace.application.id}`}>Открыть заявку</Link>} · {workspace.application.stage_label}</p>}
      {!agent && active && <details><summary>Уточнить потребность</summary><AssistanceNeedForm key={workspace.need.need_version} initial={workspace.need} busy={busy} button="Сохранить потребность" onSubmit={(need) => void mutate("need", workspace.need.need_version, need)} /></details>}
      {!agent && active && !workspace.application && <button className="btn btn-quiet" disabled={busy} onClick={() => void mutate("complete", workspace.assistance.request_version)}>Завершить подбор без заявки</button>}
    </section>
    {agent && (!app || app.status === "DRAFT" && !app.pending_action) && <RecommendationForm key={`${workspace.need.need_version}:${workspace.profile_version}`} workspace={workspace} busy={busy} mutate={mutate} />}
    <DocumentRequests workspace={workspace} agent={agent} id={id} busy={busy} mutate={mutate} reload={load} />
    {agent && editable && <PackageEditor key={app.id} workspace={workspace} busy={busy} mutate={mutate} />}
    {!!workspace.history?.length && <details className="panel"><summary>История сопровождения</summary>{workspace.history.map((entry)=><p key={entry.stage+":"+entry.resource_id}>{dateTime(entry.occurred_at)} · {assistanceHistoryLabel[entry.stage]}</p>)}</details>}
    {(app?.documents.length || workspace.prepared_documents.length || (agent && editable)) ? <section className="panel"><h2>Документы</h2>
      <AttachmentRegister label="Файлы заявки">{[...(workspace.application?.documents ?? []), ...workspace.prepared_documents].map((document) => <li key={document.id}><DocumentViewer
        name={document.file_name} contentType={document.content_type} disabled={busy} load={download => loadDocument(document, download)}
        detail={<>{documentLabel[document.document_type]}{workspace.prepared_documents.some((d) => d.id === document.id) && " · Ещё не применён к заявке"}</>} /></li>)}</AttachmentRegister>
      {agent && editable && <AssistanceDocumentUpload key={`${app.id}:${app.info_request?.id ?? ""}`} disabled={busy} id={id} workspace={workspace} reload={load} />}
    </section> : null}
  </div>;
}

function ProductSummary({ product }: { product: S["Product"] }) {
  return <Dl items={recommendationTerms(product).map(([, label, value]) => [label, value])} />;
}

const needFieldLabel: Record<S["RecommendationCheck"]["missing_fields"][number], string> = {
  purpose: "цель кредита", purpose_description: "на что пойдут деньги", requested_amount_kopecks: "сумма", requested_term_months: "срок",
};

function Limitations({ match }: { match: S["RecommendationProductMatch"] }) {
  function label(item: S["RecommendationLimitation"]) {
    switch (item.code) {
      case "PURPOSE_UNSUPPORTED": return "Продукт не финансирует выбранную цель.";
      case "AMOUNT_BELOW_MIN": return `Запрошенная сумма меньше минимума продукта${item.limit == null ? "" : ` (${money(rub(item.limit), true)})`}.`;
      case "AMOUNT_ABOVE_MAX": return `Запрошенная сумма превышает максимум продукта${item.limit == null ? "" : ` (${money(rub(item.limit), true)})`}.`;
      case "TERM_BELOW_MIN": return `Запрошенный срок короче минимального${item.limit == null ? "" : ` (${months(item.limit)})`}.`;
      case "TERM_ABOVE_MAX": return `Запрошенный срок длиннее максимального${item.limit == null ? "" : ` (${months(item.limit)})`}.`;
    }
  }
  return <ul>{match.limitations.map(item => <li key={item.code}>{label(item)}</li>)}</ul>;
}
function RecommendationForm({ workspace: w, busy, mutate }: { workspace: Workspace; busy: boolean; mutate: Mutation }) {
  const [selected, setSelected] = useState<S["ProductChoice"][]>([]);
  const [preferred, setPreferred] = useState("");
  const [kind, setKind] = useState<"PRODUCTS" | "NO_MATCH">("PRODUCTS");
  const [reason, setReason] = useState("");
  const [matchFilter, setMatchFilter] = useState("all");
  const check = w.recommendation_check;
  const matches = new Map(check?.products.map(match => [match.product_id, match]));
  const filteredProducts = w.products.filter(product => {
    if (!check || matchFilter === "all") return true;
    return matchFilter === "limited" ? !!matches.get(product.id)?.limitations.length : !matches.get(product.id)?.limitations.length;
  });
  const options = selected.filter((choice) => w.products.some((p) =>
    p.id === choice.product_id && p.version === choice.product_version && !matches.get(p.id)?.limitations.length));
  const stale = options.length !== selected.length;
  const hasMatch = check?.products.some(product => !product.limitations.length);
  const canSend = !busy && !check?.missing_fields.length && !!reason.trim() &&
    (kind === "NO_MATCH" ? !hasMatch : !stale && options.some((p) => p.product_id === preferred));

  function choose(next: S["ProductChoice"][]) {
    setSelected(next);
    if (!next.some((p) => p.product_id === preferred)) setPreferred(next[0]?.product_id ?? "");
  }

  return <section className="panel"><h2>Подготовить рекомендацию</h2>
    <form onSubmit={(e) => {
      e.preventDefault();
      if (!canSend) return;
      void mutate("recommendations", w.need.need_version, {
        need_version: w.need.need_version, profile_version: w.profile_version, kind, reason,
        options: kind === "PRODUCTS" ? options : [],
        ...(kind === "PRODUCTS" && { selected_product_id: preferred }),
      });
    }}>
      {!!check?.missing_fields.length && <p className="note note-warn">Клиенту нужно уточнить потребность: {check.missing_fields.map(key => needFieldLabel[key]).join(", ")}.</p>}
      {kind === "NO_MATCH" && hasMatch && <p className="note note-warn">В каталоге есть подходящие продукты. Выберите один для рекомендации.</p>}
      {kind === "PRODUCTS" && stale && <div className="note note-warn" role="status">
        Каталог изменился. Обновите сравнение и проверьте условия продуктов ещё раз.
        <button type="button" className="btn btn-quiet" onClick={() => choose(options)}>Обновить сравнение</button>
      </div>}
      <Field label="Результат подбора" htmlFor="recommendation-kind"><Select id="recommendation-kind" value={kind} disabled={busy} onChange={(e) => setKind(e.target.value as typeof kind)}><option value="PRODUCTS">Предложить продукты</option><option value="NO_MATCH">Подходящих продуктов нет</option></Select></Field>
      {kind === "PRODUCTS" && !!check && <Field label="Соответствие потребности" htmlFor="recommendation-filter">
        <Select id="recommendation-filter" value={matchFilter} onChange={event => setMatchFilter(event.target.value)}>
          <option value="all">Все продукты</option><option value="fit">Без выявленных ограничений</option><option value="limited">Есть ограничения</option>
        </Select>
      </Field>}
      {kind === "PRODUCTS" && !!check && <ActiveFilters
        filters={[{ key: "match", label: "Соответствие потребности", value: matchFilter !== "all" && (matchFilter === "fit" ? "Без выявленных ограничений" : "Есть ограничения"), controlId: "recommendation-filter", onRemove: () => setMatchFilter("all") }]}
        onReset={() => setMatchFilter("all")} resetControlId="recommendation-filter"
      />}
      {kind === "PRODUCTS" && <div className="comparison-products">{!filteredProducts.length && <p>Продуктов для выбранных условий нет.</p>}{filteredProducts.map((product) => {
        const included = selected.some((choice) => choice.product_id === product.id);
        const match = matches.get(product.id);
        return <details className="comparison-product" key={product.id}>
          <summary>
            <span>{productName(product.name)}</span>
            {included && <small>{preferred === product.id ? "Рекомендован" : "В сравнении"}</small>}
            {!included && match && <small>{match.limitations.length ? "Есть ограничения" : check?.missing_fields.length ? "Нужно уточнить потребность" : "Подходит по каталогу"}</small>}
          </summary>
          <div className="comparison-body">
            <ProductSummary product={product} />
            {!!match?.limitations.length && <Limitations match={match} />}
            <div className="comparison-choices">
              <label className="check">
                <input type="checkbox" disabled={busy || !included && (!!match?.limitations.length || selected.length >= MAX_COMPARISON)} checked={included}
                  onChange={(e) => choose(e.target.checked
                    ? [...selected, { product_id: product.id, product_version: product.version }]
                    : selected.filter((p) => p.product_id !== product.id))} />
                <span>Добавить в сравнение (до трёх)</span>
              </label>
              {included && <label className="check">
                <input type="radio" name="recommended-product" disabled={busy} checked={preferred === product.id} onChange={() => setPreferred(product.id)} />
                <span>Рекомендую этот продукт</span>
              </label>}
            </div>
          </div>
        </details>;
      })}</div>}
      <Field label={kind === "PRODUCTS" ? "Почему этот кредит подходит клиенту" : "Почему подходящих кредитов нет"} htmlFor="recommendation-reason" hint="Клиент увидит это пояснение. До 1000 символов."><textarea id="recommendation-reason" value={reason} maxLength={2000} required disabled={busy} onChange={(e) => setReason(limitCodePoints(e.target.value, 1000))} /></Field>
      <p>Рекомендация не означает одобрение банка. Неизвестные данные нужно уточнить у клиента.</p>
      <button className="btn btn-primary" disabled={!canSend}>Сохранить подбор</button>
    </form>
  </section>;
}
function RecommendationReview({ workspace: w, agent, busy, mutate }: { workspace: Workspace; agent: boolean; busy: boolean; mutate: Mutation }) {
  const rec = w.recommendation!;
  const [chosen, setChosen] = useState(rec.input.selected_product_id ?? "");
  const [move, setMove] = useState(false);
  const [returning, setReturning] = useState(false);
  const body = { recommendation_id: rec.id, recommendation_version: rec.version, need_version: w.need.need_version };
  const chosenProduct = w.products.find(product => product.id === chosen);
  const different = !!w.application && (chosen !== w.application.product_id || chosenProduct?.version !== w.application.product_version);
  const canChoose = agent && rec.status === "AWAITING_CLIENT";
  const canConfirm = canChoose && (!w.application || w.application.status === "DRAFT" && !w.application.pending_action);
  const confirmedProductId = rec.status === "ACCEPTED" && rec.application_id === w.application?.id
    ? w.application?.product_id
    : undefined;
  const selectedProductId = canConfirm ? chosenProduct?.id : confirmedProductId;
  const hasProducts = rec.input.kind === "PRODUCTS";
  const clientComparison = !agent && hasProducts;
  return <section className={clientComparison ? "panel recommendation-review" : "panel"}>
    <header>
      <h2>{hasProducts ? "Варианты от агента" : "Подходящих кредитов пока нет"}</h2>
      <p className="muted">{status[rec.status]} · <time dateTime={rec.created_at}>{dateTime(rec.created_at)}</time></p>
    </header>
    {clientComparison ? <RecommendationReason reason={rec.input.reason} /> : <p className="assistance-text">{rec.input.reason}</p>}
    {rec.status === "REJECTED" && rec.comment && <p className="assistance-text"><strong>Комментарий клиента</strong><br />{rec.comment}</p>}
    {!hasProducts && <p>Можно уточнить сумму, срок или цель и попросить агента повторить подбор.</p>}
    {!hasProducts && rec.no_match_products?.map(match => <div key={match.product_id}>
      <strong>{productName(match.product_name)}</strong><Limitations match={match} />
    </div>)}
    {hasProducts && <div className={clientComparison ? "recommendation-cards" : "assistance-products"}>
      {rec.input.options.map(option => {
        const product = w.products.find(p => p.id === option.product_id);
        const recommended = option.product_id === rec.input.selected_product_id;
        if (agent) {
          return <article className="assistance-option" key={option.product_id}>
            <h3>{product ? productName(product.name) : "Продукт больше недоступен"}</h3>
            {recommended && <strong>Агент рекомендует</strong>}
            {product && <ProductSummary product={product} />}
            {canConfirm && product && <label className="check"><input type="radio" name="agent-product-choice" disabled={busy}
              checked={chosen === option.product_id} onChange={() => { setChosen(option.product_id); setMove(false); }} />
              <span>Выбрать {productName(product.name)}</span>
            </label>}
          </article>;
        }
        return <RecommendationCard product={product} recommended={recommended}
          selected={option.product_id === selectedProductId} key={option.product_id}>
          {canConfirm && product && <label className="check"><input type="radio" name="client-product-choice"
            checked={chosen === option.product_id} onChange={() => { setChosen(option.product_id); setMove(false); }} />
            <span>Выбрать {productName(product.name)}</span>
          </label>}
        </RecommendationCard>;
      })}
    </div>}
    {canChoose && <>
      {canConfirm && hasProducts && different && <label className="check"><input type="checkbox" checked={move} onChange={e => setMove(e.target.checked)} />
        Создать новый черновик и перенести сопровождение. Старый черновик останется в кабинете клиента.
      </label>}
      {canConfirm && hasProducts && <p className="field-hint">Выбранные условия сохранятся в черновике. Отправить заявку в банк можно отдельно.</p>}
      <div className="form-actions">{canConfirm && hasProducts && <button className="btn btn-primary"
        disabled={busy || !w.products.some(p => p.id === chosen) || different && !move}
        onClick={() => void mutate("recommendation-review", rec.version, { ...body, product_id: chosen, move_assistance: move })}>Подтвердить выбор продукта</button>}
        {!returning && <button className="btn btn-secondary" disabled={busy} onClick={() => setReturning(true)}>Вернуть на доработку</button>}
      </div>
      {returning && <ReturnForm id="recommendation-comment" required={false} busy={busy} cancel={() => setReturning(false)}
        submit={comment => void mutate("recommendation-review", rec.version, { ...body, reject: true, comment })} />}
    </>}
  </section>;
}

type PackageProps = { workspace: Workspace; busy: boolean; mutate: Mutation };

function PackageEditor(props: PackageProps) {
  const [editingVersion, setEditingVersion] = useState<number>();
  const currentVersion = props.workspace.application!.version;
  const stale = editingVersion !== undefined && editingVersion !== currentVersion;
  return <>
    {stale && <div className="note note-warn" role="status">
      Заявка изменилась. Вы можете скопировать свои правки перед загрузкой новой версии.
      <button className="btn btn-secondary" type="button" onClick={() => setEditingVersion(undefined)}>Загрузить новую версию заявки</button>
    </div>}
    <PackageForm key={editingVersion ?? currentVersion} {...props} busy={props.busy || stale} onEdit={() => setEditingVersion((v) => v ?? currentVersion)} />
  </>;
}

type PackageMoney = number | MoneyInputIssue | undefined;
type MoneyField = "amount" | "revenue" | "profit" | "obligations";

function PackageForm({ workspace: w, busy, mutate, onEdit }: PackageProps & { onEdit: () => void }) {
  const [app] = useState(w.application!);
  const source = app.form ?? app.draft_fields;
  const [values, setValues] = useState<Record<MoneyField, PackageMoney>>({
    amount: app.form?.amount.amount_kopecks ?? app.draft_fields?.amount?.amount_kopecks,
    revenue: app.company.revenue_12m?.amount_kopecks,
    profit: app.company.profit_12m?.amount_kopecks,
    obligations: app.company.obligations?.amount_kopecks,
  });
  const [term, setTerm] = useState(String(app.form?.term_months ?? app.draft_fields?.term_months ?? ""));
  const [purpose, setPurpose] = useState<S["PurposeTag"] | "">(source?.purpose ?? "");
  const [description, setDescription] = useState(app.form?.purpose_description ?? app.draft_fields?.purpose_description ?? "");
  const [documents, setDocuments] = useState<string[]>([]);
  const [bindings, setBindings] = useState<Record<string, S["DocumentBinding"]>>({});
  const [editFinancial, setEditFinancial] = useState(false);
  const [credit, setCredit] = useState<S["CreditRequest"]>();
  const [creditValid, setCreditValid] = useState(true);
  const [copyProfile, setCopyProfile] = useState(false);
  const info = app.status === "NEEDS_INFO";
  if (app.status !== "DRAFT" && !info) return <p>Подготовка пакета доступна в черновике или при запросе данных банка.</p>;

  function issue(field: MoneyField) {
    const value = values[field];
    if (typeof value === "string") return moneyInputIssueMessage(value);
    if (field === "amount" && value === 0) return "Сумма кредита должна быть больше нуля.";
  }
  function moneyField(field: MoneyField, label: string) {
    const id = `package-${field}`;
    const value = values[field];
    const error = issue(field);
    return <Field label={label} htmlFor={id} error={error}>
      <MoneyInput id={id} allowNegative={field === "profit"} value={typeof value === "number" ? value : undefined}
        invalid={!!error} onChange={(amount, reason) => setValues((previous) => ({ ...previous, [field]: reason ?? amount ?? undefined }))} />
    </Field>;
  }
  const descriptionError = description || source?.purpose_description !== undefined || purpose !== source?.purpose
    ? validatePurposeDescription(purpose, description) : undefined;
  const product = w.products.find((p) => p.id === app.product_id);
  const maxTerm = product?.max_term_months ?? 2147483647;
  const minTerm = product?.min_term_months ?? 1;
  const termError = term && (!/^\d+$/.test(term) || Number(term) < minTerm || Number(term) > maxTerm)
    ? `Укажите срок от ${minTerm} до ${months(maxTerm)}.` : undefined;
  const requested = (w.document_requests ?? []).flatMap(request => request.items.flatMap(item => item.documents.map(document => ({ id: document.id, accepted: item.status === "ACCEPTED" && item.documents.at(-1)?.id === document.id }))));
  const attachmentOptions = [...app.documents, ...w.prepared_documents.filter(document => !requested.some(item => item.id === document.id) || requested.some(item => item.id === document.id && item.accepted))];
  const bindingRequirements = (info ? app.info_request?.requirements : app.requirements_plan?.items)?.filter(item => item.kind === "DOCUMENT") ?? [];
  const selectedDocuments = [...new Set([...documents, ...(credit?.securities.flatMap(security => security.document_ids) ?? [])])];
  const missingPeriod = selectedDocuments.some(id => {
    const binding = bindings[id];
    const requirement = bindingRequirements.find(item => item.id === binding?.requirement_id);
    const document = attachmentOptions.find(doc => doc.id === id);
    return requirement?.period && (!binding.coverage_period || !uploadPeriodFits(requirement.period,
      binding.coverage_period.from, binding.coverage_period.to, requirement.code === "CASH_FLOW" && document?.document_type === "BANK_STATEMENT"));
  });
  const lostAttachment = selectedDocuments.some(id => !attachmentOptions.some(doc => doc.id === id));
  const profileFields = (app.info_request?.requirements ?? []).map(r => r.field_path).filter(isCompanyReplyField);
  const requestedProfile = mergeRequestedProfile(app.company, w.profile, profileFields);
  const company = copyProfile ? requestedProfile.company : app.company;
  const includeDescription = !!description || !!source?.purpose_description;
  const empty = !purpose && !includeDescription && values.amount === undefined && !term && !editFinancial && !copyProfile && !credit && !selectedDocuments.length;
  const invalid = !!(empty || !creditValid || missingPeriod || lostAttachment || termError || descriptionError || issue("amount") || editFinancial && (issue("revenue") || issue("profit") || issue("obligations")));
  return <section className="panel"><h2>Подготовить пакет изменений</h2>{app.info_request && <>
    <p>Банк запрашивает: {app.info_request.message}</p>
    <ul>{(app.info_request.requirements?.map(item => item.label) ?? [
      ...app.info_request.required_fields.map(field => infoFieldLabel[field]),
      ...app.info_request.required_document_types.map(type => documentLabel[type]),
    ]).map(label => <li key={label}>{label}</li>)}</ul>
  </>}
    <form onChange={onEdit} onSubmit={(e) => {
      e.preventDefault();
      if (busy || invalid || app.version !== w.application?.version) return;
      const { amount, revenue, profit, obligations } = values;
      void mutate("packages", app.version, {
        base_application_version: app.version,
        context: info ? "INFO_RESPONSE" : "SUBMISSION",
        ...(info && { request_id: app.info_request?.id }),
        patch: {
          ...(typeof amount === "number" && { amount: rub(amount) }),
          ...(term.trim() ? { term_months: Number(term) } : {}),
          ...(purpose && { purpose }), ...(includeDescription && { purpose_description: description }),
          ...(credit && { credit_request: credit }),
          ...((editFinancial || copyProfile) && { company: {
            ...company,
            ...(editFinancial && {
              revenue_12m: typeof revenue === "number" ? rub(revenue) : undefined,
              profit_12m: typeof profit === "number" ? rub(profit) : undefined,
              obligations: typeof obligations === "number" ? rub(obligations) : undefined,
            }),
          } }),
        },
        document_ids: selectedDocuments,
        document_bindings: selectedDocuments.flatMap(id => bindings[id] ? [bindings[id]] : []),
      });
    }}>
      <div className="form-grid">
        {moneyField("amount", "Сумма, ₽")}
        <Field label="Срок, месяцев" htmlFor="package-term" error={termError}><TermInput id="package-term" maxMonths={maxTerm} value={term} onChange={(e) => setTerm(e.target.value)} /></Field>
      </div>
      <Field label="Цель" htmlFor="package-purpose"><Select id="package-purpose" value={purpose} onChange={(e) => setPurpose(e.target.value as typeof purpose)}><option value="" disabled={!!source?.purpose}>Не указана</option>{purposeOrder.map((key) => <option key={key} value={key}>{purposeLabel[key]}</option>)}</Select></Field>
      <Field label="На что пойдут деньги" htmlFor="package-description" error={descriptionError}><textarea id="package-description" value={description} maxLength={2 * PURPOSE_DESCRIPTION_MAX} onChange={(e) => setDescription(limitCodePoints(e.target.value, PURPOSE_DESCRIPTION_MAX))} /></Field>
      <label className="check"><input type="checkbox" checked={editFinancial} onChange={(e) => setEditFinancial(e.target.checked)} />Предложить уточнение финансовых данных заявки</label>
      <div hidden={!editFinancial}><div className="form-grid">
        {moneyField("revenue", "Выручка, ₽")}
        {moneyField("profit", "Прибыль / убыток, ₽")}
        {moneyField("obligations", "Обязательства, ₽")}
      </div></div>
      {profileFields.length > 0 && <label className="check">
        <input type="checkbox" disabled={!!requestedProfile.missing.length} checked={copyProfile} onChange={event => setCopyProfile(event.target.checked)} />
        {requestedProfile.missing.length ? "Клиенту нужно дополнить запрошенные сведения в профиле компании" : "Включить запрошенные сведения из текущего профиля компании"}
      </label>}
      {(source?.credit_request || !!product?.security_kinds?.length || (product?.financing_modes?.length ?? 0) > 1) && <CreditRequestEditor
        product={product ?? null} request={source?.credit_request} documents={attachmentOptions}
        onChange={(value, valid) => { onEdit(); setCredit(value); setCreditValid(valid); }} />}
      {attachmentOptions.length > 0 && <fieldset><legend>Документы для пакета</legend>
        {attachmentOptions.map(document => <div key={document.id}><label className="check">
          <input type="checkbox" checked={selectedDocuments.includes(document.id)} disabled={credit?.securities.some(security => security.document_ids.includes(document.id))}
            onChange={e => setDocuments(e.target.checked ? [...documents, document.id] : documents.filter(id => id !== document.id))} />
          {document.file_name} · {documentLabel[document.document_type]}
        </label>
          {selectedDocuments.includes(document.id) && w.prepared_documents.some(d => d.id === document.id) && requested.some(d => d.id === document.id) && bindingRequirements.length > 0 && <Field label="Требование для файла" htmlFor={`binding-${document.id}`}><Select id={`binding-${document.id}`} value={bindings[document.id]?.requirement_id ?? document.requirement_id ?? ""} onChange={event => {
            const requirement = bindingRequirements.find(r => r.id === event.target.value);
            setBindings(previous => { const next = { ...previous }; if (requirement) next[document.id] = { document_id: document.id, requirement_id: requirement.id, ...(requirement.period && { coverage_period: document.coverage_period ?? { from: "", to: "" } }) }; else delete next[document.id]; return next; });
          }}><option value="">Из метаданных загрузки</option>{bindingRequirements.filter(r => r.accepted_document_types.includes(document.document_type)).map(r => <option key={r.id} value={r.id}>{r.label}</option>)}</Select></Field>}
          {selectedDocuments.includes(document.id) && bindings[document.id]?.coverage_period && !document.coverage_period &&
            <fieldset><legend>Период в файле {document.file_name}</legend>
              {(["from", "to"] as const).map(side => <label key={side}>{side === "from" ? "С" : "По"} <input type="date" required
                value={bindings[document.id].coverage_period![side]} onChange={event => {
                  const value = event.target.value;
                  setBindings(previous => ({ ...previous, [document.id]: { ...previous[document.id],
                    coverage_period: { ...previous[document.id].coverage_period!, [side]: value } } }));
                }} /></label>)}
            </fieldset>}
        </div>)}
      </fieldset>}
      {lostAttachment && <div className="note note-warn">Один из выбранных документов больше недоступен. Обновите документы обеспечения или загрузите файл заново.
        <button type="button" className="btn btn-quiet" onClick={() => setDocuments(documents.filter(id => attachmentOptions.some(doc => doc.id === id)))}>Убрать недоступные вложения</button>
      </div>}
      <p>Сохраните пакет, затем примените изменения или отправьте их в банк.</p>
      <button className="btn btn-primary" disabled={busy || invalid}>Сохранить подготовленный пакет</button>
    </form>
  </section>;
}
function PackageReview({ workspace: w, agent, busy, mutate }: { workspace: Workspace; agent: boolean; busy: boolean; mutate: Mutation }) {
  const { user } = useSession();
  const [returning, setReturning] = useState(false);
  const p = w.change_set!;
  const a = w.application;
  const patch = p.input.patch ?? {};
  const before = p.before.form ?? p.before.draft_fields;
  const unknown = "Не указано";
  const rows: [string, string, string][] = [];
  function compare(label: string, oldValue: string, newValue: string) {
    if (oldValue !== newValue) rows.push([label, oldValue, newValue]);
  }
  if (patch.amount) compare("Сумма кредита", money(before?.amount, true), money(patch.amount, true));
  if (patch.term_months !== undefined) compare("Срок", months(before?.term_months), months(patch.term_months));
  if (patch.purpose) compare("Цель", before?.purpose ? purposeLabel[before.purpose] : unknown, purposeLabel[patch.purpose]);
  if (patch.purpose_description !== undefined) compare("На что пойдут деньги", before?.purpose_description || unknown, patch.purpose_description || unknown);
  if (patch.company) {
    const oldFields = companyFields(p.before.company);
    for (const [label, value] of Object.entries(companyFields(patch.company))) compare(label, oldFields[label], value);
  }
  const waiting = p.status === "AWAITING_CLIENT";
  const saved = p.status === "APPLIED" && p.applied_action === "APPLY";
  const applicable = !a?.pending_action && (p.input.context === "INFO_RESPONSE"
    ? a?.status === "NEEDS_INFO" && a.info_request?.id === p.input.request_id : a?.status === "DRAFT");
  const actionable = agent && a && applicable && (waiting || saved && p.applied_application_version === a.version);
  const response = p.input.context === "INFO_RESPONSE";
  const stateLabel = p.applied_action === "SUBMIT" ? "Заявка отправлена в банк" : p.applied_action === "ANSWER" ? "Ответ отправлен в банк" : status[p.status];
  function review(action: S["PackageReview"]["action"], comment?: string) {
    if (a) void mutate("package-review", p.version, { change_set_id: p.id, change_set_version: p.version, application_version: a.version, action, comment });
  }
  return <section className="panel">
    <header><h2>{response ? "Ответ на запрос банка" : "Что предложил агент"}</h2>
      <p className="muted">{stateLabel} · {dateTime(p.created_at)}</p>
    </header>
    {response && a?.info_request?.id === p.input.request_id && a?.info_request && <p className="assistance-text"><strong>Что запросил банк</strong><br />{a.info_request.message}</p>}
    {p.comment && p.status === "REJECTED" && <p className="assistance-text"><strong>Комментарий клиента</strong><br />{p.comment}</p>}
    {rows.length > 0 && <table className="assistance-comparison" aria-label="Изменения в заявке">
      <thead><tr><th scope="col">Данные</th><th scope="col">Было</th><th scope="col">Станет</th></tr></thead>
      <tbody>{rows.map(([label, oldValue, newValue]) => <tr key={label}><th scope="row">{label}</th><td>{oldValue}</td><td>{newValue}</td></tr>)}</tbody>
    </table>}
    {patch.credit_request && <div className="form-grid"><section><h3>Обеспечение и условия до изменений</h3><PackageCredit value={before?.credit_request} documents={p.before.documents} /></section>
      <section><h3>Предлагаемые условия</h3><PackageCredit value={patch.credit_request} documents={[...p.before.documents, ...p.documents]} /></section></div>}
    {p.documents.length > 0 && <AttachmentRegister label="Приложенные документы">
      {p.documents.map(d => <li key={d.id}><AttachmentRow name={d.file_name} detail={documentLabel[d.document_type]} /></li>)}
    </AttachmentRegister>}
    {!rows.length && !patch.credit_request && !p.documents.length && <p>Агент предлагает оставить текущие данные заявки.</p>}
    {actionable && <>
      <p className="field-hint">{saved ? (response ? "Пакет ответа подтверждён. Можно отправить его в банк." : "Изменения сохранены в заявке.") : "Можно сохранить изменения для проверки или сразу отправить их в банк."}
        {!response && !agent && user?.can_submit !== true && " Отправка доступна уполномоченному сотруднику компании."}</p>
      <div className="form-actions">
        {waiting && <button className="btn btn-primary" disabled={busy} onClick={() => review("APPLY")}>Сохранить без отправки</button>}
        <button className={saved ? "btn btn-primary" : "btn btn-secondary"} disabled={busy || !response && !agent && user?.can_submit !== true}
          onClick={() => review(response ? "ANSWER" : "SUBMIT")}>{response ? "Отправить ответ в банк" : "Отправить заявку в банк"}</button>
        {waiting && !returning && <button className="btn btn-quiet" disabled={busy} onClick={() => setReturning(true)}>Вернуть на доработку</button>}
      </div>
      {waiting && returning && <ReturnForm id="package-comment" required={false} busy={busy} submit={comment => review("REJECT", comment)} cancel={() => setReturning(false)} />}
    </>}
  </section>;
}

function companyFields(p: S["CompanyProfile"]): Record<string, string> {
  const vat = { UNKNOWN: "не указан", EXEMPT: "освобождение", PAYER: "плательщик" };
  return {
    "Название компании": p.name, "ИНН": p.inn, "ОКВЭД": p.okved, "Дата регистрации": date(p.registered_at),
    "Правовая форма": p.legal_form ? legalFormLabel[p.legal_form] : "Не указано",
    "Выручка": money(p.revenue_12m, true), "Прибыль / убыток": money(p.profit_12m, true), "Обязательства": money(p.obligations, true),
    "Долг на дату": date(p.obligations_as_of),
    "Финансовый период": p.financial_period ? `${date(p.financial_period.from)} — ${date(p.financial_period.to)}` : "Не указан",
    "Источник данных": p.financial_basis ? financialBasisLabel[p.financial_basis] : "Не указан",
    "Налоговые периоды": p.tax_periods?.map(period =>
      `${date(period.from)} — ${period.to ? date(period.to) : "по настоящее время"} · ${period.regimes.map(r => taxRegimeLabel[r]).join(", ")} · НДС: ${vat[period.vat_status]}`
    ).join("\n") || "Не указаны",
  };
}

function PackageCredit({ value, documents }: { value?: S["CreditRequest"]; documents: S["DocumentMetadata"][] }) {
  return <><p>{value?.financing_mode === "NON_REVOLVING_LINE" ? "Невозобновляемая кредитная линия" : "Разовый кредит"}</p>{value?.securities.map((s, i) => <article key={i}><h4>{s.kind === "GUARANTEE" ? "Поручительство" : "Залог"}</h4><p>{s.provider_name}{s.provider_inn && ` · ИНН ${s.provider_inn}`}</p><p>{s.description}</p><p>Покрытие: {money(s.coverage_amount, true)}</p>{s.document_ids.length ? <AttachmentRegister label="Документы обеспечения">
    {s.document_ids.map(id => <li key={id}><AttachmentRow name={documents.find(doc => doc.id === id)?.file_name ?? "Файл обеспечения"} /></li>)}
  </AttachmentRegister> : <p>Документы не приложены</p>}</article>)}</>;
}
