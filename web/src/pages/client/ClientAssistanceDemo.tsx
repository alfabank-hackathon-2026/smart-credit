import { useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { ApiError } from "../../api/problem";
import type { AssistanceCase, ChangeSet, NeedFields, PackagePatch, PackageReview, Recommendation } from "../../assistance/model";
import { demoAssistance, useAssistanceCases } from "../../assistance/useDemo";
import { useSession } from "../../auth/session";
import { ErrorNote, Field, Loading, useAction } from "../../components/ui";
import { isBoundedText, limitCodePoints } from "../../lib/applicationValidation";
import { caseNumber, dateTime, money, months, rate, rub } from "../../lib/format";
import { documentLabel, purposeLabel } from "../../lib/labels";
import { productName } from "../../lib/presentation";
import { AssistanceNeedForm, ConsentScope, NeedSummary } from "./AssistanceNeedForm";
import { AssistanceRequestStart } from "./AssistanceRequestStart";
import type { AssistancePageLocation } from "./ClientAssistance";
import { assistanceHref, recommendationChoice } from "./clientAssistanceState";

const draftHref = (id: string) => `/cabinet/applications/${id}`;

export function DemoAssistanceLink({ applicationId }: { applicationId: string }) {
  const { cases } = useAssistanceCases();
  const item = cases.find((row) => row.application?.id === applicationId);
  if (!item) return null;
  return (
    <section className="panel next">
      <h2>Помощь агента</h2>
      <p className="next-action">{demoStatus(item)[0]}</p>
      <Link to={assistanceHref({ id: item.id })}>Открыть запрос о помощи</Link>
    </section>
  );
}

export function ClientAssistanceDemo({ id, draftId, initial, newRequest }: AssistancePageLocation) {
  const { cases, loading, error, refresh } = useAssistanceCases();
  const navigate = useNavigate();
  const item = id
    ? cases.find((row) => row.id === id)
    : draftId && !newRequest ? cases.find((row) => row.application?.id === draftId && row.stage !== "CLOSED") : undefined;

  if (loading && (id || draftId) && !item) return <Loading label="Проверяем статус помощи…" />;
  if (error && !item) return <ErrorNote error={error} onRetry={refresh} />;
  if (item) return <DemoAssistanceDetails item={item} refresh={refresh} />;
  if (id) {
    return <section className="panel empty"><h2>Запрос недоступен</h2><p>Запрос не найден или принадлежит другой компании.</p><Link to="/cabinet/assistance" className="btn btn-secondary">К своим запросам</Link></section>;
  }
  return (
    <AssistanceRequestStart draftId={draftId} initial={initial} request={async (need, app) => {
      const created = await demoAssistance.request(need, app?.id);
      await refresh();
      navigate(assistanceHref({ id: created.id }), { replace: true });
    }}>
      {!draftId && cases.length > 0 && (
        <section className="panel assistance-panel">
          <h2>Мои запросы</h2>
          <ul className="assistance-history">
            {cases.map((row) => (
              <li key={row.id}>
                <Link to={assistanceHref({ id: row.id })}>{row.application ? `Помощь с заявкой №${caseNumber(row.application.id)}` : "Подбор кредита"}</Link>
                <span>{demoStatus(row)[0]}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </AssistanceRequestStart>
  );
}

function demoStatus(item: AssistanceCase): [string, string] {
  switch (item.stage) {
    case "QUEUED": return ["Ищем агента", "Запрос принят. Можно дождаться агента или продолжить самостоятельно."];
    case "OFFERED": return ["Ждём ответа агента", "Можно продолжить подбор или заполнение заявки самостоятельно."];
    case "PENDING_ACTIVATION": return ["Агент принял запрос", "Проверяем, что помощь ещё нужна. Агент получит доступ после проверки."];
    case "EXPIRED": return ["Агент не ответил вовремя", "Ищем другого агента. Можно продолжить самостоятельно."];
    case "DECLINED": return ["Агент занят", "Ищем другого агента. Можно продолжить самостоятельно."];
    case "ACTIVE": {
      if (item.changeSet?.status === "AWAITING_CLIENT") return ["Агент подготовил изменения", "Проверьте, что изменится, и решите, что делать дальше."];
      if (item.recommendation?.status === "AWAITING_CLIENT") {
        return item.recommendation.kind === "NO_MATCH"
          ? ["Подходящих вариантов пока нет", "Уточните параметры или продолжите самостоятельно."]
          : ["Агент подобрал варианты", "Посмотрите рекомендации и решите, что вам подходит."];
      }
      return ["Агент работает с вашим запросом", "Вы можете уточнить параметры или продолжить самостоятельно."];
    }
    case "CLOSED": {
      if (item.closeReason === "DRAFT_DELETED") return ["Черновик удалён", "Доступ агента к заявке закрыт. При необходимости создайте новую."];
      if (item.closeReason === "CLIENT_CANCELLED") return ["Доступ отозван", "Уже подтверждённые данные сохранены."];
      return ["Помощь завершена", "История запроса сохранена."];
    }
  }
}

function DemoAssistanceDetails({ item, refresh }: { item: AssistanceCase; refresh: () => unknown }) {
  const [editing, setEditing] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const { user } = useSession();
  const action = useAction();
  const application = item.application;
  const closed = item.stage === "CLOSED";
  const canEdit = !closed && (!application || application.status === "DRAFT");
  const waitingForAnother = item.stage === "EXPIRED" || item.stage === "DECLINED";
  const [title, subtitle] = demoStatus(item);

  async function retry() {
    await action.run(() => demoAssistance.retry(item.id));
    await refresh();
  }

  async function updateNeed(need: NeedFields) {
    const result = await action.run(() => demoAssistance.updateNeed(item.id, item.needVersion, need));
    await refresh();
    if (result) setEditing(false);
  }

  async function stop() {
    const result = await action.run(() => demoAssistance.cancel(item.id));
    await refresh();
    if (result) {
      setConfirming(false);
      setEditing(false);
    }
  }

  return (
    <>
      <section className="panel assistance-panel">
        <div aria-live="polite"><h2>{title}</h2><p>{subtitle}</p></div>
        {item.agentName && <p>Ваш агент — {item.agentName}</p>}
        <div className="form-actions">
          {application && item.closeReason !== "DRAFT_DELETED"
            ? <Link to={draftHref(application.id)} className="btn btn-primary">{application.status === "DRAFT" ? "Открыть черновик" : "Открыть заявку"}</Link>
            : <Link to="/cabinet/products" className="btn btn-primary">Продолжить самостоятельно</Link>}
          {waitingForAnother && <button type="button" className="btn btn-secondary" disabled={action.busy} onClick={() => void retry()}>Повторить поиск агента</button>}
          {canEdit && !editing && (
            <button type="button" className="btn btn-secondary" onClick={() => setEditing(true)}>Уточнить параметры</button>
          )}
          {!closed && !confirming && (
            <button type="button" className="btn btn-quiet" onClick={() => setConfirming(true)}>Прекратить помощь</button>
          )}
          {item.closeReason === "CLIENT_CANCELLED" && (!application || application.status === "DRAFT") && (
            <Link className="btn btn-secondary" state={{ assistanceNeed: item.need }}
              to={application ? assistanceHref({ draft: application.id, new: "1" }) : "/cabinet/assistance"}>
              Запросить помощь снова
            </Link>
          )}
        </div>
        {confirming && !closed && (
          <div className="assistance-confirm">
            <h3>Прекратить помощь?</h3><p>Агент потеряет доступ. Уже подтверждённые данные сохранятся.</p>
            <div className="form-actions">
              <button type="button" className="btn btn-danger" disabled={action.busy} onClick={() => void stop()}>Отозвать доступ</button>
              <button type="button" className="btn btn-quiet" disabled={action.busy} onClick={() => setConfirming(false)}>Отмена</button>
            </div>
          </div>
        )}
        <ErrorNote error={action.error} />
      </section>

      {canEdit && editing && (
        <section className="panel assistance-panel">
          <h2>Уточните параметры кредита</h2>
          <p>Агент учтёт изменения при следующем подборе.</p>
          <AssistanceNeedForm key={item.needVersion} initial={item.need} busy={action.busy} button="Сохранить параметры" onSubmit={(need) => void updateNeed(need)} />
          <button type="button" className="btn btn-quiet" disabled={action.busy} onClick={() => { setEditing(false); action.setError(null); }}>Отмена</button>
        </section>
      )}
      {item.recommendation && (
        <RecommendationReview key={`recommendation:${item.recommendation.version}`} item={item} result={item.recommendation} refresh={refresh} />
      )}
      {item.changeSet && item.changeSet.status !== "DRAFT" && (
        <PackageConfirmation key={`package:${item.changeSet.version}`} item={item} change={item.changeSet} canSubmit={user?.can_submit === true} refresh={refresh} />
      )}
      <details className="panel assistance-panel assistance-detail">
        <summary>Параметры и доступ агента</summary>
        <NeedSummary need={item.need} />
        <ConsentScope applicationId={application?.id} company={item.company} productName={application?.productName} closed={closed} />
      </details>
      {item.history.length > 0 && (
        <details className="panel assistance-panel assistance-detail">
          <summary>История помощи</summary>
          <ol className="assistance-history">
            {item.history.map((entry, index) => (
              <li key={`${entry.at}:${index}`}><span>{entry.text}</span><time dateTime={entry.at}>{dateTime(entry.at)}</time></li>
            ))}
          </ol>
        </details>
      )}
    </>
  );
}

function RecommendationReview({ item, result, refresh }: { item: AssistanceCase; result: Recommendation; refresh: () => unknown }) {
  const [chosenId, setChosenId] = useState(result.selectedProductId ?? "");
  const [transfer, setTransfer] = useState(false);
  const [returning, setReturning] = useState(false);
  const action = useAction();
  const application = item.application;
  const canReview = item.stage === "ACTIVE" && result.status === "AWAITING_CLIENT";
  const selection = result.options.find(({ product, limitation }) => product.id === chosenId && !limitation);
  const changingProduct = application && chosenId && application.productId !== chosenId;

  async function select() {
    const choice = recommendationChoice(chosenId, application?.productId, transfer);
    if (!choice || !selection || action.busy) return;
    await action.run(() => demoAssistance.reviewRecommendation(item.id, result.version, choice));
    await refresh();
  }

  async function sendBack(comment: string) {
    await action.run(() => demoAssistance.reviewRecommendation(item.id, result.version, { comment }));
    await refresh();
  }

  if (result.status === "STALE" || result.status === "CANCELLED") {
    return <section className="panel assistance-panel"><h2>{result.status === "STALE" ? "Рекомендация устарела" : "Рекомендация отменена"}</h2><p>{result.status === "STALE" ? "Агенту нужно заново проверить условия. Дождитесь новой рекомендации." : "Выбрать продукт по этой рекомендации уже нельзя."}</p></section>;
  }
  if (result.status === "ACCEPTED") {
    return <section className="panel assistance-panel"><h2>Выбор подтверждён</h2><p>{application ? productName(application.productName) : "Условия сохранены в черновике."}</p>{application && <Link className="btn btn-secondary" to={draftHref(application.id)}>Перейти к заявке</Link>}</section>;
  }
  if (result.status === "REJECTED") {
    return <section className="panel assistance-panel"><h2>Рекомендация возвращена</h2><p>{result.comment || "Дождитесь новых вариантов от агента."}</p></section>;
  }

  return (
    <section className="panel assistance-panel">
      <h2>{result.kind === "NO_MATCH" ? "Агент не нашёл подходящего кредита" : "Варианты от агента"}</h2>
      <p className="assistance-text">{result.reason}</p>
      {result.kind === "NO_MATCH" ? (
        <p>Можно уточнить параметры в этом запросе или продолжить поиск самостоятельно. Банк ещё не рассматривал заявку.</p>
      ) : (
        <>
          {application && <p>Текущий продукт — <strong>{productName(application.productName)}</strong>.</p>}
          <fieldset className="assistance-fields" disabled={!canReview || action.busy}>
            <legend className="visually-hidden">Выберите продукт</legend>
            <div className="assistance-products">
              {result.options.map(({ product, limitation }) => (
                <article className="assistance-option" key={product.id}>
                  <label className="check">
                    <input type="radio" name="recommended-product" checked={chosenId === product.id} disabled={!!limitation} onChange={() => { setChosenId(product.id); setTransfer(false); }} />
                    <strong>{productName(product.name)}</strong>
                  </label>
                  {product.id === result.selectedProductId && <p>Агент рекомендует</p>}
                  <dl>
                    <dt>Сумма</dt><dd>{money(product.min_amount)} – {money(product.max_amount)}</dd>
                    <dt>Срок</dt><dd>{product.min_term_months}–{months(product.max_term_months)}</dd>
                    {product.indicative_rate_bps !== undefined && <><dt>Ставка</dt><dd>от {rate(product.indicative_rate_bps)} годовых</dd></>}
                    <dt>Документы</dt><dd>{product.required_document_types.map((type) => documentLabel[type]).join(", ") || "Банк уточнит список"}</dd>
                  </dl>
                  {limitation && <p className="field-hint">{limitation}</p>}
                </article>
              ))}
            </div>
            <p className="field-hint">Условия предварительные. Точную ставку и решение сообщит банк.</p>
            {changingProduct && (
              <div className="assistance-confirm">
                <p>Откроется новый черновик. Старый останется у вас. Сопровождение перейдёт к новому черновику, а файлы нужно проверить и приложить заново.</p>
                <label className="check"><input type="checkbox" checked={transfer} onChange={(e) => setTransfer(e.target.checked)} />Создать новый черновик и перенести помощь</label>
              </div>
            )}
            {canReview && (
              <div className="form-actions">
                <button type="button" className="btn btn-primary" disabled={!selection || (!!changingProduct && !transfer)} onClick={() => void select()}>Подтвердить выбор</button>
                {!returning && <button type="button" className="btn btn-secondary" onClick={() => setReturning(true)}>Вернуть агенту</button>}
              </div>
            )}
          </fieldset>
        </>
      )}
      <ErrorNote error={action.error} />
      {returning && canReview && <ReturnForm id="recommendation-comment" busy={action.busy} submit={sendBack} cancel={() => setReturning(false)} />}
      {action.error instanceof ApiError && action.error.code === "COMPANY_REQUIRED" && (
        <p><Link to="/cabinet/company">Дополнить данные компании</Link>, затем вернитесь к этому запросу и подтвердите выбор.</p>
      )}
    </section>
  );
}

const changes: [keyof PackagePatch, string][] = [
  ["amountKopecks", "Сумма кредита"], ["termMonths", "Срок"], ["purpose", "Цель"], ["purposeDescription", "На что пойдут деньги"],
  ["revenueKopecks", "Выручка"], ["profitKopecks", "Прибыль"], ["obligationsKopecks", "Обязательства"],
];

function formatChange(key: keyof PackagePatch, value: PackagePatch[keyof PackagePatch]) {
  if (value === undefined || value === "") return "Не указано";
  if (key === "purpose") return purposeLabel[value as keyof typeof purposeLabel] ?? String(value);
  if (key === "termMonths") return months(Number(value));
  return typeof value === "number" ? money(rub(value), true) : value;
}

function PackageConfirmation({ item, change, canSubmit, refresh }: { item: AssistanceCase; change: ChangeSet; canSubmit: boolean; refresh: () => unknown }) {
  const [returning, setReturning] = useState(false);
  const action = useAction();
  const response = change.context === "INFO_RESPONSE";
  const canReview = item.stage === "ACTIVE" && change.status === "AWAITING_CLIENT";
  const rows = changes.filter(([key]) => change.patch[key] !== undefined && change.patch[key] !== change.before[key]);

  async function confirm(next: PackageReview, comment?: string) {
    if (action.busy || (next === "submit" && !canSubmit)) return;
    await action.run(() => demoAssistance.reviewPackage(item.id, change.version, next, comment));
    await refresh();
  }

  if (change.status === "STALE" || change.status === "CANCELLED") {
    return <section className="panel assistance-panel"><h2>{change.status === "STALE" ? "Изменения устарели" : "Изменения отменены"}</h2><p>{change.status === "STALE" ? "Заявка или запрос банка изменились. Агенту нужно подготовить новый вариант." : "Данные заявки не изменились."}</p></section>;
  }
  if (change.status === "REJECTED") {
    return <section className="panel assistance-panel"><h2>Изменения возвращены агенту</h2><p>{change.comment || "Новую версию можно проверить после доработки."}</p></section>;
  }
  if (change.status === "APPLIED") {
    return <section className="panel assistance-panel"><h2>{response ? "Ответ отправлен в банк" : "Изменения подтверждены"}</h2><p>{item.application?.status === "DRAFT" ? "Данные сохранены в черновике. Заявка ещё не отправлена." : "Проверить статус можно в карточке заявки."}</p></section>;
  }

  return (
    <section className="panel assistance-panel">
      <h2>{response ? "Ответ на запрос банка" : "Что предложил агент"}</h2>
      {response && item.application?.infoRequest && <p className="assistance-text">{item.application.infoRequest.message}</p>}
      {rows.length > 0 && (
        <table className="assistance-comparison">
          <thead><tr><th scope="col">Данные</th><th scope="col">Было</th><th scope="col">Станет</th></tr></thead>
          <tbody>{rows.map(([key, label]) => (
            <tr key={key}><th scope="row">{label}</th><td>{formatChange(key, change.before[key])}</td><td>{formatChange(key, change.patch[key])}</td></tr>
          ))}</tbody>
        </table>
      )}
      <h3>Файлы</h3>
      {change.documents.length ? <ul className="assistance-files">{change.documents.map((doc) => (
        <li key={doc.id}><strong>{doc.file_name}</strong><span>{documentLabel[doc.document_type]}</span></li>
      ))}</ul> : <p className="muted">Новых файлов нет.</p>}
      {canReview && (
        <>
          <p className="field-hint">{response ? "Ответ поступит в банк после отправки." : "Можно сохранить изменения в черновике или сразу отправить заявку в банк."}</p>
          {!response && !canSubmit && <p className="field-hint">Заявку может отправить только уполномоченный сотрудник.</p>}
          <div className="form-actions">
            {response
              ? <button type="button" className="btn btn-primary" disabled={action.busy} onClick={() => void confirm("answer")}>Отправить ответ банку</button>
              : <>
                  <button type="button" className="btn btn-primary" disabled={action.busy} onClick={() => void confirm("apply")}>Подтвердить</button>
                  {canSubmit && <button type="button" className="btn btn-secondary" disabled={action.busy} onClick={() => void confirm("submit")}>Подтвердить и отправить</button>}
                </>}
            {!returning && <button type="button" className="btn btn-quiet" disabled={action.busy} onClick={() => setReturning(true)}>Вернуть агенту</button>}
          </div>
          {returning && <ReturnForm id="changes-comment" busy={action.busy} submit={(comment) => confirm("return", comment)} cancel={() => setReturning(false)} />}
        </>
      )}
      <ErrorNote error={action.error} />
    </section>
  );
}

function ReturnForm({ id, busy, submit, cancel }: { id: string; busy: boolean; submit: (comment: string) => void; cancel: () => void }) {
  const [comment, setComment] = useState("");
  const commentMax = 1000;
  const valid = !!comment.trim() && isBoundedText(comment, commentMax);
  return (
    <form className="assistance-confirm" onSubmit={(event) => { event.preventDefault(); if (valid && !busy) submit(comment.trim()); }}>
      <Field htmlFor={id} label="Что нужно поправить" error={comment && !isBoundedText(comment, commentMax) ? "Проверьте комментарий, в нём должно быть до 1000 символов." : undefined}>
        <textarea id={id} rows={2} maxLength={commentMax * 2} required disabled={busy} value={comment}
          onChange={(e) => setComment(limitCodePoints(e.target.value, commentMax))} />
      </Field>
      <div className="form-actions">
        <button type="submit" className="btn btn-secondary" disabled={busy || !valid}>Отправить на доработку</button>
        <button type="button" className="btn btn-quiet" disabled={busy} onClick={cancel}>Отмена</button>
      </div>
    </form>
  );
}
