import { useEffect, useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { assessmentApi, clientApi } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { ClientApplication } from "../../api/types";
import type { NeedFields } from "../../assistance/model";
import { needFromForm } from "../../assistance/rules";
import { useSession } from "../../auth/session";
import { ErrorNote, Loading, useAction } from "../../components/ui";
import { productName } from "../../lib/presentation";
import { AssistanceNeedForm, ConsentScope, NeedSummary } from "./AssistanceNeedForm";
import { recallDraft, useProductNames } from "./products";

type DraftData = { application: ClientApplication; need: NeedFields };

type Props = {
  draftId?: string;
  initial: NeedFields;
  request: (need: NeedFields, draft?: ClientApplication) => Promise<void>;
  children?: ReactNode;
};

export function AssistanceRequestStart({ draftId, initial, request, children }: Props) {
  const { user } = useSession();
  const [draft, setDraft] = useState<DraftData>();
  const [loadError, setLoadError] = useState<unknown>();
  const [attempt, setAttempt] = useState(0);
  const [consent, setConsent] = useState(false);
  const action = useAction();
  const products = useProductNames();
  const reload = () => {
    setConsent(false);
    action.setError(null);
    setAttempt((current) => current + 1);
  };

  useEffect(() => {
    if (!draftId) return;
    let current = true;
    setDraft(undefined);
    setLoadError(null);
    const path = { application_id: draftId };
    Promise.all([
      call(clientApi.GET("/client/applications/{application_id}", { params: { path } })),
      call(assessmentApi.GET("/client/applications/{application_id}/assessment-input", { params: { path } }))
        .then((envelope) => envelope.assessment_input.preferences).catch(() => undefined),
    ]).then(([application, preferences]) => {
      if (!current) return;
      const cached = recallDraft(application.id);
      if (cached.pendingPrefill || cached.pendingPrefs) throw new ApiError(409, "В черновике есть несохранённые изменения. Вернитесь к заявке и завершите сохранение перед запросом помощи.");
      const unsaved = cached.baseVersion === application.version ? cached : {};
      const need = {
        purpose: unsaved.purpose,
        purpose_description: application.purpose_description ?? unsaved.description,
        requested_amount_kopecks: unsaved.amount ?? undefined,
        requested_term_months: unsaved.term,
        ...needFromForm(application.form ?? application.draft_fields),
        ...(preferences?.max_payment_kopecks != null && { max_payment_kopecks: preferences.max_payment_kopecks }),
        ...(preferences?.minimum_useful_amount_kopecks != null && { minimum_useful_amount_kopecks: preferences.minimum_useful_amount_kopecks }),
      };
      setDraft({ application, need });
    }).catch((error: unknown) => {
      if (current) setLoadError(error);
    });
    return () => { current = false; };
  }, [draftId, attempt]);

  if (draftId) {
    if (loadError instanceof ApiError && (loadError.status === 404 || loadError.status === 410)) {
      return <section className="panel empty"><h2>Черновик недоступен</h2><p>Возможно, вы удалили его или он больше вам недоступен.</p><Link to="/cabinet" className="btn btn-secondary">К моим заявкам</Link></section>;
    }
    if (loadError) return <ErrorNote error={loadError} onRetry={reload} />;
    if (!draft) return <Loading label="Загружаем черновик…" />;
    if (draft.application.status !== "DRAFT") {
      return <section className="panel empty"><h2>Заявка уже отправлена</h2><p>Помощь с подбором можно запросить для черновика или до создания заявки.</p><Link to={`/cabinet/applications/${draftId}`} className="btn btn-secondary">Вернуться к заявке</Link></section>;
    }
  }

  const application = draft?.application;
  const consentControl = (
    <label className="check">
      <input type="checkbox" disabled={action.busy} checked={consent} onChange={(event) => setConsent(event.target.checked)} />
      Разрешаю агенту работать с этим {draftId ? "черновиком" : "запросом"}
    </label>
  );
  const scope = (
    <ConsentScope applicationId={draftId} company={user?.organization?.name}
      productName={application && products[application.product_id] ? productName(products[application.product_id].name) : undefined} />
  );
  function send(need: NeedFields) {
    if (consent && !action.busy) void action.run(() => request(need, application));
  }

  return (
    <>
      <section className="panel assistance-panel" aria-labelledby="assistance-need">
        <h2 id="assistance-need">{draft ? "Данные из черновика" : "Какой кредит нужен"}</h2>
        {draft ? (
          <div className="assistance-form">
            <NeedSummary need={draft.need} />
            {scope}
            {consentControl}
            <button type="button" className="btn btn-primary" disabled={!consent || action.busy} onClick={() => send(draft.need)}>
              {action.busy ? "Отправляем…" : "Запросить помощь"}
            </button>
          </div>
        ) : (
          <>
            <p className="muted">Укажите то, что уже знаете. Остальное можно уточнить позже.</p>
            <AssistanceNeedForm initial={initial} busy={action.busy} disabled={!consent} button="Запросить помощь" onSubmit={send}>
              {scope}
              {consentControl}
            </AssistanceNeedForm>
          </>
        )}
        <ErrorNote error={action.error} onRetry={draftId && action.error instanceof ApiError && action.error.status === 409 ? reload : undefined} />
      </section>
      {children}
    </>
  );
}
