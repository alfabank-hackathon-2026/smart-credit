import { useEffect, useEffectEvent, useState } from "react";
import type { DocumentMetadata } from "../api/types";
import { AttachmentRow } from "../components/AttachmentRow";
import "./documentRegister.css";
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
  const onRefresh = () => setAttempt(a => a + 1);
  if (!result) return null;
  const items = record.documents.filter(doc => result.reports.get(doc.id));
  if (result.error) return <div role="status"><p>{result.error}</p><button type="button" className="btn btn-quiet btn-sm" onClick={onRefresh}>Обновить результаты проверки</button></div>;
  if (!items.length && !result.unavailable.size) return null;
  const unavailable = record.documents.filter(doc => result.unavailable.has(doc.id));
  const onlyDemoFiles = unavailable.length > 0 && unavailable.every(doc => doc.is_mock && !doc.content_type && !doc.size_bytes);
  return <section className="panel document-register" aria-label="Проверка документов">
    <header><h2>Проверка документов</h2>{!!items.length && <span>Файлов: {items.length}</span>}</header>
    {!!result.unavailable.size && <p role="status">{onlyDemoFiles
      ? "В деле указаны демонстрационные вложения. Их содержимое недоступно для проверки."
      : `Не удалось открыть вложения для проверки (${result.unavailable.size}).`} <button type="button" className="btn btn-quiet btn-sm" onClick={onRefresh}>Обновить результаты проверки</button></p>}
    {!!items.length && <div className="document-register-scroll" role="region" aria-label="Результаты по файлам" tabIndex={0}>
      <table aria-label="Реестр проверки документов">
        <thead><tr><th scope="col">Документ</th><th scope="col">Чтение</th><th scope="col">Что проверить</th></tr></thead>
        {items.map(doc => <DocumentResult key={doc.id} doc={doc} report={result.reports.get(doc.id)!} applicationId={record.id} audience={audience} />)}
      </table>
    </div>}
  </section>;
}

function DocumentResult({ doc, report, applicationId, audience }: {
  doc: DocumentMetadata; report: SavedAnalysis; applicationId: string; audience: "client" | "analyst";
}) {
  const [open, setOpen] = useState(false);
  const detailsId = "document-result-" + doc.id;
  const findings = report.checks.filter(check => check.status !== "passed");
  const issue = findings.find(check => check.status === "issue");
  const scan = findings.find(check => check.code === "ocr" || check.code === "qwen_vision");
  const completed = completedReadLabel(report);
  const finished = ["ready", "partial", "needs_review"].includes(report.state) && !report.error_code;
  const reading = finished && scan ? "Скан распознан" : completed ? "Текст прочитан" : analysisLabels[report.state];
  let action = "Подробнее";
  if (report.state === "failed") action = "Причина сбоя";
  else if (issue) action = "Расхождение · " + issue.label;
  else if (scan) action = "Цифры на скане";
  else if (findings[0]) action = findings[0].code === "qwen_fields" ? "Реквизиты" : findings[0].label;
  else if (report.fields.length || report.checks.length) action = "Результаты";

  const compact = compactModelReport(report);
  const fields = compact ? report.fields.filter(field => fieldExcerpt(report, field)) : report.fields;
  const passed = report.checks.filter(check => check.status === "passed");
  const citation = (source?: string, fieldKey?: string) => compact && <ReviewSourceLinks applicationId={applicationId} audience={audience} documents={[doc]} fieldKey={fieldKey} sources={reviewSources(doc.id, source)} />;
  return <tbody>
    <tr className="document-register-row" id={"help-analysis-" + doc.id}>
      <th scope="row"><AttachmentRow name={doc.file_name} /></th>
      <td className="register-reading"><span role="status">{reading}</span></td>
      <td><button className="register-toggle" type="button" aria-expanded={open} aria-controls={detailsId}
        aria-label={action + " · " + doc.file_name} onClick={() => setOpen(value => !value)}>
        {(!!findings.length || report.state === "failed") && <i aria-hidden="true" className={issue || report.state === "failed" ? "register-issue" : undefined} />}
        {action}<span aria-hidden="true" className="register-chevron" />
      </button></td>
    </tr>
    <tr id={detailsId} className="document-register-detail" hidden={!open}><td colSpan={3}>
      {open && <>
        <DownloadDocument document={doc} applicationId={applicationId} audience={audience === "analyst" ? "bank" : "client"} />
        {completed && <p>{completed}</p>}
        {report.state === "not_analyzed" && <p>Доступна проверка в помощнике</p>}
        {report.state === "failed" && <p>{failureReason(report.error_code)}</p>}
        {findings.map(c => <div key={c.code}><p>{checkLabels[c.status]} · {c.message} {c.source}</p>{citation(c.source, c.code.replace(/^model_conflict_/u, ""))}</div>)}
        {!!(fields.length || passed.length) && <details><summary>Поля и выполненные проверки</summary>
          <ul>{fields.map(f => <li key={f.key}>{f.label} · {displayField(report, f)} ({f.source}){citation(f.source, f.key)}</li>)}
            {passed.map(c => <li key={c.code}>{c.message} {c.source}</li>)}</ul>
        </details>}
      </>}
    </td></tr>
  </tbody>;
}
