import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useParams } from "react-router-dom";
import { workflowApi } from "../../api/http";
import type { components } from "../../api/generated/assistance-workflow";
import { ApiError, call } from "../../api/problem";
import { useSession } from "../../auth/session";
import { MoneyInput, TermInput } from "../../components/inputs";
import { Dl, ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { date, dateTime, money, months, rate, rub, moneyInputIssueMessage, type MoneyInputIssue } from "../../lib/format";
import { limitCodePoints, PURPOSE_DESCRIPTION_MAX, validatePurposeDescription } from "../../lib/applicationValidation";
import { assistanceHistoryLabel, documentLabel, purposeLabel, purposeOrder, legalFormLabel, taxRegimeLabel, financialBasisLabel } from "../../lib/labels";
import { etag, useIntents, usePolling } from "../../lib/util";
import { AssistanceNeedForm, NeedSummary } from "./AssistanceNeedForm";

type S = components["schemas"];
type Workspace = S["Workspace"];
type Mutation = (operation: "need" | "recommendations" | "recommendation-review" | "packages" | "package-review" | "complete", version: number, body?: S["CreateNeed"] | S["RecommendationInput"] | S["RecommendationReview"] | S["PackageInput"] | S["PackageReview"]) => Promise<void>;
const status = { AWAITING_CLIENT: "Ожидает подтверждения", ACCEPTED: "Выбор подтверждён", REJECTED: "Возвращено агенту", STALE: "Устарело — нужна новая версия", CANCELLED: "Отменено", APPLIED: "Изменения подтверждены" };
const publicBase = "/client/assistances/{assistance_id}/workspace";
const agentBase = "/agent/assignments/{assignment_id}/workspace";

export function AgentWorkspacePage() {
  const { id = "" } = useParams();
  useTitle("Сопровождение клиента");
  return <><Link className="back" to="/agent">Все сопровождения</Link><h1>Сопровождение клиента</h1><AssistanceWorkspace id={id} agent /></>;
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
  usePolling(load, 5000, !action.busy);

  const mutate: Mutation = async (operation, version, body) => {
    await action.run(async () => {
      try {
        const identity = `${operation}:${version}:${JSON.stringify(body ?? {})}`;
        await intents(identity).send(async (key) => {
          const params = { path, header: { "Idempotency-Key": key, "If-Match": etag(version) } };
          switch (operation) {
            case "need": return call(workflowApi.PUT("/client/assistances/{assistance_id}/workspace/need", { params, body: body as S["CreateNeed"] }));
            case "recommendations": return call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/recommendations", { params, body: body as S["RecommendationInput"] }));
            case "recommendation-review": return call(workflowApi.POST("/client/assistances/{assistance_id}/workspace/recommendation-review", { params, body: body as S["RecommendationReview"] }));
            case "packages": return call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/packages", { params, body: body as S["PackageInput"] }));
            case "package-review": return call(workflowApi.POST("/client/assistances/{assistance_id}/workspace/package-review", { params, body: body as S["PackageReview"] }));
            case "complete": return call(workflowApi.POST("/client/assistances/{assistance_id}/workspace/complete", { params }));
          }
        });
      } catch (e) {
        if (e instanceof ApiError && [401, 403, 404, 409, 410, 412].includes(e.status)) await load();
        throw e;
      }
      await load();
    });
  };
  async function download(document: S["DocumentMetadata"]) {
    await action.run(async () => {
      const blob = await call(workflowApi.GET(agent ? "/agent/assignments/{assignment_id}/workspace/documents/{document_id}" : "/client/assistances/{assistance_id}/workspace/documents/{document_id}", { params: { path: { ...path, document_id: document.id } }, parseAs: "blob" }));
      const url = URL.createObjectURL(blob);
      const anchor = window.document.createElement("a"); anchor.href = url; anchor.download = document.file_name; anchor.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    });
  }
  if (!workspace) return error ? <ErrorNote error={error} onRetry={load} /> : <Loading label="Загружаем данные сопровождения…" />;
  const active = workspace.assistance.lifecycle === "OPEN";
  const busy = action.busy || !!error;
  return <div className="assistance-workspace">
    <ErrorNote error={error} onRetry={load} /><ErrorNote error={action.error} />
    <section className="panel"><h2>{workspace.profile.name}</h2><NeedSummary need={workspace.need} />
      {workspace.application && <p>{agent ? `Заявка № ${workspace.application.id.slice(0, 8)}` : <Link to={`/cabinet/applications/${workspace.application.id}`}>Открыть заявку</Link>} · {workspace.application.stage_label}</p>}
      {!agent && active && <details><summary>Уточнить потребность</summary><AssistanceNeedForm key={workspace.need.need_version} initial={workspace.need} busy={busy} button="Сохранить потребность" onSubmit={(need) => void mutate("need", workspace.need.need_version, need)} /></details>}
      {!agent && active && !workspace.application && <button className="btn btn-quiet" disabled={busy} onClick={() => void mutate("complete", workspace.assistance.request_version)}>Завершить подбор без заявки</button>}
    </section>
    {workspace.recommendation && <RecommendationReview key={workspace.recommendation.id} workspace={workspace} agent={agent} busy={busy} mutate={mutate} />}
    {agent && active && <RecommendationForm key={`${workspace.need.need_version}:${workspace.profile_version}`} workspace={workspace} busy={busy} mutate={mutate} />}
    {workspace.change_set && <PackageReview key={workspace.change_set.id} workspace={workspace} agent={agent} busy={busy} mutate={mutate} />}
    {agent && active && workspace.application && <PackageEditor key={workspace.application.id} workspace={workspace} busy={busy} mutate={mutate} />}
    {!!workspace.history?.length && <section className="panel"><h2>История сопровождения</h2>{workspace.history.map((entry)=><p key={entry.stage+":"+entry.resource_id}>{dateTime(entry.occurred_at)} · {assistanceHistoryLabel[entry.stage]}</p>)}</section>}
    {(workspace.application || workspace.prepared_documents.length > 0) && <section className="panel"><h2>Документы</h2>
      {[...(workspace.application?.documents ?? []), ...workspace.prepared_documents].map((document) => <p key={document.id}><button className="btn btn-quiet" disabled={busy} onClick={() => void download(document)}>{document.file_name}</button> · {documentLabel[document.document_type]}{workspace.prepared_documents.some((d) => d.id === document.id) && " · Подготовлен агентом, ещё не применён"}</p>)}
      {agent && active && workspace.application && <StageUpload disabled={busy} id={id} workspace={workspace} reload={load} />}
    </section>}
  </div>;
}

function ProductSummary({ product }: { product: S["Product"] }) {
  return <Dl items={[["Сумма", `${money(product.min_amount)} — ${money(product.max_amount)}`], ["Срок", `${product.min_term_months}–${months(product.max_term_months)}`], ["Ставка из каталога", product.indicative_rate_bps === undefined ? "Банк определит индивидуально" : `${rate(product.indicative_rate_bps)} годовых, предварительно`], ["Документы", product.required_document_types.map((type) => documentLabel[type]).join(", ") || "Банк уточнит требования"]]} />;
}
function RecommendationForm({ workspace: w, busy, mutate }: { workspace: Workspace; busy: boolean; mutate: Mutation }) {
  const [selected, setSelected] = useState<S["ProductChoice"][]>([]);
  const [preferred, setPreferred] = useState("");
  const [kind, setKind] = useState<"PRODUCTS" | "NO_MATCH">("PRODUCTS");
  const [reason, setReason] = useState("");
  const options = selected.filter((choice) => w.products.some((p) =>
    p.id === choice.product_id && p.version === choice.product_version));
  const stale = options.length !== selected.length;
  const canSend = !busy && !!reason.trim() && (kind === "NO_MATCH" || !stale && options.some((p) => p.product_id === preferred));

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
      {kind === "PRODUCTS" && stale && <div className="note note-warn" role="status">
        Каталог изменился. Обновите сравнение и проверьте условия продуктов ещё раз.
        <button type="button" className="btn btn-quiet" onClick={() => choose(options)}>Обновить сравнение</button>
      </div>}
      <Field label="Результат подбора" htmlFor="recommendation-kind"><Select id="recommendation-kind" value={kind} disabled={busy} onChange={(e) => setKind(e.target.value as typeof kind)}><option value="PRODUCTS">Предложить продукты</option><option value="NO_MATCH">Подходящих продуктов нет</option></Select></Field>
      {kind === "PRODUCTS" && w.products.map((product) => {
        const included = selected.some((choice) => choice.product_id === product.id);
        return <details key={product.id}>
          <summary>{product.name}</summary><ProductSummary product={product} />
          <label className="check"><input type="checkbox" disabled={busy || selected.length >= 3 && !included} checked={included}
            onChange={(e) => choose(e.target.checked
              ? [...selected, { product_id: product.id, product_version: product.version }]
              : selected.filter((p) => p.product_id !== product.id))} />Добавить в сравнение (до трёх)</label>
          {included && <label className="check"><input type="radio" name="recommended-product" checked={preferred === product.id} onChange={() => setPreferred(product.id)} />Рекомендую этот продукт</label>}
        </details>;
      })}
      <Field label="Обоснование и ограничения" htmlFor="recommendation-reason"><textarea id="recommendation-reason" value={reason} maxLength={2000} required disabled={busy} onChange={(e) => setReason(limitCodePoints(e.target.value, 1000))} /></Field>
      <p>Рекомендация не означает одобрение банка. Неизвестные данные нужно уточнить у клиента.</p>
      <button className="btn btn-primary" disabled={!canSend}>Передать клиенту</button>
    </form>
  </section>;
}
function RecommendationReview({ workspace: w, agent, busy, mutate }: { workspace: Workspace; agent: boolean; busy: boolean; mutate: Mutation }) {
  const rec = w.recommendation!;
  const [chosen, setChosen] = useState(rec.input.selected_product_id ?? "");
  const [move, setMove] = useState(false);
  const [comment, setComment] = useState("");
  const body = { recommendation_id: rec.id, recommendation_version: rec.version, need_version: w.need.need_version };
  const different = !!w.application && chosen !== w.application.product_id;
  return <section className="panel"><h2>Рекомендация · {status[rec.status]}</h2><p>{rec.input.reason}</p><p>Подготовлена {dateTime(rec.created_at)}</p>
    {rec.input.kind === "NO_MATCH" && <p>Это результат подбора, а не отказ банка. Можно уточнить потребность или продолжить самостоятельно.</p>}
    {rec.input.options.map((option) => { const product = w.products.find((p) => p.id === option.product_id); return <article key={option.product_id}><h3>{product?.name ?? "Продукт больше недоступен"}</h3>{product && <ProductSummary product={product} />}{!agent && rec.status === "AWAITING_CLIENT" && product && <label className="check"><input type="radio" name="client-product-choice" checked={chosen === option.product_id} onChange={() => setChosen(option.product_id)} />Выбрать этот продукт</label>}</article>; })}
    {!agent && rec.status === "AWAITING_CLIENT" && <>
      {different && <label className="check"><input type="checkbox" checked={move} onChange={(e) => setMove(e.target.checked)} />Создать новый черновик и перенести сопровождение. Исходный черновик сохранится; доступ агента к нему прекратится.</label>}
      <Field label="Комментарий при возврате" htmlFor="recommendation-comment"><textarea id="recommendation-comment" value={comment} maxLength={2000} onChange={(e) => setComment(limitCodePoints(e.target.value, 1000))} /></Field>
      <div className="form-actions">{rec.input.kind === "PRODUCTS" && <button className="btn btn-primary" disabled={busy || !w.products.some((p) => p.id === chosen) || different && !move} onClick={() => void mutate("recommendation-review", rec.version, { ...body, product_id: chosen, move_assistance: move })}>Подтвердить выбор продукта</button>}<button className="btn btn-secondary" disabled={busy} onClick={() => void mutate("recommendation-review", rec.version, { ...body, reject: true, comment })}>Вернуть агенту</button></div>
      <p>Подтверждение создаёт или сохраняет черновик. Отправка в банк — отдельное действие.</p>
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
  const [values, setValues] = useState<Record<MoneyField, PackageMoney>>({
    amount: app.form?.amount.amount_kopecks ?? app.draft_fields?.amount?.amount_kopecks,
    revenue: app.company.revenue_12m?.amount_kopecks,
    profit: app.company.profit_12m?.amount_kopecks,
    obligations: app.company.obligations?.amount_kopecks,
  });
  const [term, setTerm] = useState(String(app.form?.term_months ?? app.draft_fields?.term_months ?? ""));
  const [purpose, setPurpose] = useState(app.form?.purpose ?? app.draft_fields?.purpose ?? "WORKING_CAPITAL");
  const [description, setDescription] = useState(app.form?.purpose_description ?? app.draft_fields?.purpose_description ?? "");
  const [documents, setDocuments] = useState<string[]>([]);
  const [editFinancial, setEditFinancial] = useState(false);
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
  const descriptionError = validatePurposeDescription(purpose, description);
  const product = w.products.find((p) => p.id === app.product_id);
  const maxTerm = product?.max_term_months ?? 60;
  const minTerm = product?.min_term_months ?? 1;
  const termError = term && (!/^\d+$/.test(term) || Number(term) < minTerm || Number(term) > maxTerm)
    ? `Укажите срок от ${minTerm} до ${months(maxTerm)}.` : undefined;
  const invalid = !!(termError || descriptionError || issue("amount") || editFinancial && (issue("revenue") || issue("profit") || issue("obligations")));
  return <section className="panel"><h2>Подготовить пакет изменений</h2>{app.info_request && <p>Банк запрашивает: {app.info_request.message}</p>}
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
          purpose, purpose_description: description,
          ...(editFinancial && { company: {
            ...app.company,
            revenue_12m: typeof revenue === "number" ? rub(revenue) : undefined,
            profit_12m: typeof profit === "number" ? rub(profit) : undefined,
            obligations: typeof obligations === "number" ? rub(obligations) : undefined,
          } }),
        },
        document_ids: documents,
      });
    }}>
      {moneyField("amount", "Сумма, ₽")}
      <Field label="Срок, месяцев" htmlFor="package-term" error={termError}><TermInput id="package-term" maxMonths={maxTerm} value={term} onChange={(e) => setTerm(e.target.value)} /></Field>
      <Field label="Цель" htmlFor="package-purpose"><Select id="package-purpose" value={purpose} onChange={(e) => setPurpose(e.target.value as typeof purpose)}>{purposeOrder.map((key) => <option key={key} value={key}>{purposeLabel[key]}</option>)}</Select></Field>
      <Field label="На что пойдут деньги" htmlFor="package-description" error={descriptionError}><textarea id="package-description" value={description} maxLength={2 * PURPOSE_DESCRIPTION_MAX} onChange={(e) => setDescription(limitCodePoints(e.target.value, PURPOSE_DESCRIPTION_MAX))} /></Field>
      <label className="check"><input type="checkbox" checked={editFinancial} onChange={(e) => setEditFinancial(e.target.checked)} />Предложить уточнение финансовых данных заявки</label>
      <div hidden={!editFinancial}><div className="form-grid">
        {moneyField("revenue", "Выручка, ₽")}
        {moneyField("profit", "Прибыль / убыток, ₽")}
        {moneyField("obligations", "Обязательства, ₽")}
      </div></div>
      {w.prepared_documents.map((document) => <label className="check" key={document.id}><input type="checkbox" checked={documents.includes(document.id)} onChange={(e) => setDocuments(e.target.checked ? [...documents, document.id] : documents.filter((id) => id !== document.id))} />{document.file_name}</label>)}
      <p>До подтверждения клиентом действующая заявка не изменится.</p>
      <button className="btn btn-primary" disabled={busy || invalid}>Передать пакет клиенту</button>
    </form>
  </section>;
}
function PackageReview({ workspace: w, agent, busy, mutate }: { workspace: Workspace; agent: boolean; busy: boolean; mutate: Mutation }) {
  const { user } = useSession();
  const [comment, setComment] = useState("");
  const p = w.change_set!;
  const a = w.application;
  const patch = p.input.patch ?? {};
  const changes: [string, ReactNode][] = [];
  if (patch.amount) changes.push(["Сумма", `${money(p.before.form?.amount ?? p.before.draft_fields?.amount, true)} → ${money(patch.amount, true)}`]);
  if (patch.term_months !== undefined) changes.push(["Срок", `${months(p.before.form?.term_months ?? p.before.draft_fields?.term_months)} → ${months(patch.term_months)}`]);
  if (patch.purpose) changes.push(["Цель", `${p.before.form?.purpose ? purposeLabel[p.before.form.purpose] : "Не указана"} → ${purposeLabel[patch.purpose]}`]);
  if (patch.purpose_description !== undefined) changes.push(["На что пойдут деньги", `${p.before.form?.purpose_description || "Не указано"} → ${patch.purpose_description || "Не указано"}`]);
  if (patch.company) for (const [field, label] of [["revenue_12m", "Выручка"], ["profit_12m", "Прибыль"], ["obligations", "Обязательства"]] as const) changes.push([label, `${money(p.before.company[field], true)} → ${money(patch.company[field], true)}`]);
  const actionable = !agent && a && (p.status === "AWAITING_CLIENT" || p.status === "APPLIED" && p.applied_action === "APPLY");
  function review(action: S["PackageReview"]["action"]) { if (a) void mutate("package-review", p.version, { change_set_id: p.id, change_set_version: p.version, application_version: a.version, action, comment }); }
  return <section className="panel"><h2>Пакет изменений · {status[p.status]}</h2><Dl items={changes} />
    {patch.company && <div className="form-grid"><section><h3>Данные компании до изменений</h3><PackageCompany profile={p.before.company} /></section><section><h3>Предлагаемые данные компании</h3><PackageCompany profile={patch.company} /></section></div>}
    {patch.credit_request && <div className="form-grid"><section><h3>Финансирование и обеспечение до изменений</h3><PackageCredit value={p.before.form?.credit_request ?? p.before.draft_fields?.credit_request} /></section><section><h3>Предлагаемые финансирование и обеспечение</h3><PackageCredit value={patch.credit_request} /></section></div>}
    {p.documents.map((d) => <p key={d.id}>Документ: {d.file_name} · {documentLabel[d.document_type]}</p>)}
    {actionable && <>
      <Field label="Комментарий при возврате" htmlFor="package-comment"><textarea id="package-comment" value={comment} maxLength={2000} onChange={(e) => setComment(limitCodePoints(e.target.value, 1000))} /></Field>
      <div className="form-actions">{p.status === "AWAITING_CLIENT" && <><button className="btn btn-primary" disabled={busy} onClick={() => review("APPLY")}>Подтвердить изменения без отправки</button><button className="btn btn-secondary" disabled={busy} onClick={() => review("REJECT")}>Вернуть агенту</button></>}
        {p.input.context === "SUBMISSION" ? <button className="btn btn-primary" disabled={busy || user?.can_submit !== true} onClick={() => review("SUBMIT")}>{p.status === "APPLIED" ? "Отправить подтверждённую заявку в банк" : "Подтвердить и отправить в банк"}</button> : <button className="btn btn-primary" disabled={busy} onClick={() => review("ANSWER")}>{p.status === "APPLIED" ? "Отправить подтверждённый ответ банку" : "Подтвердить и ответить банку"}</button>}
      </div><p>Подтверждение без отправки сохраняет изменения в кабинете. Банк получит их только после явно выбранной отправки.</p>
    </>}
  </section>;
}

function StageUpload({ id, workspace: w, reload, disabled }: { id: string; workspace: Workspace; reload: () => Promise<void>; disabled: boolean }) {
  const upload = useAction();
  const intents = useIntents();
  const app = w.application!;
  const types = [...new Set([...(w.products.find((p) => p.id === app.product_id)?.required_document_types ?? []), ...(app.info_request?.required_document_types ?? []), "GUARANTEE_AGREEMENT", "COLLATERAL_DOCUMENT"])] as S["DocumentMetadata"]["document_type"][];
  const [kind, setKind] = useState(types[0] ?? "BANK_STATEMENT");
  const [requirement, setRequirement] = useState("");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [file, setFile] = useState<File | null>(null);
  return <form onSubmit={(e) => { e.preventDefault(); if (!file || disabled) return; void upload.run(async () => {
    if (file.size === 0 || file.size > 5 * 1024 * 1024) throw new ApiError(422, "Выберите непустой файл до 5 MiB.");
    await intents(`${kind}:${file.name}:${file.size}:${file.lastModified}:${requirement}:${from}:${to}`).send((key) => call(workflowApi.POST("/agent/assignments/{assignment_id}/workspace/documents", { params: { path: { assignment_id: id }, header: { "Idempotency-Key": key } }, body: { document_type: kind, file: file as unknown as string }, bodySerializer: () => { const form = new FormData(); form.append("document_type", kind); if (requirement) { form.append("requirement_id", requirement); form.append("coverage_from", from); form.append("coverage_to", to); } form.append("file", file); return form; } })));
    setFile(null); await reload();
  }); }}>
    <h3>Подготовить документ для пакета</h3><p>Неподтверждённый документ хранится 24 часа. После истечения срока его нужно загрузить заново.</p>
    <Field label="Тип документа" htmlFor="agent-document-type"><Select id="agent-document-type" value={kind} onChange={(e) => setKind(e.target.value as typeof kind)}>{types.map((type) => <option key={type} value={type}>{documentLabel[type]}</option>)}</Select></Field>
    {!!app.requirements_plan?.items.length && <Field label="Требование" htmlFor="agent-document-requirement"><Select id="agent-document-requirement" value={requirement} onChange={(e) => setRequirement(e.target.value)}><option value="">Документ обеспечения / без периода</option>{app.requirements_plan.items.filter((r) => r.kind === "DOCUMENT").map((r) => <option key={r.id} value={r.id}>{r.label}</option>)}</Select></Field>}
    {requirement && <><Field label="Период с" htmlFor="agent-document-from"><input type="date" id="agent-document-from" value={from} required onChange={(e) => setFrom(e.target.value)} /></Field><Field label="Период по" htmlFor="agent-document-to"><input type="date" id="agent-document-to" value={to} required onChange={(e) => setTo(e.target.value)} /></Field></>}
    <input aria-label="Файл документа" type="file" onChange={(e) => setFile(e.target.files?.[0] ?? null)} /><ErrorNote error={upload.error} />
    <button className="btn btn-secondary" disabled={disabled || upload.busy || !file}>Загрузить для подтверждения клиентом</button>
  </form>;
}

function PackageCompany({ profile: p }: { profile: S["CompanyProfile"] }) {
  const unknown = "Не указано";
  return <><Dl items={[["ИНН", p.inn], ["Название", p.name], ["ОКВЭД", p.okved], ["Дата регистрации", date(p.registered_at)], ["Правовая форма", p.legal_form ? legalFormLabel[p.legal_form] : unknown], ["Выручка", money(p.revenue_12m, true)], ["Прибыль / убыток", money(p.profit_12m, true)], ["Обязательства", money(p.obligations, true)], ["Обязательства на дату", p.obligations_as_of ? date(p.obligations_as_of) : unknown], ["Период финансовых данных", p.financial_period ? `${date(p.financial_period.from)} — ${date(p.financial_period.to)}` : unknown], ["Источник финансовых данных", p.financial_basis ? financialBasisLabel[p.financial_basis] : unknown]]} />
    <h4>Налоговые периоды</h4>{p.tax_periods?.length ? p.tax_periods.map((period, i) => <p key={i}>{date(period.from)} — {period.to ? date(period.to) : "по настоящее время"} · {period.regimes.map((r) => taxRegimeLabel[r]).join(", ")} · НДС: {{UNKNOWN:"не указан",EXEMPT:"освобождение",PAYER:"плательщик"}[period.vat_status]}</p>) : <p>{unknown}</p>}</>;
}
function PackageCredit({ value }: { value?: S["CreditRequest"] }) {
  return <><p>{value?.financing_mode === "NON_REVOLVING_LINE" ? "Невозобновляемая кредитная линия" : "Разовый кредит"}</p>{value?.securities.map((s, i) => <article key={i}><h4>{s.kind === "GUARANTEE" ? "Поручительство" : "Залог"}</h4><p>{s.provider_name}{s.provider_inn && ` · ИНН ${s.provider_inn}`}</p><p>{s.description}</p><p>Покрытие: {money(s.coverage_amount, true)}</p><p>Документы: {s.document_ids.map((id) => id.slice(0,8)).join(", ") || "Не приложены"}</p></article>)}</>;
}
