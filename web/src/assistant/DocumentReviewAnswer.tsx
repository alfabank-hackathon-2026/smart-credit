import { AttachmentRow } from "../components/AttachmentRow";
import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import { ReviewSourceLinks } from "./ReviewSourceLinks";
import { compactModelReport, reviewSources } from "./documentEvidence";
import { openFormStep, type ReviewFormValues } from "./formGuidance";
import { useDocumentAnalyses, type DocumentAnalyses } from "./DocumentAnalysisCard";
import { analysisLabels, completedReadLabel, needsReviewOriginal, pendingAnalysis } from "./savedAnalysis";
import { bankApi, getSessionEpoch, isMock } from "../api/http";
import { analysisAccessLost, fileUnavailable, readAnalysis, readReviewOriginal, type DocumentAccessNotice } from "./documentAnalysis";
import { ApiError, call, errorMessage } from "../api/problem";
import { documentLabel, infoFieldLabel } from "../lib/labels";
import type { ClientApplication, BankCase } from "../api/types";
import type { DocumentReview, ReviewInput } from "./documentReview";
import { documentReviewContext, type DocumentRequestDraft } from "./documentReviewRequest";
import type { DocumentSelection } from "./documentSelection";

export { isDocumentReviewQuestion, type DocumentRequestDraft } from "./documentReviewRequest";

interface Props {
  audience: "client" | "analyst";
  record: ClientApplication | BankCase;
  version: number;
  selection: Extract<DocumentSelection, { kind: "review" }>;
  detailed: boolean;
  formValues?: ReviewFormValues;
  onAccessLost?: () => void;
  onAvailable?: (ids: string[]) => void;
  onNavigate?: () => void;
  onDraft?: (draft: DocumentRequestDraft) => void;
}

const fileStatus = { parsed: "Прочитан", partial: "Прочитан частично", unreadable: "Не удалось прочитать" };
export function DocumentReviewAnswer(props: Props) {
  if (!isMock) return <LiveDocumentReview {...props} />;
  const documents = props.record.documents.filter(doc => props.selection.ids.includes(doc.id));
  if (!documents.length) return <p>В заявке пока нет прикреплённых файлов.</p>;
  return <><ul className="attachment-list" role="list">{documents.map(doc => <li key={doc.id}><AttachmentRow name={doc.file_name} /></li>)}</ul>
    <p>В демоверсии сохранены только сведения о файле. Содержимое проверить нельзя.</p></>;
}

function LiveDocumentReview({ audience, record, version, selection, detailed, formValues, onDraft, onAccessLost, onAvailable, onNavigate }: Props) {
  const scopeRequest = useRef<AbortController | null>(null);
  const markAvailable = useEffectEvent((ids: string[]) => onAvailable?.(ids));
  useLayoutEffect(() => {
    const controller = new AbortController();
    scopeRequest.current = controller;
    return () => scopeRequest.current?.abort();
  }, []);
  useEffect(() => {
    function forget(event: Event) {
      const detail = (event as CustomEvent<DocumentAccessNotice>).detail;
      if (detail.audience !== audience || detail.applicationId !== record.id) return;
      if (!detail.fileOnly) { onAccessLost?.(); return; }
      if (!selection.ids.includes(detail.documentId)) return;
      // A source can disappear while the user is reading an earlier answer or transferring a draft.
      scopeRequest.current?.abort();
      scopeRequest.current = new AbortController();
      setReview(undefined);
      setTransferred(false);
      setTransferring(false);
    }
    window.addEventListener(analysisAccessLost, forget);
    return () => window.removeEventListener(analysisAccessLost, forget);
  }, [audience, record.id, onAccessLost, selection.ids]);
  const [source] = useState(() => ({ ...record, documents: record.documents.filter(d => selection.ids.includes(d.id)) }));
  const [context] = useState(() => ({ ...documentReviewContext(record), ...formValues, selectedFilesOnly: selection.limited }));
  const [review, setReview] = useState<{ analyses: DocumentAnalyses; result: DocumentReview }>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [transferred, setTransferred] = useState(false);
  const [transferring, setTransferring] = useState(false);
  const stale = source.id !== record.id || version !== record.version || source.documents.length !== selection.ids.length ||
    !source.documents.every(doc => record.documents.some(current => current.id === doc.id && current.sha256 === doc.sha256));
  const analyses = useDocumentAnalyses(source, audience, attempt, !stale);
  const result = review?.analyses === analyses ? review?.result : undefined;
  const pending = analyses && [...analyses.reports.values()].some(report => report && pendingAnalysis(report.state));
  useEffect(() => {
    if (stale || !analyses || analyses.error || pending) return;
    const checked = analyses;
    const { reports, unavailable } = checked;
    const controller = new AbortController();
    const { signal } = controller;
    async function read() {
      const { reviewDocuments } = await import("./documentReview");
      const inputs: ReviewInput[] = source.documents.filter(document => !unavailable.has(document.id)).map(document => {
        const saved = reports.get(document.id);
        if (saved && !needsReviewOriginal(saved, document.file_name)) return { document, analysis: saved };
        return {
          document, analysis: saved ?? undefined,
          load: async () => {
            signal.throwIfAborted();
            try {
              return await readReviewOriginal(audience, source.id, document.id, signal);
            } catch (e) {
              signal.throwIfAborted();
              if (e instanceof ApiError && [401, 403, 404].includes(e.status)) throw e;
              return undefined;
            }
          },
        };
      });
      signal.throwIfAborted();
      const reviewed = await reviewDocuments(inputs, context, signal);
      if (!signal.aborted) {
        markAvailable(reviewed.documents.map(doc => doc.id));
        setReview({ analyses: checked, result: reviewed });
      }
    }
    void read().catch(e => {
      if (e instanceof ApiError && [401,403,404].includes(e.status)) return;
      if (!signal.aborted) setError(e instanceof ApiError ? e.message : "Не удалось завершить проверку документов.");
    });
    return () => controller.abort();
  }, [source, context, audience, stale, analyses, pending]);

  if (stale) return <p>Заявка изменилась. Укажите актуальный файл для проверки.</p>;
  if (error || analyses?.error) return <div role="status"><p>{error || analyses?.error}</p><button className="btn btn-secondary btn-sm" type="button" onClick={() => { setError(""); setReview(undefined); setAttempt(n => n + 1); }}>Повторить проверку</button></div>;
  if (pending && analyses) return <div role="status"><p>Проверка продолжается. Сравнение появится после обработки вложений.</p>
    <ul className="attachment-list" role="list">{source.documents.filter(doc => !analyses.unavailable.has(doc.id)).map(doc => {
      const report = analyses.reports.get(doc.id);
      return <li key={doc.id}><AttachmentRow name={doc.file_name} detail={completedReadLabel(report) ?? analysisLabels[report?.state ?? "not_analyzed"]} />
        {report?.checks.filter(c => c.status !== "passed").map(c => <p key={c.code}>{c.message} {c.source}</p>)}
      </li>;
    })}</ul></div>;
  if (!result || !analyses) return <p role="status" aria-busy="true">Проверяю документы заявки…</p>;
  const incomplete = analyses.unavailable.size > 0;
  const canDraft = !incomplete && audience === "analyst" && !!onDraft && "application" in record && record.allowed_actions.includes("DECIDE");
  const request = !selection.limited && record.status === "NEEDS_INFO" ? record.info_request : undefined;
  const requestLabels = request?.requirements?.length ? request.requirements.map(item => item.label) : [
    ...(request?.required_fields ?? []).map(field => infoFieldLabel[field]),
    ...(request?.required_document_types ?? []).map(type => documentLabel[type]),
  ];
  const single = result.documents.length === 1 ? result.documents[0] : undefined;
  const singleReadLabel = single && !single.recognizedScan ? completedReadLabel(analyses.reports.get(single.id), single.status === "partial") : undefined;
  const findings = result.findings.filter(item => !incomplete || item.documentIds.length > 0);
  const outstanding = findings.filter(item => item.kind === "issue" || (item.kind === "comparison" && item.action));
  const observations = findings.filter(item => !outstanding.includes(item));
  const unreadable = result.documents.filter(doc => doc.status === "unreadable");
  const headlineChecks = !outstanding.length && single ? single.checks.filter(check =>
    check.kind === "balance" || check.kind === "payments" || (check.kind === "owner" && check.state !== "passed" && !observations.length)) : [];
  function locationLink(id: string, label: string) {
    if (!document.getElementById(id) && id.startsWith("help-target-document:")) id = "help-analysis-" + id.slice("help-target-document:".length);
    if (!document.getElementById(id)) return null;
    return <a className="helper-field-link" href={`#${encodeURIComponent(id)}`} onClick={event => {
      event.preventDefault();
      onNavigate?.();
      openFormStep(id);
    }}>{label}</a>;
  }
  const citation = { audience, applicationId: source.id, documents: source.documents };
  function detailCitation(id: string, line: string) {
    const report = analyses?.reports.get(id);
    if (!report || !compactModelReport(report)) return null;
    const check = report.checks.find(c => c.code.startsWith("model_conflict_") && line.startsWith(c.label + " · " + c.message));
    return <ReviewSourceLinks {...citation} sources={reviewSources(id, line)} fieldKey={check?.code.slice("model_conflict_".length)} />;
  }
  const moneyFocus = !["review", "period", "compare"].includes(selection.focus);
  function moneyLines(doc: DocumentReview["documents"][number]) {
    const items = (doc.money ?? []).filter(item => selection.focus === "money" || selection.focus === "compare" || item.field === selection.focus);
    if (!items.length) return <p>Однозначное денежное значение по этому вопросу в файле не установлено.</p>;
    return <>
      {selection.focus === "money" && items.length > 1 && <p>В документе несколько денежных показателей. Какой из них вас интересует?</p>}
      <ul>{items.map(item => <li key={item.field}>{item.label} — {item.formatted} ({item.at}). {item.manual && "Сверьте распознанное значение в оригинале."}
        <ReviewSourceLinks {...citation} sources={item.sources} fieldKey={item.field} /></li>)}</ul>
    </>;
  }
  function findingList(items: DocumentReview["findings"]) {
    return <ul>{items.map((item, index) => <li key={index}>{item.message}
      {audience === "client" && item.action && <p><strong>Что исправить.</strong> {item.action}</p>}
      <ReviewSourceLinks {...citation} sources={item.sources} />
      {item.requirementId && <> {locationLink(`help-target-requirement:${item.requirementId}`, "К требованию")}</>}
    </li>)}</ul>;
  }
  return <div className="document-review-answer" aria-label="Результат проверки документов">
    {moneyFocus && result.documents.map(doc => <div key={doc.id}><strong>{doc.name}</strong>{moneyLines(doc)}</div>)}
    {selection.focus === "compare" && <div>
      {result.documents.length < 2 ? <p>Для сравнения нужны два разных доступных документа.</p> : <>
        <strong>Сопоставление выбранных файлов</strong>
        {result.documents.map(doc => <div key={doc.id}><p><strong>{doc.name}</strong></p>
          {doc.period && <><p>Период — {doc.period.value.from} — {doc.period.value.to} ({doc.period.at}). {doc.period.manual && "Сверьте даты в оригинале."}</p>
            <ReviewSourceLinks {...citation} sources={doc.period.sources} /></>}{moneyLines(doc)}</div>)}
        {result.documents.some(doc => doc.money?.some(item => item.field === "amount")) &&
          result.documents.some(doc => !doc.money?.some(item => item.field === "amount")) &&
          <p>Сумма кредита указана только в части файлов. По поступлениям, списаниям или остатку на счёте подтвердить её нельзя.</p>}
      </>}
    </div>}
    {selection.focus === "period" && result.documents.map(doc => <div key={doc.id}><p><strong>{doc.name}.</strong>{" "}
      {doc.period ? <>{doc.period.manual ? "Распознан период" : "В документе указан период"} {doc.period.value.from} — {doc.period.value.to} ({doc.period.at}).
        {doc.period.manual && " Сверьте даты в оригинале."}</> : "Период в содержимом документа установить не удалось. Сверьте даты в оригинале."}</p>
      {doc.period && <ReviewSourceLinks {...citation} sources={doc.period.sources} groupAdjacent />}</div>)}
    {!source.documents.length && <p><strong>В заявке пока нет прикреплённых файлов.</strong></p>}
    {incomplete && <div role="status"><p><strong>Документ недоступен</strong></p>
      <p>{result.documents.length
        ? `Для проверки доступно файлов: ${result.documents.length} из ${source.documents.length}. Ниже приведены результаты по этим файлам.`
        : "В деле есть сведения о вложениях, но их содержимое сейчас недоступно для проверки."}</p>
      <button type="button" className="btn btn-secondary btn-sm" onClick={() => { setReview(undefined); setAttempt(n => n + 1); }}>Повторить проверку</button>
    </div>}
    {unreadable.map(doc => <div key={doc.id}><strong>Не удалось прочитать «{doc.name}».</strong>
      <p>{doc.details[0]} {locationLink(`help-target-document:${doc.id}`, "К файлу в заявке")}</p></div>)}
    {outstanding.length > 0 && <div><strong>Что стоит уточнить</strong>
      {findingList(detailed ? outstanding : outstanding.slice(0, 1))}
      {!detailed && outstanding.length > 1 && <details><summary>Остальные замечания ({outstanding.length - 1})</summary>
        {findingList(outstanding.slice(1))}</details>}
    </div>}
    {headlineChecks.map((check, index) => <div key={check.kind}>
      <p>{index === 0 ? <strong>{(!detailed && check.shortText) || check.text}</strong> : check.text}</p>
      <ReviewSourceLinks {...citation} sources={check.sources} groupAdjacent />
    </div>)}
    {!incomplete && result.documents.length > 0 && !unreadable.length && !findings.length && !headlineChecks.length &&
      <p>{singleReadLabel ? <strong>{singleReadLabel}</strong> : <><strong>{single ? `Проверка файла «${single.name}».` : `Проверено файлов: ${result.documents.length}.`}</strong> {
        result.documents.some(doc => doc.status === "partial") ? "Часть сведений требует сверки с оригиналом." : "По проверенным полям расхождений не обнаружено."}</>}</p>}
    {request && <div className="review-next-step">
      <p><strong>{audience === "analyst" ? "Ожидаем ответ клиента." : "Банк ждёт ваш ответ."}</strong>{" "}
        {requestLabels.length ? `В открытом запросе — ${requestLabels.map(label => `«${label}»`).join(", ")}.` : request.message}
        {request.required_fields.includes("COMPANY_PROFIT_12M") && source.documents.some(doc => doc.document_type === "BANK_STATEMENT") &&
          " Оборотов по счёту недостаточно для расчёта прибыли."}
      </p>
      {audience === "client" && request.required_fields.length === 1 && !request.required_document_types.length
        ? locationLink(`info-${request.required_fields[0]}`, "Перейти к полю") ?? locationLink("requirements", "Открыть запрос банка")
        : locationLink("requirements", "Открыть запрос банка")}
    </div>}
    {canDraft && result.suggestedRequest && <div className="review-draft">
      <strong>Черновик запроса клиенту</strong>
      <p style={{ whiteSpace: "pre-line" }}>{result.suggestedRequest}</p>
      {result.requestSummarized && <p>В черновике замечания сокращены. Подробности приведены выше.</p>}
      <ReviewSourceLinks {...citation} sources={result.requestSources} />
      <button type="button" className="btn btn-secondary btn-sm" disabled={transferring} onClick={async () => {
        const signal = scopeRequest.current?.signal;
        const epoch = getSessionEpoch();
        if (!signal || signal.aborted) return;
        setTransferring(true);
        try {
          const fresh = await call(bankApi.GET("/backoffice/applications/{application_id}", { params: { path: { application_id: source.id } }, signal }));
          if (fresh.version !== version || !fresh.allowed_actions.includes("DECIDE") || (!selection.limited && fresh.documents.length !== source.documents.length) ||
              !source.documents.every(doc => fresh.documents.some(current => doc.id === current.id && current.sha256 === doc.sha256))) {
            throw new ApiError(409, "Данные дела изменились. Проверьте актуальные вложения.");
          }
          for (const doc of source.documents) {
            const current = await readAnalysis("analyst", source.id, doc, signal);
            const previous = analyses.reports.get(doc.id);
            if (current?.revision !== previous?.revision || current?.profile_version !== previous?.profile_version || current?.state !== previous?.state) {
              throw new ApiError(409, "Проверка документа обновилась. Повторите проверку.");
            }
          }
          if (signal.aborted || epoch !== getSessionEpoch()) return;
          onDraft?.({ applicationId: source.id, version, message: result.suggestedRequest, requirementIds: result.requirementIds, documentTypes: result.documentTypes, sources: result.requestSources });
          setTransferred(true);
        } catch (e) {
          if (signal.aborted || fileUnavailable(e)) return;
          if (e instanceof ApiError && [401,403,404].includes(e.status)) onAccessLost?.();
          else setError(errorMessage(e));
        }
        finally { setTransferring(false); }
      }}>Перенести в форму запроса</button>
      {transferred && <p role="status">Черновик перенесён. Проверьте текст и состав запроса перед отправкой.</p>}
    </div>}
    {!!observations.length && (detailed || (!outstanding.length && !headlineChecks.length)
      ? <div><strong>{observations.every(item => item.kind === "limitation") ? "Что осталось проверить" : "По результатам сравнения"}</strong>{findingList(observations)}</div>
      : <details><summary>Сравнение и ограничения ({observations.length})</summary>{findingList(observations)}</details>)}
    {!request && !outstanding.length && single && headlineChecks.some(check => check.state === "unverified") &&
      locationLink(`help-target-document:${single.id}`, "Открыть файл в заявке")}
    {result.documents.filter(doc => doc.status !== "unreadable").map(doc => <details className="review-file" key={doc.id}>
      <summary>Данные из {doc.name}</summary>
      <p>{doc.recognizedScan ? "Скан распознан. Проверьте реквизиты по оригиналу."
        : completedReadLabel(analyses.reports.get(doc.id), doc.status === "partial") ?? (doc.analysisState ? analysisLabels[doc.analysisState] : fileStatus[doc.status])}</p>
      {doc.checks.filter(check => !headlineChecks.includes(check)).map(check => <div key={check.kind}>
        <p>{check.text}</p><ReviewSourceLinks {...citation} sources={check.sources} groupAdjacent />
      </div>)}
      {doc.details.length > 0 && <ul>{doc.details.map((line, index) => <li key={index}>{line}{detailCitation(doc.id, line)}</li>)}</ul>}
      {locationLink(`help-target-document:${doc.id}`, "К файлу в заявке")}
    </details>)}
  </div>;
}
