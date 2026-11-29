import { DocumentAnalysisCard } from "../../assistant/DocumentAnalysisCard";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router-dom";
import { clientApi, getSessionEpoch, isMock } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { AssessmentPreferences, ApplicationFormPatch, DocumentMetadata, Requirement, ClientApplication, CompanyProfile, InfoField, Offer, Product, PurposeTag, TimelineEntry } from "../../api/types";
import { useSession } from "../../auth/session";
import { DownloadDocument, DocumentSlot, MoneyInput, TermInput } from "../../components/inputs";
import { CompareBars, offerRows } from "../../components/Compare";
import { PageHelp, PageHelpError } from "../../components/AssistantDock";
import { HelpPanel } from "../../components/HelpPanel";
import { ClientPipeline } from "../../components/Pipeline";
import { Select, Badge, Dl, ErrorNote, Field, Loading, useAction, useNow, useTitle } from "../../components/ui";
import { date, dateTime, money, moneyShort, months, rate, rub, timeLeft, moneyInputIssueMessage, type MoneyInputIssue } from "../../lib/format";
import { financialBasisLabel, vatStatusLabel, clientStatusLabel, clientStatusTone, documentLabel, infoFieldLabel, legalFormLabel, purposeLabel, purposeOrder, taxRegimeLabel } from "../../lib/labels";
import { CANCEL_REASON_MAX, PURPOSE_DESCRIPTION_MAX, isBoundedText, latestDocuments, replyDocuments, limitCodePoints, validateInfoValue, validatePurposeDescription } from "../../lib/applicationValidation";
import { usePolling, useIntent } from "../../lib/util";
import { hasDraftConflict } from "./draftRecovery";
import { forgetDraft, loadProducts, recallDraft, recallOffer, rememberDraft, rememberOffer } from "./products";
import { HintsPanel, PreferencesSection, RequirementsSection } from "./DraftExtras";
import { PreferencesEditor } from "./PreferencesEditor";
import { PurchaseGuidance } from "./PurchaseGuidance";
import { FinancialEditor } from "./FinancialEditor";
import { financialReplyReady, historyPeriods, hasFinancialAnswer, type Financials } from "./financialInput";
import { readAssessmentInput, saveFinancialInput, useAssessmentInput, writeAssessmentInput } from "./assessmentInput";
import { AssessmentView } from "./AssessmentView";
import { loanHints, monthsBetween } from "../../lib/hints";
import { productName, systemMessage } from "../../lib/presentation";
import { CreditRequestEditor, securitySubmitHint } from "./CreditRequest";
import { FormGuidance, FormGuidanceScope, type FormStep } from "../../assistant/formGuidance";
import { CreditTermsView, SecuritiesView } from "./CreditTerms";
import { BorrowerCollection } from "../partner/Collection";
import { isCompanyReplyField, mergeRequestedProfile } from "./clientInfoReply";

const settled = new Set(["DRAFT", "DISBURSED", "REJECTED", "CLOSED"]);

function checkApplication(value: ClientApplication, id: string): ClientApplication {
  if (value.id !== id || !Number.isSafeInteger(value.version) || typeof value.product_id !== "string" ||
      !Object.hasOwn(clientStatusLabel, value.status) || !Array.isArray(value.documents) ||
      !Array.isArray(value.allowed_actions) || !value.company || typeof value.company !== "object" ||
      (value.form != null && (typeof value.form !== "object" || (value.form.amount != null && typeof value.form.amount.amount_kopecks !== "number")))) {
    throw new ApiError(502, "Сервер вернул некорректную карточку заявки. Повторите позже.");
  }
  if (value.status === "TERMS_NEGOTIATION") {
    return { ...value, stage_label: clientStatusLabel.TERMS_NEGOTIATION, next_action: "Итоговое предложение банка появится здесь после согласования.",
      offer: undefined, info_request: undefined, public_reason: undefined, securities: undefined,
      requirements_plan: undefined, allowed_actions: value.allowed_actions.filter(action => action === "CANCEL"),
      pending_action: value.pending_action === "CANCEL_PENDING" ? value.pending_action : undefined };
  }
  return value;
}

export function ApplicationPage() {
  const { id = "" } = useParams();
  const { user } = useSession();
  return <FormGuidanceScope key={JSON.stringify([id,getSessionEpoch(),user?.id,user?.role,user?.organization?.id,user?.can_submit])}><ApplicationDetails id={id} /></FormGuidanceScope>;
}

function ApplicationDetails({ id }: { id: string }) {
  const { hash } = useLocation();
  const navigate = useNavigate();
  const [app, setApp] = useState<ClientApplication | null>(null);
  const [catalogProduct, setCatalogProduct] = useState<Product | null>(null);
  const snapshot = app?.product_snapshot;
  const product = snapshot ?? catalogProduct;
  const [productError, setProductError] = useState<unknown>(null);
  const [error, setError] = useState<unknown>(null);
  const latestRead = useRef(0);

  const apply = useCallback((next: ClientApplication) => {
    setApp((prev) => (prev && prev.id === next.id && prev.version > next.version ? prev : next));
  }, []);

  const fetchApp = useCallback(
    () => call(clientApi.GET("/client/applications/{application_id}", { params: { path: { application_id: id } } })).then(value => checkApplication(value, id)),
    [id],
  );

  const load = useCallback(async () => {
    const read = ++latestRead.current;
    try {
      const next = await fetchApp();
      if (read !== latestRead.current) return;
      apply(next);
      setError(null);
    } catch (e) {
      if (read !== latestRead.current) return;
      if (e instanceof ApiError && [401, 403, 404].includes(e.status)) setApp(null);
      setError(e);
    }
  }, [apply, fetchApp]);

  useEffect(() => {
    setApp(null);
    void load();
    return () => { latestRead.current++; };
  }, [load]);

  const productId = app?.product_id;
  const productVersion = app?.product_version;
  const productRequest = useRef(0);
  const loadProduct = useCallback((force = false) => {
    const request = ++productRequest.current;
    if (!productId || snapshot) return;
    setProductError(null);
    loadProducts(force)
      .then((items) => {
        if (request !== productRequest.current) return;
        const found = items.find(p => p.id === productId && (productVersion == null || p.version === productVersion));
        setCatalogProduct(found ?? null);
        if (!found) setProductError(new ApiError(404, "Сохранённая версия продукта отсутствует в каталоге. Банк проверит исходные условия при отправке."));
      })
      .catch((error) => { if (request === productRequest.current) setProductError(error); });
  }, [productId, productVersion, snapshot]);
  useEffect(() => { loadProduct(); return () => { productRequest.current++; }; }, [loadProduct]);

  // The authenticated application loads after navigation, so a native hash
  // jump alone runs before the signing section exists.
  useEffect(() => {
    if (hash !== "#documents" || !app) return;
    document.getElementById("documents")?.scrollIntoView({ block: "start" });
  }, [hash, app?.id, app?.status, app?.allowed_actions.join(",")]);

  const waiting = !!app && (!settled.has(app.status) || !!app.pending_action || app.status === "DISBURSED" && !app.loan_id);
  useTitle(app ? `Заявка: ${clientStatusLabel[app.status].toLowerCase()}` : "Заявка");
  usePolling(load, 3000, waiting);

  if (error && !app) return <><ErrorNote error={error} onRetry={load} /><PageHelpError error={error} onRetry={load} /></>;
  if (!app) return <Loading />;

  const isDraft = app.status === "DRAFT";
  const negotiating = app.status === "TERMS_NEGOTIATION";
  const amount = app.form?.amount;
  const availableOffer = app.status === "OFFER_AVAILABLE" ? app.offer : undefined;
  const issued = app.status === "FORMALIZING" || app.status === "DISBURSED" ? (app.offer ?? recallOffer(app.id)) : null;
  const headlineOffer = availableOffer ?? issued;
  const headlineAmount = headlineOffer?.amount ?? amount;
  const hasCreditLine = (app.offer ?? issued)?.credit_terms?.financing_mode === "NON_REVOLVING_LINE";
  const lineOpened = hasCreditLine && !!app.loan_id;
  return (
    <div className="application-page" id={isDraft ? undefined : "help-target-application"}>
      <Link to="/cabinet" className="back">
        Все заявки
      </Link>
      <header className="app-head">
        <div>
          <p className="app-head-product">{productName(headlineOffer?.product_name ?? product?.name ?? "Кредит для бизнеса")}</p>
          <h1 className={isDraft ? undefined : "amount"}>{!isDraft && headlineAmount ? money(headlineAmount) : "Заявка на кредит"}</h1>
          {!isDraft && (
            <p className="app-head-meta">
              {headlineOffer
                ? `${months(headlineOffer.term_months)} под ${rate(headlineOffer.rate_bps)}`
                : app.form && `${months(app.form.term_months)} · ${purposeLabel[app.form.purpose]}`}
            </p>
          )}
          {availableOffer && app.form && amount &&
            (availableOffer.amount.amount_kopecks !== amount.amount_kopecks || availableOffer.term_months !== app.form.term_months) && (
              <p className="muted">Вы запрашивали {money(amount)} на {months(app.form.term_months)}</p>
            )}
        </div>
        <Badge tone={clientStatusTone[app.status]}>{lineOpened ? "Линия открыта" : clientStatusLabel[app.status]}</Badge>
      </header>

      {!isDraft && <ClientPipeline status={app.status} waiting={waiting} creditLine={hasCreditLine} lineOpened={lineOpened} />}
      <ErrorNote error={error} onRetry={load} />
      {app.status === "DISBURSED" && !app.loan_id && <p role="status">Ожидаем синхронизацию данных обслуживания кредита.</p>}
      <BorrowerCollection id={app.id} onAnswered={load} />
      {!!app.securities?.length && <section className="panel"><h2>Проверка обеспечения</h2><SecuritiesView securities={app.securities} /></section>}
      {isDraft ? (
        <>
          <ErrorNote error={!snapshot && productError} onRetry={() => loadProduct(true)} />
          <DraftEditor key={app.id} app={app} product={product} onChange={apply} fetchApp={fetchApp} />
        </>
      ) : (
        <>
          <section className="next panel">
            <div aria-live="polite">
              <h2>{lineOpened ? "Кредитная линия открыта" : systemMessage(app.stage_label)}</h2>
              {lineOpened && <p className="next-action">Доступный лимит, история траншей и график платежей — в карточке линии.</p>}
              {!lineOpened && !app.pending_action && app.next_action && <p className="next-action">{systemMessage(app.next_action)}</p>}
            </div>
            {app.loan_id && <p className="form-actions"><Link className="btn btn-primary" to={`/cabinet/loans/${app.loan_id}${hasCreditLine ? "#tranches" : ""}`}>
              {hasCreditLine ? "Перейти к траншам" : "Перейти к обслуживанию кредита"}
            </Link></p>}
            <NextStep app={app} product={product} reload={load} onChange={apply} />
          </section>
          {!negotiating && <AssessmentView app={app} />}
          <Summary app={app} />
          <Timeline id={app.id} version={app.version} />
        </>
      )}
      {!isMock && app.documents.length > 0 && <DocumentAnalysisCard record={app} audience="client" />}
      <PageHelp>{dialog =>
        <HelpPanel applicationId={app.id} record={app} audience="client"
          dialog={dialog} onOpenProfile={() => navigate("/cabinet/company")} />
      }</PageHelp>
    </div>
  );
}

type StepProps = {
  app: ClientApplication;
  product: Product | null;
  onChange: (a: ClientApplication) => void;
  reload: () => Promise<void>;
  fetchApp: () => Promise<ClientApplication>;
};

function NextStep({ app, product, onChange, reload }: Pick<StepProps, "app" | "product" | "onChange" | "reload">) {
  if (app.pending_action) return <Pending action={app.pending_action} />;
  return (
    <>
      {app.status === "NEEDS_INFO" && app.info_request && app.allowed_actions.includes("PROVIDE_INFO") && (
        <InfoResponse key={app.info_request.id} app={app} product={product} onChange={onChange} reload={reload} />
      )}
      {(app.allowed_actions.includes("ACCEPT_OFFER") || app.allowed_actions.includes("SIGN")) && <OfferStep app={app} reload={reload} />}
      {app.offer && !app.allowed_actions.includes("SIGN") && (app.status === "DISBURSED" || app.status === "FORMALIZING") && (
        <details className="summary"><summary>Принятые условия кредита</summary><OfferView app={app} offer={app.offer} reload={reload} /></details>
      )}
      {app.status === "DISBURSED" && (
        <div className="outcome outcome-success">
          <strong>Оформление завершено.</strong> Условия кредита и история рассмотрения сохранены в заявке.
        </div>
      )}
      {(app.status === "REJECTED" || app.status === "CLOSED") && app.public_reason && (
        <div className={`outcome ${app.status === "REJECTED" ? "outcome-danger" : ""}`}>
          <p>{app.public_reason}</p>
        </div>
      )}
      {app.allowed_actions.includes("CANCEL") && <CancelButton app={app} reload={reload} />}
    </>
  );
}

const pendingText: Record<string, string> = {
  INFO_SENT: "Ответ отправлен. Банк проверяет новые данные — статус обновится сам.",
  ACCEPT_PENDING: "Согласие отправлено. Банк готовит документы для подписания.",
  DECLINE_PENDING: "Отказ от предложения отправлен. Банк закроет заявку.",
  SIGN_PENDING: "Подпись отправлена. Банк проводит выдачу.",
  CANCEL_PENDING: "Запрос на отзыв отправлен. Банк закроет заявку.",
};

function Pending({ action }: { action: string }) {
  return (
    <p className="pending" role="status">
      <span className="spinner" aria-hidden />
      {pendingText[action] ?? "Действие отправлено банку."}
    </p>
  );
}

type FormState = { amount: number | null | undefined; term: number | undefined; purpose: PurposeTag | undefined; description: string | undefined };

function DraftEditor({ app, product, onChange, fetchApp }: Omit<StepProps, "reload">) {
  const { user } = useSession();
  const [recovered] = useState(() => recallDraft(app.id));
  const hasRecovered = !!(recovered.pendingPrefill || recovered.pendingPrefs);
  const recoveredConflict = hasDraftConflict(recovered, app.version);
  const matchingRecovery = recovered.baseVersion === app.version;
  const [form, setForm] = useState<FormState>(() => ({
    amount: recovered.pendingPrefill?.amount?.amount_kopecks ?? app.form?.amount?.amount_kopecks ?? app.draft_fields?.amount?.amount_kopecks ?? (matchingRecovery ? recovered.amount : undefined),
    term: recovered.pendingPrefill?.term_months ?? app.form?.term_months ?? app.draft_fields?.term_months ?? (matchingRecovery ? recovered.term : undefined),
    purpose: recovered.pendingPrefill?.purpose ?? app.form?.purpose ?? app.draft_fields?.purpose ?? (matchingRecovery ? recovered.purpose : undefined),
    description: recovered.pendingPrefill?.purpose_description ?? app.form?.purpose_description ?? app.draft_fields?.purpose_description ?? app.purpose_description ?? (matchingRecovery ? recovered.description : undefined),
  }));
  const [amountIssue, setAmountIssue] = useState<MoneyInputIssue>();
  const formRef = useRef(form);
  const [saveState, setSaveState] = useState<"idle" | "dirty" | "saving" | "saved" | "error">(recoveredConflict ? "error" : hasRecovered ? "dirty" : "idle");
  const [savedAt, setSavedAt] = useState<Date | null>(null);
  const navigate = useNavigate();
  const conflictMessage = "Черновик изменился на сервере. Локальные изменения сохранены в этой вкладке, но не отправлены. Скопируйте нужные значения и загрузите серверную версию; автоматическая перезапись отключена.";
  const [saveError, setSaveError] = useState<unknown>(recoveredConflict ? new ApiError(409, conflictMessage) : null);
  const [conflict, setConflict] = useState(recoveredConflict);
  const conflictRef = useRef(recoveredConflict);
  const submit = useAction();
  const companyUpdate = useAction();
  const [companyUpdated, setCompanyUpdated] = useState(false);
  const submitIntent = useIntent();
  const latest = useRef(app);
  if (app.version >= latest.current.version) latest.current = app;
  const epoch = useRef(getSessionEpoch());
  const baseVersion = useRef(recovered.baseVersion ?? app.version);
  const queue = useRef<ApplicationFormPatch | null>(recovered.pendingPrefill ?? null);
  const [prefs, setPrefs] = useState<AssessmentPreferences | null>(recovered.pendingPrefs ?? null);
  const assessmentInput = useAssessmentInput(app.id, !isMock);
  const [prefsInvalid, setPrefsInvalid] = useState(false);
  const prefsQueue = useRef<AssessmentPreferences | null>(recovered.pendingPrefs ?? null);
  const prefsEdited = useRef(!!recovered.pendingPrefs);
  const sendingPatch = useRef<ApplicationFormPatch | null>(null);
  const sendingPrefs = useRef<AssessmentPreferences | null>(null);
  const inflight = useRef<Promise<boolean> | null>(null);
  const failed = useRef(recoveredConflict);
  const timer = useRef<number | undefined>(undefined);
  const invalidFields = useRef(new Set<keyof FormState | "credit_request">());
  const [creditHint, setCreditHint] = useState(() => securitySubmitHint(app.form?.credit_request ?? app.draft_fields?.credit_request));
  const activeEditor = useRef(true);
  useEffect(() => { activeEditor.current = true; return () => { activeEditor.current = false; }; }, []);

  const persist = useCallback(() => {
    if (!activeEditor.current || epoch.current !== getSessionEpoch()) return;
    const combined = { ...sendingPatch.current, ...queue.current };
    // Store only editable scalar fields, not the company profile or documents.
    const patch: ApplicationFormPatch = { amount: combined.amount, term_months: combined.term_months, purpose: combined.purpose, purpose_description: combined.purpose_description };
    const pendingPrefill = Object.values(patch).some(value => value !== undefined) ? patch : undefined;
    const pendingPrefs = prefsQueue.current ?? sendingPrefs.current ?? undefined;
    rememberDraft(app.id, { ...formRef.current, pendingPrefill, pendingPrefs, baseVersion: baseVersion.current });
  }, [app.id]);

  const refresh = useCallback(async () => {
    const fresh = await fetchApp();
    if (fresh.version >= latest.current.version) latest.current = fresh;
    onChange(fresh);
  }, [fetchApp, onChange]);

  const failSave = useCallback((error: unknown) => {
    failed.current = true;
    const isConflict = error instanceof ApiError && error.status === 409;
    if (isConflict) { conflictRef.current = true; setConflict(true); }
    setSaveState("error");
    setSaveError(isConflict ? new ApiError(409, conflictMessage) : error);
    persist();
  }, [persist, conflictMessage]);

  const save = useCallback(async (patch: ApplicationFormPatch): Promise<boolean> => {
    setSaveState("saving");
    try {
      const next = checkApplication(await call(clientApi.PATCH("/client/applications/{application_id}", {
        params: { path: { application_id: app.id }, header: { "If-Match": `"${baseVersion.current}"` } },
        body: patch, headers: { "Content-Type": "application/merge-patch+json" },
      })), app.id);
      if (!activeEditor.current || epoch.current !== getSessionEpoch()) return false;
      if (next.version >= latest.current.version) latest.current = next;
      baseVersion.current = Math.max(baseVersion.current, latest.current.version);
      onChange(next);
      sendingPatch.current = null;
      persist();
      return true;
    } catch (error) {
      queue.current = { ...patch, ...queue.current };
      sendingPatch.current = null;
      if (activeEditor.current && epoch.current === getSessionEpoch()) failSave(error);
      return false;
    }
  }, [app.id, onChange, persist, failSave]);

  const savePrefs = useCallback(async (preferences: AssessmentPreferences): Promise<boolean> => {
    setSaveState("saving");
    try {
      const expected = baseVersion.current;
      const stored = await readAssessmentInput(app.id);
      if (stored.version !== expected) throw new ApiError(409, conflictMessage);
      const saved = await writeAssessmentInput(app.id, expected, { ...stored.assessment_input, schema_version: 1, preferences });
      if (!activeEditor.current || epoch.current !== getSessionEpoch()) return false;
      if (!Number.isSafeInteger(saved.version)) throw new ApiError(502, "Сервер не подтвердил версию сохранённых параметров.");
      baseVersion.current = Math.max(baseVersion.current, latest.current.version, saved.version);
      if (saved.version >= latest.current.version) {
        latest.current = { ...latest.current, version: saved.version };
        onChange(latest.current);
      }
      sendingPrefs.current = null;
      persist();
      return true;
    } catch (error) {
      prefsQueue.current ??= preferences;
      sendingPrefs.current = null;
      if (activeEditor.current && epoch.current === getSessionEpoch()) failSave(error);
      return false;
    }
  }, [app.id, onChange, persist, failSave]);

  const flush = useCallback(async (): Promise<boolean> => {
    window.clearTimeout(timer.current);
    let wrote = false;
    while (activeEditor.current && !failed.current && epoch.current === getSessionEpoch() && (inflight.current || queue.current || prefsQueue.current)) {
      if (inflight.current) {
        if (!(await inflight.current)) return false;
        wrote = true;
        continue;
      }
      if (queue.current) {
        const patch = queue.current;
        queue.current = null;
        sendingPatch.current = patch;
        inflight.current = save(patch);
      } else {
        const preferences = prefsQueue.current!;
        prefsQueue.current = null;
        sendingPrefs.current = preferences;
        inflight.current = savePrefs(preferences);
      }
      inflight.current = inflight.current.finally(() => { inflight.current = null; });
    }
    if (!activeEditor.current || failed.current || epoch.current !== getSessionEpoch()) return false;
    if (invalidFields.current.size) { setSaveState("dirty"); return false; }
    if (wrote) { setSaveState("saved"); setSavedAt(new Date()); setSaveError(null); }
    return true;
  }, [save, savePrefs]);

  useEffect(() => {
    if (assessmentInput.envelope && !prefsEdited.current) setPrefs(assessmentInput.envelope.assessment_input.preferences ?? {});
  }, [assessmentInput.envelope]);

  const startDirty = useCallback(() => {
    if (!queue.current && !prefsQueue.current && !inflight.current && !conflictRef.current) baseVersion.current = latest.current.version;
    if (!conflictRef.current) { failed.current = false; setSaveState("dirty"); setSaveError(null); }
  }, []);

  const updatePrefs = useCallback((next: AssessmentPreferences) => {
    startDirty();
    prefsEdited.current = true;
    setPrefs(next);
    prefsQueue.current = next;
    persist();
    window.clearTimeout(timer.current);
    if (!conflictRef.current) timer.current = window.setTimeout(() => void flush(), 900);
  }, [flush, persist, startDirty]);

  const retry = () => {
    if (conflictRef.current) return;
    failed.current = false;
    void flush();
  };

  useEffect(() => {
    if (hasRecovered && !conflictRef.current) void flush();
    return () => window.clearTimeout(timer.current);
  }, [flush, hasRecovered]);

  useEffect(() => {
    function warn(event: BeforeUnloadEvent) {
      if (queue.current || prefsQueue.current || inflight.current || invalidFields.current.size) { event.preventDefault(); event.returnValue = ""; }
    }
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, []);

  const update = useCallback((next: Partial<FormState>, patch: ApplicationFormPatch | null) => {
    startDirty();
    formRef.current = { ...formRef.current, ...next };
    setForm(formRef.current);
    for (const key of Object.keys(next) as (keyof FormState)[]) {
      if (patch) invalidFields.current.delete(key);
      else invalidFields.current.add(key);
    }
    if (patch) queue.current = { ...queue.current, ...patch };
    else if (queue.current) {
      const keys = { amount: "amount", term: "term_months", purpose: "purpose", description: "purpose_description" } as const;
      for (const key of Object.keys(next) as (keyof FormState)[]) delete queue.current[keys[key]];
      if (!Object.keys(queue.current).length) queue.current = null;
    }
    persist();
    window.clearTimeout(timer.current);
    if ((queue.current || prefsQueue.current) && !conflictRef.current) timer.current = window.setTimeout(() => void flush(), 700);
  }, [flush, persist, startDirty]);

  const canEditDraft = app.allowed_actions.includes("EDIT_DRAFT");
  useEffect(() => {
    if (canEditDraft && form.purpose === undefined && product?.purpose_tags.length === 1) update({ purpose: product.purpose_tags[0] }, { purpose: product.purpose_tags[0] });
  }, [canEditDraft, form.purpose, product, update]);

  function discardConflict() {
    if (!window.confirm("Отбросить локальные изменения и загрузить серверную версию?")) return;
    queue.current = null;
    prefsQueue.current = null;
    invalidFields.current.clear();
    forgetDraft(app.id);
    window.location.reload();
  }

  const purposes = product ? purposeOrder.filter((p) => product.purpose_tags.includes(p)) : purposeOrder;
  const purposeError =
    form.purpose && product && !product.purpose_tags.includes(form.purpose)
      ? `Продукт «${product.name}» не финансирует цель «${purposeLabel[form.purpose]}». Выберите одну из доступных целей.`
      : null;
  const descriptionError = validatePurposeDescription(form.purpose, form.description);
  const amountError = amountIssue ? moneyInputIssueMessage(amountIssue) :
    form.amount === null
      ? "Введите сумму числом, например 1 500 000."
      : form.amount === 0
        ? "Укажите положительную сумму."
      : product && form.amount !== undefined && (form.amount < product.min_amount.amount_kopecks || form.amount > product.max_amount.amount_kopecks)
        ? `Для этого продукта сумма от ${moneyShort(product.min_amount)} до ${moneyShort(product.max_amount)}.`
        : null;
  const termError =
    form.term !== undefined && (!Number.isSafeInteger(form.term) || form.term <= 0 || form.term > 2147483647)
      ? "Укажите целый положительный срок в месяцах."
      : product && form.term !== undefined && (form.term < product.min_term_months || form.term > product.max_term_months)
      ? `Срок от ${product.min_term_months} до ${months(product.max_term_months)}.`
      : null;
  const required = product?.required_document_types ?? [];
  const missingDocs = required.filter((t) => !app.documents.some((d) => d.document_type === t));
  const missingFields = [
    form.amount == null && "сумма",
    form.term === undefined && "срок",
    form.purpose === undefined && "цель кредита",
    form.purpose === "OTHER" && !form.description?.trim() && "пояснение, на что пойдут деньги",
  ].filter(Boolean);
  const formReady = form.amount != null && form.term !== undefined && form.purpose !== undefined && !amountError && !termError && !purposeError && !descriptionError;
  const canSubmit =
    app.allowed_actions.includes("SUBMIT") && formReady && user?.can_submit !== false && saveState !== "error" && !companyUpdate.busy;

  async function remove(): Promise<string | null> {
    if (!(await flush())) await refresh().catch(() => undefined);
    try {
      await call(
        clientApi.DELETE("/client/applications/{application_id}", {
          params: { path: { application_id: latest.current.id }, header: { "If-Match": `"${latest.current.version}"` } },
        }),
      );
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) {
        forgetDraft(app.id);
        navigate("/cabinet", { replace: true });
        return null;
      }
      if (e instanceof ApiError && e.status === 409) {
        await refresh().catch(() => undefined);
        return e.code === "APPLICATION_STATE_CONFLICT"
          ? "Заявка уже не черновик, удалить её нельзя. Карточка обновлена."
          : "Черновик успел измениться. Карточка обновлена — проверьте её и удалите ещё раз, если нужно.";
      }
      throw e;
    }
    window.clearTimeout(timer.current);
    queue.current = null;
    prefsQueue.current = null;
    forgetDraft(app.id);
    navigate("/cabinet", { replace: true });
    return null;
  }

  async function send() {
    const result = await submit.run(async () => {
      const current = formRef.current;
      const savedForm = latest.current.form;
      const savedDraft = latest.current.draft_fields;
      const missingPatch: ApplicationFormPatch = {};
      const savedAmount = savedForm?.amount?.amount_kopecks ?? savedDraft?.amount?.amount_kopecks;
      const savedTerm = savedForm?.term_months ?? savedDraft?.term_months;
      const savedPurpose = savedForm?.purpose ?? savedDraft?.purpose;
      const savedDescription = savedForm?.purpose_description ?? savedDraft?.purpose_description ?? latest.current.purpose_description;
      if (current.amount != null && current.amount > 0 && current.amount !== savedAmount && queue.current?.amount === undefined && sendingPatch.current?.amount === undefined) {
        missingPatch.amount = rub(current.amount);
      }
      if (current.term !== undefined && current.term !== savedTerm && queue.current?.term_months === undefined && sendingPatch.current?.term_months === undefined) {
        missingPatch.term_months = current.term;
      }
      if (current.purpose !== undefined && current.purpose !== savedPurpose && queue.current?.purpose === undefined && sendingPatch.current?.purpose === undefined) {
        missingPatch.purpose = current.purpose;
      }
      if (current.description !== undefined && current.description !== savedDescription && queue.current?.purpose_description === undefined && sendingPatch.current?.purpose_description === undefined) {
        missingPatch.purpose_description = current.description;
      }
      if (Object.keys(missingPatch).length > 0) {
        startDirty();
        queue.current = { ...missingPatch, ...queue.current };
        persist();
      }
      if (!(await flush())) throw new ApiError(0, "Черновик не сохранился. Нажмите «Повторить» рядом с полями и отправьте снова.");
      return submitIntent.send((key) =>
        call(clientApi.POST("/client/applications/{application_id}/submit", { params: { path: { application_id: latest.current.id }, header: { "Idempotency-Key": key } } })),
      );
    });
    if (result) { forgetDraft(app.id); onChange(result); }
  }

  async function updateCompany() {
    setCompanyUpdated(false);
    const updated = await companyUpdate.run(async () => {
      const { profile } = await call(clientApi.GET("/client/company"));
      if (conflictRef.current) return false;
      startDirty();
      queue.current = { ...queue.current, company: profile };
      return flush();
    });
    if (updated) setCompanyUpdated(true);
  }

  const plan = app.requirements_plan;
  const company = app.company;
  const periodMonths = company.financial_period ? Math.max(1, monthsBetween(company.financial_period.from, new Date(company.financial_period.to)) + 1) : 12;
  const hints = loanHints({
    amountKopecks: form.amount ?? undefined,
    termMonths: form.term,
    rateBps: product?.indicative_rate_bps,
    profitKopecks: company.profit_12m?.amount_kopecks,
    revenueKopecks: company.revenue_12m?.amount_kopecks,
    obligationsKopecks: company.obligations?.amount_kopecks,
    periodMonths,
    registeredAt: company.registered_at,
    maxPaymentKopecks: prefs?.max_payment_kopecks,
    maxTerm: product?.max_term_months,
    minAmountKopecks: product?.min_amount.amount_kopecks,
  });
  const planReady = !plan || plan.can_submit;
  const missingSubmitDocs = plan ? plan.items.filter((r) => r.kind === "DOCUMENT" && r.required_at === "SUBMIT" && r.status === "MISSING") : [];
  const missingCompanyFields = plan?.items.some((r) => r.field_path?.startsWith("company.") && r.required_at === "SUBMIT" && r.status === "MISSING");
  const [companyInitiallyOpen] = useState(missingCompanyFields);
  const docsReady = plan ? missingSubmitDocs.length === 0 : missingDocs.length === 0;
  const ready = canSubmit && planReady && docsReady && !prefsInvalid && !creditHint;
  const steps: FormStep[] = [];
  if (saveState === "error") steps.push({ text: conflict ? "Сверьте свою версию черновика с сохранённой в банке." : "Проверьте ошибку сохранения черновика.", target: "draft-save-status" });
  if (amountError || form.amount == null) steps.push({ text: amountError ?? "Укажите сумму кредита.", target: "amount" });
  if (termError || form.term === undefined) steps.push({ text: termError ?? "Выберите срок кредита в месяцах.", target: "term" });
  if (purposeError || !form.purpose) steps.push({ text: purposeError ?? "Выберите цель кредита.", target: "draft-purpose" });
  if (descriptionError) steps.push({ text: descriptionError, target: "purpose-description" });
  if (creditHint) steps.push({ text: creditHint, target: "credit-security" });
  if (missingCompanyFields) {
    const labels = plan!.items.filter(r => r.field_path?.startsWith("company.") && r.required_at === "SUBMIT" && r.status === "MISSING").map(r => r.label.toLowerCase());
    steps.push({ text: `Уточните в профиле компании ${labels.join(", ")} и обновите данные черновика.`, target: "draft-company-profile" });
  }
  if (app.allowed_actions.includes("UPLOAD_DOCUMENT")) {
    for (const r of missingSubmitDocs) steps.push({ text: `Приложите документ «${r.label}» для отправки заявки.`, target: `help-target-requirement:${r.id}` });
    if (!plan) for (const t of missingDocs) steps.push({ text: `Приложите документ «${documentLabel[t]}» для отправки заявки.`, target: `document-${t}` });
  }
  if (prefsInvalid) steps.push({ text: "Исправьте отмеченные пожелания к условиям кредита.", target: "help-target-purchase-need" });
  if (!steps.length) {
    if (submit.busy) steps.push({ text: "Заявка отправляется. Дождитесь подтверждения банка." });
    else if (ready) steps.push({ text: "Условия заполнены. Проверьте их и отправьте заявку в банк.", target: "help-target-submit" });
    else if (user?.can_submit === false) steps.push({ text: "Для отправки заявки обратитесь к уполномоченному сотруднику вашей компании." });
    else if (!planReady && (saveState === "dirty" || saveState === "saving" || companyUpdate.busy)) steps.push({ text: "Дождитесь сохранения изменений. Список требований обновится.", target: "draft-save-status" });
    else if (!planReady) steps.push({ text: "Проверьте оставшиеся требования банка для отправки заявки.", target: "requirements" });
  }
  const onUploaded = (doc: DocumentMetadata) => {
    onChange({ ...latest.current, documents: [...latest.current.documents.filter((d) => d.id !== doc.id && (plan || d.document_type !== doc.document_type)), doc] });
    void refresh().catch(() => undefined);
  };

  const purposeDescription = (
    <Field
      label="На что пойдут деньги"
      htmlFor="purpose-description"
      error={form.purpose === "OTHER" || (form.description?.length ?? 0) > 0 ? descriptionError : null}
      hint={form.purpose === "OTHER" ? "Укажите, что планируете оплатить" : "Необязательно"}
    >
      <textarea
        id="purpose-description"
        rows={2}
        maxLength={PURPOSE_DESCRIPTION_MAX * 2}
        value={form.description ?? ""}
        aria-invalid={form.purpose === "OTHER" && !!descriptionError}
        placeholder="Например, покупка оборудования"
        onChange={(e) => {
          const description = limitCodePoints(e.target.value, PURPOSE_DESCRIPTION_MAX);
          update({ description }, isBoundedText(description, PURPOSE_DESCRIPTION_MAX) ? { purpose_description: description } : null);
        }}
      />
    </Field>
  );

  return (
    <div className="draft panel" id="help-target-application">
      <FormGuidance steps={app.pending_action || submit.busy ? [{ text: "Дождитесь подтверждения отправки заявки банком." }]
        : app.allowed_actions.includes("EDIT_DRAFT") ? steps : []}
        formValues={{ amountKopecks: amountError ? undefined : form.amount ?? undefined, termMonths: termError ? undefined : form.term, purpose: purposeError ? undefined : form.purpose }} />
      <DraftToolbar
        canDelete={app.allowed_actions.includes("DELETE_DRAFT")}
        saveState={saveState}
        savedAt={savedAt}
        saveError={saveError}
        onRetry={conflict ? undefined : retry}
        onDiscardConflict={conflict ? discardConflict : undefined}
        onDelete={remove}
      />
      <CreditRequestEditor product={product} request={app.form?.credit_request ?? app.draft_fields?.credit_request} documents={app.documents} applicationId={app.id} beforeUpload={flush} onUploaded={onUploaded} onChange={(credit_request, valid) => {
        setCreditHint(securitySubmitHint(credit_request, valid));
        if (valid) invalidFields.current.delete("credit_request");
        else {
          invalidFields.current.add("credit_request");
          if (queue.current) delete queue.current.credit_request;
        }
        update({}, valid ? { credit_request } : null);
      }} />
      <fieldset className="draft-step">
        <legend>Условия кредита</legend>
        <div className="form-grid">
          <Field
            label="Сумма"
            htmlFor="amount"
            error={amountError}
            hint={product ? `от ${moneyShort(product.min_amount)} до ${moneyShort(product.max_amount)}` : undefined}
          >
            <MoneyInput id="amount" value={form.amount ?? undefined} invalid={!!amountError} onChange={(v, issue) => {
              setAmountIssue(issue);
              update({ amount: v }, v != null && v > 0 ? { amount: rub(v) } : null);
            }} />
          </Field>
          <Field label="Срок, месяцев" htmlFor="term" error={termError} hint={product ? `от ${product.min_term_months} до ${product.max_term_months}` : undefined}>
            <TermInput
              id="term"
              maxMonths={product?.max_term_months}
              value={form.term ?? ""}
              aria-invalid={!!termError}
              onChange={(e) => {
                const n = e.target.value === "" ? undefined : Number(e.target.value);
                const valid = n !== undefined && n >= (product?.min_term_months ?? 1) && n <= (product?.max_term_months ?? 2147483647);
                update({ term: n }, valid ? { term_months: n } : null);
              }}
            />
          </Field>
        </div>
        <Field label="Цель кредита" htmlFor="draft-purpose" error={purposeError}>
          <Select
            id="draft-purpose"
            aria-invalid={!!purposeError}
            value={form.purpose && purposes.includes(form.purpose) ? form.purpose : ""}
            onChange={(event) => {
              const purpose = purposes.find((value) => value === event.target.value);
              if (purpose) update({ purpose }, { purpose });
            }}
          >
            <option value="" disabled>Выберите цель кредита</option>
            {purposes.map((purpose) => <option key={purpose} value={purpose}>{purposeLabel[purpose]}</option>)}
          </Select>
        </Field>
        {form.purpose === "OTHER" ? purposeDescription : (
          <details className="draft-notes" open={!!form.description}>
            <summary>Пояснить цель кредита</summary>
            {purposeDescription}
          </details>
        )}
        {formReady && product?.indicative_rate_bps !== undefined && (
          <p className="estimate">
            Ориентировочная ставка — {rate(product.indicative_rate_bps)} годовых. Дифференцированный график и максимальный платёж банк рассчитает после проверки.
          </p>
        )}
        <HintsPanel
          hints={hints}
          onFix={(fix) => {
            if (fix.amountKopecks) update({ amount: fix.amountKopecks }, { amount: rub(fix.amountKopecks) });
            if (fix.termMonths) update({ term: fix.termMonths }, { term_months: fix.termMonths });
          }}
        />
      </fieldset>

      <ErrorNote error={assessmentInput.error} onRetry={assessmentInput.retry} />
      {prefs && (
        <details className="draft-disclosure">
          <summary>Если всю сумму дать не получится</summary>
          <PreferencesSection prefs={prefs} onChange={updatePrefs} amountKopecks={form.amount ?? undefined} onValidityChange={setPrefsInvalid} />
        </details>
      )}

      <details className="draft-disclosure" open={companyInitiallyOpen}>
        <summary>Данные компании</summary>
        <div className="draft-company">
          <CompanySnapshot company={app.company} layout="cards" />
          <div className="draft-company-footer">
            <p className="field-hint">
              Если вы изменили <Link id="draft-company-profile" to="/cabinet/company">профиль компании</Link>, обновите данные в черновике.
            </p>
            {app.allowed_actions.includes("EDIT_DRAFT") && (
              <button type="button" className="btn draft-company-refresh" disabled={companyUpdate.busy || submit.busy} onClick={() => void updateCompany()}>
                <CompanySnapshotIcon icon="refresh" />
                {companyUpdate.busy ? "Обновляем…" : "Обновить данные из профиля"}
              </button>
            )}
          </div>
          {app.allowed_actions.includes("EDIT_DRAFT") && companyUpdated && (
            <p className="field-hint draft-company-status" role="status">Данные компании обновлены.</p>
          )}
          <ErrorNote error={companyUpdate.error} />
        </div>
      </details>

      <section className="draft-documents" aria-labelledby="draft-documents-title">
        <h2 id="draft-documents-title">Документы</h2>
        {plan ? (
          <RequirementsSection
            applicationId={app.id}
            plan={plan}
            legalForm={app.company.legal_form}
            documents={app.documents}
            canUpload={app.allowed_actions.includes("UPLOAD_DOCUMENT")}
            onUploaded={onUploaded}
          />
        ) : (
          <>
            {product && required.length === 0 && <p className="field-hint">Для этого продукта документы не нужны.</p>}
            {required.map((type) => (
              <DocumentSlot
                key={type}
                anchorId={`document-${type}`}
                applicationId={app.id}
                type={type}
                legalForm={app.company.legal_form}
                documents={app.documents}
                enabled={app.allowed_actions.includes("UPLOAD_DOCUMENT")}
                onUploaded={onUploaded}
              />
            ))}
          </>
        )}
      </section>

      <div className="draft-submit">
        {missingFields.length > 0 ? (
          <p className="field-hint" role="status">Заполните перед отправкой: {missingFields.join(", ")}.</p>
        ) : !formReady && <p className="field-hint" role="status">Проверьте отмеченные поля.</p>}
        {!docsReady && <p className="field-hint" role="status">Приложите: {(plan ? missingSubmitDocs.map((r) => r.label) : missingDocs.map((type) => documentLabel[type])).join(", ")}.</p>}
        {!planReady && docsReady && (
          <p className="field-hint" role="status">
            {missingCompanyFields ? "Заполните недостающие поля в профиле компании и обновите данные в черновике." : "Дополните сведения, которые просит банк."}
          </p>
        )}
        {creditHint && <p className="field-hint" role="status">{creditHint}</p>}
        {prefsInvalid && <p className="field-hint" role="status">Проверьте пожелания в разделе «Если всю сумму дать не получится».</p>}
        {user?.can_submit === false && <p className="field-hint">Заявку может отправить только уполномоченный сотрудник.</p>}
        <ErrorNote error={submit.error} />
        <button type="button" id="help-target-submit" className="btn btn-primary" disabled={!ready || submit.busy} onClick={() => void send()}>
          {submit.busy ? "Отправляем…" : "Отправить заявку"}
        </button>
      </div>
    </div>
  );
}

type ToolbarProps = {
  canDelete: boolean;
  saveState: "idle" | "dirty" | "saving" | "saved" | "error";
  savedAt: Date | null;
  saveError: unknown;
  onRetry?: () => void;
  onDiscardConflict?: () => void;
  onDelete: () => Promise<string | null>;
};

function DraftToolbar({ canDelete, saveState, savedAt, saveError, onRetry, onDiscardConflict, onDelete }: ToolbarProps) {
  const [confirming, setConfirming] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const del = useAction();
  const trigger = useRef<HTMLButtonElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);
  useEffect(() => {
    if (confirming) { cancel.current?.focus(); restoreFocus.current = true; }
    else if (restoreFocus.current) { trigger.current?.focus(); restoreFocus.current = false; }
  }, [confirming]);
  const status =
    saveState === "saving"
      ? "Сохраняем…"
      : saveState === "dirty"
        ? "Есть несохранённые изменения"
        : saveState === "error"
          ? "Изменения не сохранились"
        : savedAt
          ? `Сохранено в ${savedAt.toLocaleTimeString("ru-RU", { hour: "2-digit", minute: "2-digit" })}`
          : "Изменения сохраняются автоматически";

  async function confirmDelete() {
    const message = await del.run(onDelete);
    if (message) {
      setNotice(message);
      setConfirming(false);
    }
  }

  return (
    <div className="draft-toolbar" id="draft-save-status">
      <div className="draft-toolbar-row">
        <p className={`autosave autosave-${saveState}`} role="status" aria-live="polite">
          {status}
        </p>
        <div className="draft-toolbar-actions">
          {canDelete && !confirming && (
            <button type="button" ref={trigger} className="btn btn-quiet btn-sm" onClick={() => setConfirming(true)}>
              Удалить черновик
            </button>
          )}
        </div>
      </div>
      {saveState === "error" && <ErrorNote error={saveError} onRetry={onRetry} />}
      {onDiscardConflict && <button type="button" className="btn btn-secondary btn-sm" onClick={onDiscardConflict}>Загрузить серверную версию</button>}
      {confirming && (
        <div className="note note-danger" role="group" aria-labelledby="delete-draft-title">
          <p id="delete-draft-title">
            <strong>Удалить черновик?</strong> Черновик и приложенные файлы удалятся без возможности восстановления.
          </p>
          <div className="draft-toolbar-actions">
            <button type="button" className="btn btn-danger btn-sm" disabled={del.busy} onClick={() => void confirmDelete()}>
              {del.busy ? "Удаляем…" : "Удалить"}
            </button>
            <button type="button" ref={cancel} className="btn btn-quiet btn-sm" disabled={del.busy} onClick={() => setConfirming(false)}>
              Отмена
            </button>
          </div>
        </div>
      )}
      <ErrorNote error={del.error} />
      {notice && (
        <p className="note note-attention" role="status">
          {notice}
        </p>
      )}
    </div>
  );
}

type CompanySnapshotField = [label: string, value: string | undefined];

function CompanySnapshot({ company, layout }: { company: CompanyProfile; layout?: "cards" }) {
  const fields = {
    name: ["Компания", company.name],
    legalForm: company.legal_form ? ["Форма", legalFormLabel[company.legal_form]] : undefined,
    inn: ["ИНН", company.inn],
    taxes: company.tax_periods?.length ? ["Налоговые периоды", company.tax_periods.map(period =>
      `${date(period.from)} — ${period.to ? date(period.to) : "по настоящее время"} · ${period.regimes.map(r => taxRegimeLabel[r]).join(", ")} · НДС: ${vatStatusLabel[period.vat_status]}`).join(" / ")] : undefined,
    financialPeriod: company.financial_period ? ["Отчётный период", `${date(company.financial_period.from)} — ${date(company.financial_period.to)}`] : undefined,
    financialBasis: company.financial_basis ? ["Основание финансовых данных", financialBasisLabel[company.financial_basis]] : undefined,
    obligationsDate: company.obligations_as_of ? ["Обязательства на дату", date(company.obligations_as_of)] : undefined,
    okved: ["Код деятельности (ОКВЭД)", company.okved],
    registered: ["Зарегистрирована", date(company.registered_at)],
    revenue: ["Выручка за 12 мес.", money(company.revenue_12m)],
    profit: ["Прибыль за 12 мес.", money(company.profit_12m)],
    obligations: ["Кредиты и займы", money(company.obligations)],
  } satisfies Record<string, CompanySnapshotField | undefined>;

  if (layout === "cards") {
    return (
      <div className="company-snapshot-cards">
        <dl className="draft-company-grid">
          <CompanySnapshotCard field={fields.name} detail={fields.legalForm} icon="company" />
          <CompanySnapshotCard field={fields.inn} detail={fields.okved} icon="document" />
          {fields.taxes && <CompanySnapshotCard field={fields.taxes} icon="calendar" compact />}
          {fields.financialPeriod && <CompanySnapshotCard field={fields.financialPeriod} icon="calendar" />}
          {fields.financialBasis && <CompanySnapshotCard field={fields.financialBasis} icon="database" />}
          {fields.obligationsDate && <CompanySnapshotCard field={fields.obligationsDate} icon="calendarCheck" />}
        </dl>
        <dl className="draft-company-grid draft-company-metrics">
          <CompanySnapshotCard field={fields.registered} icon="flag" />
          <CompanySnapshotCard field={fields.revenue} icon="chart" />
          <CompanySnapshotCard field={fields.profit} icon="database" />
          <CompanySnapshotCard field={fields.obligations} icon="bank" />
        </dl>
      </div>
    );
  }

  return <Dl items={Object.values(fields).filter(field => field !== undefined)} />;
}

const companySnapshotIconPaths = {
  company: "M9 7V5a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2M3 12h7m4 0h7M5 7h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2Zm5 4h4v2a2 2 0 0 1-4 0v-2Z",
  document: "M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9l-6-6Zm0 0v6h6M8 13h8m-8 4h5",
  calendar: "M7 2v5m10-5v5M3 10h18M5 4h14a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z",
  calendarCheck: "M7 2v5m10-5v5M5 4h14a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Zm4 9 2 2 4-4",
  database: "M21 5c0 1.7-4 3-9 3S3 6.7 3 5s4-3 9-3 9 1.3 9 3ZM3 5v14c0 1.7 4 3 9 3s9-1.3 9-3V5M3 12c0 1.7 4 3 9 3s9-1.3 9-3",
  flag: "M5 21V3m0 1c7-4 7 4 14 0v10c-7 4-7-4-14 0",
  chart: "M3 20h3v-6H3Zm7 0h3V9h-3Zm7 0h3V4h-3Z",
  bank: "M3 9h18L12 3 3 9Zm2 12V9m5 12V9m4 12V9m5 12V9M3 21h18",
  refresh: "M20 4v5h-5M4 20v-5h5M4.5 9A8 8 0 0 1 18 6l2 3M4 15l2 3a8 8 0 0 0 13.5-3",
};

function CompanySnapshotIcon({ icon }: { icon: keyof typeof companySnapshotIconPaths }) {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7"
      strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
      <path d={companySnapshotIconPaths[icon]} />
    </svg>
  );
}

function CompanySnapshotCard({ field: [label, value], detail, icon, compact }: {
  field: CompanySnapshotField;
  detail?: CompanySnapshotField;
  icon: keyof typeof companySnapshotIconPaths;
  compact?: boolean;
}) {
  return (
    <div className="draft-company-card">
      <dt><span className="draft-company-icon"><CompanySnapshotIcon icon={icon} /></span>{label}</dt>
      <dd className={compact ? "draft-company-value-compact" : undefined}>{value}</dd>
      {detail && <dd className="draft-company-detail">{detail[0]} <strong>{detail[1]}</strong></dd>}
    </div>
  );
}

const fieldByPath: Record<string, InfoField> = {
  "company.revenue_12m": "COMPANY_REVENUE_12M",
  "company.profit_12m": "COMPANY_PROFIT_12M",
  "company.obligations": "COMPANY_OBLIGATIONS",
  "form.amount": "APPLICATION_AMOUNT",
  "form.term_months": "APPLICATION_TERM_MONTHS",
  "form.purpose": "APPLICATION_PURPOSE",
};

const companyFields: Partial<Record<InfoField, "revenue_12m" | "profit_12m" | "obligations">> = {
  COMPANY_REVENUE_12M: "revenue_12m",
  COMPANY_PROFIT_12M: "profit_12m",
  COMPANY_OBLIGATIONS: "obligations",
};

function InfoResponse({ app, product, onChange, reload }: Pick<StepProps, "app" | "product" | "onChange" | "reload">) {
  const request = app.info_request!;
  const [creditFieldsValid, setCreditFieldsValid] = useState(true);
  const [credit, setCredit] = useState<ApplicationFormPatch["credit_request"]>(app.form?.credit_request ?? app.draft_fields?.credit_request);
  const [values, setValues] = useState<Partial<Record<InfoField, number | null | string>>>(() => ({
    COMPANY_REVENUE_12M: app.company.revenue_12m?.amount_kopecks,
    COMPANY_PROFIT_12M: app.company.profit_12m?.amount_kopecks,
    COMPANY_OBLIGATIONS: app.company.obligations?.amount_kopecks,
    APPLICATION_AMOUNT: app.form?.amount?.amount_kopecks,
    APPLICATION_TERM_MONTHS: app.form?.term_months,
    APPLICATION_PURPOSE: app.form?.purpose,
  }));
  const [description, setDescription] = useState(app.form?.purpose_description ?? app.draft_fields?.purpose_description ?? app.purpose_description ?? "");
  const documents = latestDocuments(app.documents.filter(doc => !isMock || Date.parse(doc.uploaded_at) >= Date.parse(request.created_at)));
  const send = useAction();
  const intent = useIntent();
  const requirements = request.requirements ?? [];
  const v2 = requirements.length > 0;
  const docRequirements = requirements.filter((r) => r.kind === "DOCUMENT");
  const requestedFields = [...new Set(v2
    ? requirements.filter((r) => r.kind === "FIELD" && r.field_path && fieldByPath[r.field_path]).map((r) => fieldByPath[r.field_path!])
    : request.required_fields)];
  const otherFields = v2 ? requirements.filter((r) => r.kind === "FIELD" && (!r.field_path || !fieldByPath[r.field_path])) : [];
  const profileFields = otherFields.map((r) => r.field_path).filter(isCompanyReplyField);
  const needsProfile = profileFields.length > 0;
  const legacyFinancials = otherFields.some(r => r.id === "assessment_input");
  const questions = otherFields.filter(r => r.id.startsWith("assessment_input:")).map(r => r.id.slice("assessment_input:".length));
  const needsFinancials = legacyFinancials || questions.length > 0;
  const requestedDescription = otherFields.some((r) => r.field_path === "form.purpose_description");
  const unsupported = otherFields.filter((r) =>
    !isCompanyReplyField(r.field_path) && r.field_path !== "form.purpose_description" && r.id !== "assessment_input" && !r.id.startsWith("assessment_input:"),
  );
  const [currentProfile, setCurrentProfile] = useState<CompanyProfile | null>(null);
  const [profileError, setProfileError] = useState<unknown>(null);
  const assessmentInput = useAssessmentInput(app.id, needsFinancials);
  const [financialsDirty, setFinancialsDirty] = useState(false);
  const [financialPreview, setFinancialPreview] = useState<Financials | string>();
  const [preferencesDirty, setPreferencesDirty] = useState(false);
  const financials = assessmentInput.envelope?.assessment_input.financials;
  const financialsReady = !financialsDirty && financialReplyReady(financials, historyPeriods(new Date()));
  const fetchProfile = useCallback(async () => {
    setProfileError(null);
    try {
      const result = await call(clientApi.GET("/client/company"));
      setCurrentProfile(result.profile);
    } catch (error) {
      setCurrentProfile(null);
      setProfileError(error);
    }
  }, []);
  useEffect(() => {
    if (needsProfile) void fetchProfile();
  }, [fetchProfile, needsProfile]);
  const profileReply = currentProfile && needsProfile ? mergeRequestedProfile(app.company, currentProfile, profileFields) : undefined;
  const attachedFor = (r: Requirement) => replyDocuments(r, app.documents);

  const purposes = product ? purposeOrder.filter((purpose) => product.purpose_tags.includes(purpose)) : purposeOrder;
  const fieldErrors = Object.fromEntries(requestedFields.map((field) => {
    const value = values[field];
    if (value === "tooLarge" || value === "format") return [field, moneyInputIssueMessage(value)];
    const invalid = validateInfoValue(field, value);
    if (invalid || !product) return [field, invalid];
    if (field === "APPLICATION_PURPOSE" && !purposes.includes(value as PurposeTag)) return [field, "Выберите цель, которую финансирует этот продукт."];
    if (field === "APPLICATION_AMOUNT" && (Number(value) < product.min_amount.amount_kopecks || Number(value) > product.max_amount.amount_kopecks)) {
      return [field, `Сумма для этого продукта от ${moneyShort(product.min_amount)} до ${moneyShort(product.max_amount)}.`];
    }
    if (field === "APPLICATION_TERM_MONTHS" && (Number(value) < product.min_term_months || Number(value) > product.max_term_months)) {
      return [field, `Срок для этого продукта от ${product.min_term_months} до ${months(product.max_term_months)}.`];
    }
    return [field, null];
  })) as Partial<Record<InfoField, string | null>>;
  const asksPurpose = requestedFields.includes("APPLICATION_PURPOSE");
  const asksDescription = asksPurpose || requestedDescription;
  const descriptionError = requestedDescription && !description.trim()
    ? "Поясните, на что пойдут деньги."
    : asksDescription ? validatePurposeDescription(values.APPLICATION_PURPOSE as string | undefined, description) : null;
  const invalidFields = requestedFields.filter((field) => fieldErrors[field]);
  const missingDocuments = v2
    ? docRequirements.filter((r) => attachedFor(r).length === 0).map((r) => r.label)
    : request.required_document_types.filter((type) => !documents.some((document) => document.document_type === type)).map((t) => documentLabel[t]);
  const creditHint = securitySubmitHint(credit, creditFieldsValid);
  const canSend = !creditHint && !invalidFields.length && !descriptionError && !missingDocuments.length &&
    !preferencesDirty && (!needsProfile || (profileReply && !profileReply.missing.length)) &&
    (!needsFinancials || (!!financials && !financialsDirty && questions.every(path => hasFinancialAnswer(financials, path)))) &&
    !unsupported.length;

  const steps: FormStep[] = invalidFields.map(f => ({ text: `${infoFieldLabel[f]}. ${fieldErrors[f]}`, target: `info-${f}` }));
  if (descriptionError) steps.push({ text: descriptionError, target: "info-purpose-description" });
  if (needsProfile && (!profileReply || profileReply.missing.length)) steps.push({ text: "Дополните запрошенные сведения о компании в профиле.", target: "info-company-profile" });
  if (needsFinancials) {
    const preview = financialsDirty && typeof financialPreview === "object" ? financialPreview : financials;
    const missing = otherFields.filter(r => r.id.startsWith("assessment_input:") && (!preview || !hasFinancialAnswer(preview, r.id.slice("assessment_input:".length))));
    if (!assessmentInput.envelope) steps.push({ text: assessmentInput.error ? "Повторите загрузку финансовых сведений." : "Дождитесь загрузки финансовых сведений.", target: "info-financials" });
    else if (financialsDirty && typeof financialPreview === "string") steps.push({ text: financialPreview, target: "info-financials" });
    else if (missing.length) steps.push(...missing.map(r => ({ text: `Заполните показатель «${r.label}» для ответа банку.`, target: `financial-field:${r.id.slice("assessment_input:".length)}` })));
    else if (financialsDirty) steps.push({ text: "Сохраните изменения финансовых сведений для ответа банку.", target: "financial-save" });
    else if (!financials) steps.push({ text: "Укажите известные финансовые сведения и сохраните их для ответа банку.", target: "financial-open" });
  }
  if (creditHint) steps.push({ text: creditHint, target: "credit-security" });
  for (const r of docRequirements.filter(r => !attachedFor(r).length)) steps.push({ text: `Приложите запрошенный документ «${r.label}».`, target: `help-target-requirement:${r.id}` });
  if (!v2) for (const t of request.required_document_types.filter(t => !documents.some(d => d.document_type === t))) steps.push({ text: `Приложите документ «${documentLabel[t]}».`, target: `document-${t}` });
  if (preferencesDirty) steps.push({ text: "Проверьте и сохраните изменения пожеланий к кредиту.", target: "info-preferences" });
  if (unsupported.length) steps.push({ text: `Уточните у банка способ передачи сведений «${unsupported.map(r => r.label).join(", ")}».` });
  if (!steps.length && canSend) steps.push(send.busy ? { text: "Ответ отправляется. Дождитесь подтверждения банка." } : { text: "Проверьте подготовленные сведения и отправьте ответ банку.", target: "info-submit" });

  async function submit() {
    if (!canSend || send.busy) return;
    const company = profileReply?.company ?? { ...app.company };
    const fields: ApplicationFormPatch = credit ? { credit_request: credit } : {};
    for (const f of requestedFields) {
      const key = companyFields[f];
      if (key) company[key] = rub(values[f] as number);
      if (f === "APPLICATION_AMOUNT") fields.amount = rub(values[f] as number);
      if (f === "APPLICATION_TERM_MONTHS") fields.term_months = Number(values[f]);
      if (f === "APPLICATION_PURPOSE") {
        fields.purpose = values[f] as PurposeTag;
      }
    }
    if (asksDescription) fields.purpose_description = description;
    await send.run(async () => {
      await intent.send((key) =>
        call(
          clientApi.POST("/client/applications/{application_id}/info", {
            params: { path: { application_id: app.id }, header: { "Idempotency-Key": key } },
            body: {
              request_id: request.id,
              ...(needsProfile || requestedFields.some((f) => companyFields[f]) ? { company } : {}),
              ...(Object.keys(fields).length ? { fields } : {}),
              ...(v2 ? {
                document_ids: [...new Set([
                  ...docRequirements.flatMap((r) => attachedFor(r).map((d) => d.id)),
                  ...(credit?.securities.flatMap((item) => item.document_ids) ?? []),
                ])],
              } : {}),
            },
          }),
        ),
      );
      await reload();
    });
  }

  return (
    <div className="info-request" id="requirements" tabIndex={-1}>
      <FormGuidance steps={send.busy ? [{ text: "Ответ отправляется. Дождитесь подтверждения банка." }] : steps}
        formValues={{
          ...(requestedFields.includes("APPLICATION_AMOUNT") && { amountKopecks: !fieldErrors.APPLICATION_AMOUNT && typeof values.APPLICATION_AMOUNT === "number" ? values.APPLICATION_AMOUNT : undefined }),
          ...(requestedFields.includes("APPLICATION_TERM_MONTHS") && { termMonths: !fieldErrors.APPLICATION_TERM_MONTHS && typeof values.APPLICATION_TERM_MONTHS === "number" ? values.APPLICATION_TERM_MONTHS : undefined }),
          ...(asksPurpose && { purpose: !fieldErrors.APPLICATION_PURPOSE && typeof values.APPLICATION_PURPOSE === "string" ? values.APPLICATION_PURPOSE : undefined }),
        }} />
      <blockquote>{request.message}</blockquote>
      <p className="field-hint">Запрос от {dateTime(request.created_at)}</p>
      <div className="form-grid">
        {requestedFields.map((f) => (
          <Field key={f} label={infoFieldLabel[f]} htmlFor={`info-${f}`} error={fieldErrors[f]}>
            {f === "APPLICATION_PURPOSE" ? (
              <Select id={`info-${f}`} aria-invalid={!!fieldErrors[f]} value={(values[f] as string) ?? ""} onChange={(e) => setValues({ ...values, [f]: e.target.value })}>
                <option value="">Выберите цель кредита</option>
                {purposes.map((p) => (
                  <option key={p} value={p}>
                    {purposeLabel[p]}
                  </option>
                ))}
              </Select>
            ) : f === "APPLICATION_TERM_MONTHS" ? (
              <TermInput id={`info-${f}`} maxMonths={product?.max_term_months} aria-invalid={!!fieldErrors[f]} value={(values[f] as number) ?? ""} onChange={(e) => setValues({ ...values, [f]: e.target.value === "" ? null : Number(e.target.value) })} />
            ) : (
              <MoneyInput id={`info-${f}`} invalid={!!fieldErrors[f]} allowNegative={f === "COMPANY_PROFIT_12M"} value={typeof values[f] === "number" ? values[f] : undefined} onChange={(v, issue) => setValues({ ...values, [f]: issue ?? v ?? null })} />
            )}
          </Field>
        ))}
      </div>
      {asksDescription && (
        <Field
          label="На что пойдут деньги"
          htmlFor="info-purpose-description"
          error={requestedDescription || values.APPLICATION_PURPOSE === "OTHER" || description.length > 0 ? descriptionError : null}
          hint={values.APPLICATION_PURPOSE === "OTHER" ? "Укажите, что планируете оплатить" : "Необязательно"}
        >
          <textarea id="info-purpose-description" rows={3} maxLength={PURPOSE_DESCRIPTION_MAX * 2} value={description}
            aria-invalid={!!descriptionError} onChange={(e) => setDescription(limitCodePoints(e.target.value, PURPOSE_DESCRIPTION_MAX))} />
        </Field>
      )}
      {needsProfile && (
        <div className="note note-attention">
          <p>{profileReply && !profileReply.missing.length ? "Ответ будет включать запрошенные сведения из профиля компании." : "Банк просит уточнить сведения о компании. Заполните их в профиле и вернитесь к ответу."}{" "}
            <Link id="info-company-profile" to="/cabinet/company">Открыть сведения о бизнесе</Link></p>
          <ErrorNote error={profileError} onRetry={fetchProfile} />
        </div>
      )}
      {!isMock && <PreferencesEditor id={app.id} amount={app.form?.amount?.amount_kopecks} onSaved={reload} onDirty={setPreferencesDirty} />}
      {needsFinancials && <div id="info-financials">
        <ErrorNote error={assessmentInput.error} onRetry={assessmentInput.retry} />
        {assessmentInput.envelope ? <FinancialEditor id={app.id} questions={legacyFinancials ? undefined : questions} legalForm={app.company.legal_form} value={financials}
          onDirty={setFinancialsDirty} onPreview={setFinancialPreview} onReload={assessmentInput.retry} onSave={async (value, previous) => {
            const saved = await saveFinancialInput(app.id, previous, value);
            assessmentInput.setEnvelope(saved);
            await reload();
          }} /> : !assessmentInput.error && <Loading label="Загружаем финансовые сведения…" />}
        {legacyFinancials && assessmentInput.envelope && !financialsReady && <p className="field-hint" role="status">Для полного расчёта банку нужны резерв, доля крупнейшего клиента, показатели за каждый из 12 месяцев и график действующих долгов. Можно сохранить известные значения.</p>}
      </div>}
      {unsupported.length > 0 && (
        <p className="note note-attention">Уточните у банка, как передать сведения: {unsupported.map((r) => r.label.toLowerCase()).join(", ")}.</p>
      )}
      {needsProfile && currentProfile && <CompanySnapshot company={currentProfile} />}
      {(credit || (product?.security_kinds?.length ?? 0) > 0 || (product?.financing_modes?.length ?? 0) > 1) && (
        <CreditRequestEditor
          product={product}
          request={credit}
          documents={app.documents}
          applicationId={app.id}
          beforeUpload={async () => true}
          onChange={(next, valid) => { setCredit(next); setCreditFieldsValid(valid); }}
          onUploaded={(doc) => {
            onChange({ ...app, documents: [...app.documents.filter((existing) => existing.id !== doc.id), doc] });
            void reload();
          }}
        />
      )}
      {v2
        ? docRequirements.map((r) => (
            <DocumentSlot
              key={r.id}
              applicationId={app.id}
              requirement={r}
              legalForm={app.company.legal_form}
              documents={app.documents}
              responseDocuments={attachedFor(r)}
              enabled
              onUploaded={(doc) => {
                onChange({ ...app, documents: [...app.documents.filter((existing) => existing.id !== doc.id), doc] });
                void reload();
              }}
            />
          ))
        : request.required_document_types.map((type) => (
            <DocumentSlot
              key={type}
              anchorId={`document-${type}`}
              applicationId={app.id}
              type={type}
              legalForm={app.company.legal_form}
              documents={documents}
              enabled
              onUploaded={(doc) => {
                onChange({ ...app, documents: [...app.documents.filter((existing) => existing.id !== doc.id), doc] });
                void reload();
              }}
            />
          ))}
      {creditHint && <p className="field-hint" role="status">{creditHint}</p>}
      {invalidFields.length > 0 && <p className="field-hint" role="status">Проверьте поля: {invalidFields.map((field) => infoFieldLabel[field]).join(", ")}.</p>}
      {missingDocuments.length > 0 && <p className="field-hint" role="status">Не хватает документов: {missingDocuments.join(", ")}.</p>}
      <ErrorNote error={send.error} />
      <button type="button" id="info-submit" className="btn btn-primary" disabled={!canSend || send.busy} onClick={() => void submit()}>
        {send.busy ? "Отправляем…" : "Отправить ответ банку"}
      </button>
    </div>
  );
}

function OfferStep({ app, reload }: { app: ClientApplication; reload: () => Promise<void> }) {
  const offer = app.offer ?? recallOffer(app.id);
  if (offer) return <OfferView app={app} offer={offer} reload={reload} />;
  return (
    <p className="note note-attention">
      Предложение принято, но условия для подписи сейчас не загрузились. Обновите страницу чуть позже или обратитесь в банк.
    </p>
  );
}

function OfferView({ app, offer, reload }: { app: ClientApplication; offer: Offer; reload: () => Promise<void> }) {
  const now = useNow();
  const act = useAction();
  const intents = { accept: useIntent(), decline: useIntent(), sign: useIntent() };
  const [confirmDecline, setConfirmDecline] = useState(false);
  const [simulated, setSimulated] = useState(false);
  const expired = Date.parse(offer.expires_at) <= now;
  const scheduleExpired = !!offer.credit_terms?.payment_schedule?.[0] && Date.parse(offer.credit_terms.payment_schedule[0].due_date + "T00:00:00Z") <= now;
  const canAccept = !expired && !scheduleExpired && app.allowed_actions.includes("ACCEPT_OFFER");
  const canSign = !scheduleExpired && app.allowed_actions.includes("SIGN");
  const accepted = !canAccept && canSign;
  const counter = offer.kind === "COUNTER_OFFER";
  const differentProduct = offer.product_id !== app.product_id;

  const paths = {
    accept: "/client/applications/{application_id}/offer/accept",
    decline: "/client/applications/{application_id}/offer/decline",
    sign: "/client/applications/{application_id}/sign",
  } as const;

  async function post(action: keyof typeof paths) {
    await act.run(async () => {
      await intents[action].send((key) =>
        call(clientApi.POST(paths[action], { params: { path: { application_id: app.id }, header: { "Idempotency-Key": key } }, body: { offer_id: offer.id } })),
      );
      if (action === "accept") rememberOffer(app.id, offer);
      await reload();
    });
  }

  return (
    <div className={`offer${counter ? " offer-counter" : ""}`} id="offer" tabIndex={-1}>
      {accepted && <p className="offer-accepted">Вы приняли эти условия. Осталось подписать договор.</p>}
      {counter && !accepted && app.status === "OFFER_AVAILABLE" && (
        <p className="offer-note">
          Банк предлагает {differentProduct ? "другой кредит" : "другие условия"}.
        </p>
      )}
      <div className="offer-grid">
        <div className="offer-main">
          <span>{productName(offer.product_name)}</span>
          <strong className="amount">{money(offer.amount)}</strong>
          <span>
            на {months(offer.term_months)} под {rate(offer.rate_bps)} годовых
          </span>
        </div>
        <Dl
          items={[
            ...(app.status !== "OFFER_AVAILABLE" ? [] : ([["Предложение действует", `до ${dateTime(offer.expires_at)}, ${timeLeft(offer.expires_at)}`]] as [string, string][])),
          ]}
        />
      </div>
      {app.form?.amount && app.form.term_months && (counter || app.form.amount.amount_kopecks !== offer.amount.amount_kopecks || app.form.term_months !== offer.term_months) && (
        <CompareBars rows={offerRows({ amount: app.form.amount, term_months: app.form.term_months }, offer)} />
      )}
      <CreditTermsView terms={offer.credit_terms} />
      {offer.explanation && <p className="offer-explanation">{offer.explanation}</p>}
      {scheduleExpired && <p className="note note-attention">Даты графика устарели. Банк пересчитает условия и направит новое предложение для вашего согласия.</p>}
      {expired && app.status === "OFFER_AVAILABLE" && <p className="note note-attention">Срок предложения истёк.</p>}
      {canAccept && !isMock && (!offer.credit_terms || offer.credit_terms.financing_mode === "SINGLE") && (
        <PurchaseGuidance key={offer.id + ":" + app.version} applicationId={app.id} version={app.version} offer_id={offer.id} />
      )}
      <ErrorNote error={act.error} />
      {canAccept && (
        <div className="form-actions">
          <button type="button" className="btn btn-primary" disabled={act.busy} onClick={() => void post("accept")}>
            Принять предложение
          </button>
          {app.allowed_actions.includes("DECLINE_OFFER") &&
            (confirmDecline ? (
              <span className="confirm">
                Заявка будет закрыта.
                <button type="button" className="btn btn-danger btn-sm" disabled={act.busy} onClick={() => void post("decline")}>
                  Да, отказаться
                </button>
                <button type="button" className="btn btn-quiet btn-sm" onClick={() => setConfirmDecline(false)}>
                  Нет
                </button>
              </span>
            ) : (
              <button type="button" className="btn btn-quiet" onClick={() => setConfirmDecline(true)}>
                Отказаться
              </button>
            ))}
        </div>
      )}
      {canSign && (
        <div id="documents" tabIndex={-1}><div className="sign" id="help-target-signature">
          <h3>Подписание договора</h3>
          <p>
            {offer.credit_terms?.financing_mode === "NON_REVOLVING_LINE"
              ? "Проверьте лимит линии, срок выборки и ставку. После открытия линии вы сможете запрашивать транши отдельно."
              : "Проверьте сумму, срок и ставку предложения перед подтверждением. После подписания заявка перейдёт к выдаче."}
          </p>
          <label className="check">
            <input type="checkbox" checked={simulated} onChange={(e) => setSimulated(e.target.checked)} />
            Подтверждаю выбранные условия кредита
          </label>
          <button type="button" className="btn btn-primary" disabled={!simulated || act.busy} onClick={() => void post("sign")}>
            Подписать договор
          </button>
        </div></div>
      )}
    </div>
  );
}

function CancelButton({ app, reload }: { app: ClientApplication; reload: () => Promise<void> }) {
  const [open, setOpen] = useState(false);
  const [reason, setReason] = useState("");
  const act = useAction();
  const intent = useIntent();
  const reasonError = isBoundedText(reason, CANCEL_REASON_MAX) ? null : "Проверьте причину отзыва, в ней должно быть до 500 символов.";
  if (!open) {
    return (
      <button type="button" className="btn btn-quiet cancel-link" onClick={() => setOpen(true)}>
        Отозвать заявку
      </button>
    );
  }
  return (
    <div className="cancel-box">
      <Field label="Почему отзываете? Необязательно" htmlFor="cancel-reason" error={reasonError}>
        <textarea id="cancel-reason" rows={2} maxLength={CANCEL_REASON_MAX * 2} value={reason}
          aria-invalid={!!reasonError} onChange={(e) => setReason(limitCodePoints(e.target.value, CANCEL_REASON_MAX))} />
      </Field>
      <ErrorNote error={act.error} />
      <div className="form-actions">
        <button
          type="button"
          className="btn btn-danger"
          disabled={act.busy || !!reasonError}
          onClick={() =>
            void act.run(async () => {
              await intent.send((key) =>
                call(
                  clientApi.POST("/client/applications/{application_id}/cancel", {
                    params: { path: { application_id: app.id }, header: { "Idempotency-Key": key } },
                    body: reason.trim() ? { reason: reason.trim() } : {},
                  }),
                ),
              );
              await reload();
            })
          }
        >
          Отозвать
        </button>
        <button type="button" className="btn btn-quiet" onClick={() => setOpen(false)}>
          Не отзывать
        </button>
      </div>
    </div>
  );
}

function SummaryDocuments({ applicationId, documents }: { applicationId: string; documents: ClientApplication["documents"] }) {
  const [open, setOpen] = useState(documents.length <= 2);
  return (
    <details className="summary-documents" open={open} onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>Документы <span className="summary-document-count">{documents.length}</span></summary>
      <ul className="attachment-list summary-documents-list" role="list" aria-label="Файлы заявки" tabIndex={documents.length > 2 ? 0 : undefined}>
        {documents.map(doc => (
          <li key={doc.id} id={`help-target-document:${doc.id}`}>
            <DownloadDocument applicationId={applicationId} document={doc} />
          </li>
        ))}
      </ul>
    </details>
  );
}

function Summary({ app }: { app: ClientApplication }) {
  return (
    <details className="panel summary">
      <summary>Данные заявки</summary>
      <Dl
        items={[
          ["Сумма", money(app.form?.amount)],
          ["Срок", months(app.form?.term_months)],
          ["Цель", app.form?.purpose ? purposeLabel[app.form.purpose] : "—"],
          ["На что потратить", app.form?.purpose_description || app.purpose_description || "—"],
          ...(app.form?.credit_request ? [["Запрошенный режим финансирования", app.form.credit_request.financing_mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия"]] as [string, string][] : []),
          ["Создана", dateTime(app.created_at)],
        ]}
      />
      {app.documents.length > 0
        ? <SummaryDocuments applicationId={app.id} documents={app.documents} />
        : <p className="summary-documents-empty">Документы не приложены</p>}
      <CompanySnapshot company={app.company} layout={app.status === "UNDER_REVIEW" ? "cards" : undefined} />
    </details>
  );
}

function Timeline({ id, version }: { id: string; version: number }) {
  const [items, setItems] = useState<TimelineEntry[] | null>(null);
  const [error, setError] = useState<unknown>(null);
  useEffect(() => {
    call(clientApi.GET("/client/applications/{application_id}/timeline", { params: { path: { application_id: id } } }))
      .then((r) => {
        setItems(r.items);
        setError(null);
      })
      .catch(setError);
  }, [id, version]);
  if (error instanceof ApiError && error.status === 501) return null;
  return (
    <section className="timeline-wrap" id="timeline" tabIndex={-1} aria-labelledby="timeline-title">
      <h2 id="timeline-title">История</h2>
      <ErrorNote error={error} />
      {items && (
        <ol className="timeline">
          {[...items].reverse().map((e) => (
            <li key={e.id}>
              <time dateTime={e.occurred_at}>{dateTime(e.occurred_at)}</time>
              <div>
                <strong>{e.message ? systemMessage(e.message) : clientStatusLabel[e.status]}</strong>
                {e.message && <p>{clientStatusLabel[e.status]}</p>}
              </div>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}
