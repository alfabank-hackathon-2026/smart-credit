import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { openFormStep, type ReviewFormValues } from "./formGuidance";
import { useDocumentAnalyses } from "./DocumentAnalysisCard";
import { analysisLabels, pendingAnalysis } from "./savedAnalysis";
import { bankApi, getSessionEpoch } from "../api/http";
import { analysisAccessLost, readAnalysis } from "./documentAnalysis";
import { readApplicationDocument } from "../api/documentContent";
import { ApiError, call, errorMessage } from "../api/problem";
import type { ClientApplication, BankCase } from "../api/types";
import type { DocumentReview, ReviewInput } from "./documentReview";
import { documentReviewContext, type DocumentRequestDraft } from "./documentReviewRequest";

export { isDocumentReviewQuestion, type DocumentRequestDraft } from "./documentReviewRequest";

interface Props {
  audience: "client" | "analyst";
  record: ClientApplication | BankCase;
  version: number;
  formValues?: ReviewFormValues;
  onAccessLost?: () => void;
  onNavigate?: () => void;
  onDraft?: (draft: DocumentRequestDraft) => void;
}

const fileStatus = { parsed: "Прочитан", partial: "Прочитан частично", unreadable: "Не удалось прочитать" };
const findingTitles = { issue: "Что стоит уточнить", comparison: "Сравнение документов", limitation: "Ограничения проверки" } as const;

export function DocumentReviewAnswer({ audience, record, version, formValues, onDraft, onAccessLost, onNavigate }: Props) {
  const scopeRequest = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    scopeRequest.current = controller;
    return () => controller.abort();
  }, []);
  useEffect(() => {
    function forget(event: Event) {
      const detail = (event as CustomEvent<{ audience: string; applicationId: string }>).detail;
      if (detail?.audience === audience && detail.applicationId === record.id) onAccessLost?.();
    }
    window.addEventListener(analysisAccessLost, forget);
    return () => window.removeEventListener(analysisAccessLost, forget);
  }, [audience, record.id, onAccessLost]);
  const [source] = useState(() => record);
  const [result, setResult] = useState<DocumentReview>();
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [transferred, setTransferred] = useState(false);
  const [transferring, setTransferring] = useState(false);
  const stale = source.id !== record.id || version !== record.version || source.documents.length !== record.documents.length ||
    !source.documents.every((doc, index) => doc.id === record.documents[index]?.id && doc.sha256 === record.documents[index]?.sha256);
  const analyses = useDocumentAnalyses(record, audience, attempt, !stale);
  const pending = analyses && [...analyses.reports.values()].some(report => report && pendingAnalysis(report.state));
  useEffect(() => {
    if (stale || !analyses || analyses.error || pending) return;
    const { reports } = analyses;
    const controller = new AbortController();
    const { signal } = controller;
    async function read() {
      const { reviewDocuments } = await import("./documentReview");
      const inputs: ReviewInput[] = source.documents.map(document => {
        const saved = reports.get(document.id);
        if (saved && saved.state !== "not_analyzed") return { document, analysis: saved };
        return {
          document,
          load: async () => {
            signal.throwIfAborted();
            try {
              return await readApplicationDocument(audience === "analyst" ? "bank" : "client", source.id, document.id, false, signal);
            } catch (e) {
              signal.throwIfAborted();
              if (e instanceof ApiError && [401, 403, 404].includes(e.status)) throw e;
              return undefined;
            }
          },
        };
      });
      signal.throwIfAborted();
      const reviewed = await reviewDocuments(inputs, { ...documentReviewContext(source), ...formValues }, signal);
      if (!signal.aborted) setResult(reviewed);
    }
    void read().catch(e => {
      if (!signal.aborted && e instanceof ApiError && [401,403,404].includes(e.status)) { onAccessLost?.(); return; }
      if (!signal.aborted) setError(e instanceof ApiError ? e.message : "Не удалось завершить проверку документов.");
    });
    return () => controller.abort();
  }, [source, audience, stale, analyses, pending, formValues]);

  if (stale) return <p>Заявка изменилась. Нажмите «Проверить документы», чтобы сверить актуальные вложения.</p>;
  if (error || analyses?.error) return <div role="status"><p>{error || analyses?.error}</p><button className="btn btn-secondary btn-sm" type="button" onClick={() => { setError(""); setResult(undefined); setAttempt(n => n + 1); }}>Повторить проверку</button></div>;
  if (pending && analyses) return <div role="status"><p>Проверка продолжается. Сравнение появится после обработки вложений.</p>
    <ul>{source.documents.map(doc => {
      const report = analyses.reports.get(doc.id);
      return <li key={doc.id}>{doc.file_name} · {analysisLabels[report?.state ?? "not_analyzed"]}
        {report?.checks.filter(c => c.status !== "passed").map(c => <p key={c.code}>{c.message} {c.source}</p>)}
      </li>;
    })}</ul></div>;
  if (!result || !analyses) return <p role="status" aria-busy="true">Проверяю документы заявки…</p>;
  const canDraft = audience === "analyst" && !!onDraft && "application" in record && record.allowed_actions.includes("DECIDE");
  function locationLink(id: string, label: string) {
    if (!document.getElementById(id) && id.startsWith("help-target-document:")) id = "help-analysis-" + id.slice("help-target-document:".length);
    if (!document.getElementById(id)) return null;
    return <a className="helper-field-link" href={`#${encodeURIComponent(id)}`} onClick={event => {
      event.preventDefault();
      onNavigate?.();
      openFormStep(id);
    }}>{label}</a>;
  }
  return <div className="document-review-answer" aria-label="Результат проверки документов">
    <p><strong>{result.documents.length ? "Проверка вложений" : "В заявке пока нет прикреплённых файлов."}</strong></p>
    {result.documents.map(doc => <details key={doc.id}>
      <summary>{doc.name} · {doc.analysisState ? analysisLabels[doc.analysisState] : fileStatus[doc.status]}</summary>
      {doc.details.length > 0 && <ul>{doc.details.map((line, index) => <li key={index}>{line}</li>)}</ul>}
      {locationLink(`help-target-document:${doc.id}`, "К файлу в заявке")}
    </details>)}
    {(Object.keys(findingTitles) as (keyof typeof findingTitles)[]).map(kind => {
      const findings = result.findings.filter(item => item.kind === kind);
      return findings.length ? <div key={kind}><strong>{findingTitles[kind]}</strong><ul>{findings.map((item, index) => <li key={index}>{item.message}{item.requirementId && <> {locationLink(`help-target-requirement:${item.requirementId}`, "К требованию")}</>}</li>)}</ul></div> : null;
    })}

    {audience === "analyst" && result.suggestedRequest && <div>
      <strong>Черновик запроса клиенту</strong>
      <p style={{ whiteSpace: "pre-line" }}>{result.suggestedRequest}</p>
      {canDraft && <button type="button" className="btn btn-secondary btn-sm" disabled={transferring} onClick={async () => {
        const signal = scopeRequest.current?.signal;
        const epoch = getSessionEpoch();
        if (!signal || signal.aborted) return;
        setTransferring(true);
        try {
          const fresh = await call(bankApi.GET("/backoffice/applications/{application_id}", { params: { path: { application_id: source.id } }, signal }));
          if (fresh.version !== version || !fresh.allowed_actions.includes("DECIDE") || fresh.documents.length !== source.documents.length ||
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
          onDraft?.({ applicationId: source.id, version, message: result.suggestedRequest, requirementIds: result.requirementIds, documentTypes: result.documentTypes });
          setTransferred(true);
        } catch (e) {
          if (signal.aborted) return;
          if (e instanceof ApiError && [401,403,404].includes(e.status)) onAccessLost?.();
          else setError(errorMessage(e));
        }
        finally { setTransferring(false); }
      }}>Перенести в форму запроса</button>}
      {transferred && <p role="status">Черновик перенесён. Проверьте текст и состав запроса перед отправкой.</p>}
    </div>}
  </div>;
}
