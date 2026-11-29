import { useEffect, useEffectEvent, useState } from "react";
import type { DocumentMetadata } from "../api/types";
import { DownloadDocument } from "../components/inputs";
import { errorMessage } from "../api/problem";
import { analysisAccessLost, fileUnavailable, readAnalysis, type DocumentAccessNotice } from "./documentAnalysis";
import { analysisLabels, checkLabels, completedReadLabel, displayField, failureReason, pendingAnalysis, type SavedAnalysis } from "./savedAnalysis";
import { compactModelReport, fieldExcerpt, reviewSources } from "./documentEvidence";
import { ReviewSourceLinks } from "./ReviewSourceLinks";

export type DocumentAnalyses = { reports: Map<string, SavedAnalysis | null>; unavailable: ReadonlySet<string>; error?: string };
type Scope = { id: string; version: number; documents: DocumentMetadata[] };

export function useDocumentAnalyses(record: Scope, audience: "client" | "analyst", attempt = 0, enabled = true) {
  const filesAtStart = useEffectEvent(() => record.documents);
  const applicationId = record.id;
  const key = JSON.stringify([audience, record.id, record.version, attempt, record.documents.map(d => [d.id, d.sha256])]);
  const [state, setState] = useState<{ key: string; value: DocumentAnalyses }>();
  useEffect(() => {
    if (!enabled) return;
    const files = filesAtStart();
    const controller = new AbortController();
    const reports = new Map<string, SavedAnalysis | null>();
    const unavailable = new Set<string>();
    const snapshot = () => ({ reports: new Map(reports), unavailable: new Set(unavailable) });
    let timeout: ReturnType<typeof setTimeout>;
    const started = Date.now();
    async function refresh() {
      const pending = files.filter(({ id }) => !unavailable.has(id) && (!reports.has(id) || pendingAnalysis(reports.get(id)?.state ?? "not_analyzed")));
      try {
        for (let start = 0; start < pending.length; start += 4) {
          await Promise.all(pending.slice(start, start + 4).map(async doc => {
            try {
              const report = await readAnalysis(audience, applicationId, doc, controller.signal);
              if (!unavailable.has(doc.id)) reports.set(doc.id, report);
            } catch (error) {
              if (!fileUnavailable(error)) throw error;
            }
          }));
        }
        if (!controller.signal.aborted) {
          setState({ key, value: snapshot() });
          if ([...reports.values()].some(r => r && pendingAnalysis(r.state))) {
            const delay = Date.now() - started < 90_000 ? 1500 : 15_000;
            timeout = setTimeout(refresh, delay);
          }
        }
      } catch (error) {
        if (!controller.signal.aborted) setState({ key, value: { error: errorMessage(error), reports: new Map(), unavailable: new Set() } });
      }
    }
    function forget(event: Event) {
      const detail = (event as CustomEvent<DocumentAccessNotice>).detail;
      if (detail.audience !== audience || detail.applicationId !== applicationId || !files.some(f => f.id === detail.documentId)) return;
      if (detail.fileOnly) {
        unavailable.add(detail.documentId);
        reports.delete(detail.documentId);
        if (!controller.signal.aborted && reports.size + unavailable.size === files.length) setState({ key, value: snapshot() });
        return;
      }
      controller.abort();
      clearTimeout(timeout);
      setState({ key, value: { reports: new Map(), unavailable: new Set(), error: detail.message } });
    }
    window.addEventListener(analysisAccessLost, forget);
    void refresh();
    return () => {
      window.removeEventListener(analysisAccessLost, forget);
      controller.abort();
      clearTimeout(timeout);
    };
  }, [key, enabled, audience, applicationId]);
  return state?.key === key ? state.value : undefined;
}

export function DocumentAnalysisCard({ record, audience }: { record: Scope; audience: "client" | "analyst" }) {
  const [attempt, setAttempt] = useState(0);
  const result = useDocumentAnalyses(record, audience, attempt);
  if (!result) return null;
  const items = record.documents.filter(doc => result.reports.get(doc.id));
  if (result.error) return <div role="status"><p>{result.error}</p><button type="button" className="btn btn-quiet btn-sm" onClick={() => setAttempt(a => a + 1)}>Обновить результаты проверки</button></div>;
  if (!items.length && !result.unavailable.size) return null;
  return <section className="panel" aria-label="Проверка документов"><h2>Проверка документов</h2>
    {!!result.unavailable.size && <p role="status">Недоступно вложений: {result.unavailable.size}. <button type="button" className="btn btn-quiet btn-sm" onClick={() => setAttempt(a => a + 1)}>Обновить результаты проверки</button></p>}
    {items.map(doc => {
      const report = result.reports.get(doc.id)!;
      const compact = compactModelReport(report);
      const fields = compact ? report.fields.filter(field => fieldExcerpt(report, field)) : report.fields;
      const citation = (source?: string, fieldKey?: string) => compact && <ReviewSourceLinks applicationId={record.id} audience={audience} documents={[doc]} fieldKey={fieldKey} sources={reviewSources(doc.id, source)} />;
      return <div key={doc.id} id={"help-analysis-" + doc.id}><p role="status"><DownloadDocument applicationId={record.id} document={doc} audience={audience === "analyst" ? "bank" : "client"} /> · {report.state === "not_analyzed" ? "Доступна проверка в помощнике" : completedReadLabel(report) ?? analysisLabels[report.state]}</p>
        {report.checks.filter(c => c.status !== "passed").map(c => <div key={c.code}><p>{checkLabels[c.status]} · {c.message} {c.source}</p>{citation(c.source, c.code.replace(/^model_conflict_/u, ""))}</div>)}
        {report.state === "failed" && <p>{failureReason(report.error_code)}</p>}
        {!!(fields.length || report.checks.some(c => c.status === "passed")) && <details><summary>Поля и выполненные проверки</summary>
          <ul>{fields.map(f => <li key={f.key}>{f.label} · {displayField(report, f)} ({f.source}){citation(f.source, f.key)}</li>)}
            {report.checks.filter(c => c.status === "passed").map(c => <li key={c.code}>{c.message} {c.source}</li>)}</ul>
        </details>}
      </div>;
    })}</section>;
}
