import { useEffect, useId, useRef, useState } from "react";
import { readAnalysis, readReviewOriginal } from "./documentAnalysis";
import { compactModelReport, fieldExcerpt, sourceWindow } from "./documentEvidence";
import { DocumentViewer } from "../components/DocumentViewer";
import type { ReviewDocument, ReviewSource } from "./documentReview";

interface Props {
  audience: "client" | "analyst";
  applicationId: string;
  documents: readonly ReviewDocument[];
  sources?: readonly ReviewSource[];
  fieldKey?: string;
  groupAdjacent?: boolean;
}

interface Citation extends ReviewSource { endLine: number }
interface Preview { source: Citation; name: string; extracted?: boolean; excerpts?: boolean; lines?: { number: number; text: string }[]; error?: string }

function lineLabel(source: Citation) {
  return source.endLine === source.line ? `строка ${source.line}` : `строки ${source.line}–${source.endLine}`;
}

export function ReviewSourceLinks({ audience, applicationId, documents, sources, groupAdjacent, fieldKey }: Props) {
  const id = useId();
  const active = useRef<AbortController | null>(null);
  const mark = useRef<HTMLElement>(null);
  const [preview, setPreview] = useState<Preview>();
  useEffect(() => {
    return () => active.current?.abort();
  }, [applicationId, audience]);
  useEffect(() => { if (preview?.lines) mark.current?.focus(); }, [preview]);
  if (!sources?.length) return null;

  const citations: Citation[] = [];
  for (const source of sources) {
    const previous = citations.at(-1);
    if (groupAdjacent && previous?.documentId === source.documentId && previous.endLine + 1 === source.line) {
      previous.endLine = source.line;
    } else {
      citations.push({ ...source, endLine: source.line });
    }
  }

  async function show(doc: ReviewDocument, source: Citation) {
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    const { signal } = controller;
    setPreview({ source, name: doc.file_name });
    try {
      // Normalized table and PDF lines are stable only in the extraction that produced the finding.
      const report = await readAnalysis(audience, applicationId, doc, signal);
      if (report && compactModelReport(report)) {
        const lines = report.fields.flatMap(field => {
          if (fieldKey && field.key !== fieldKey) return [];
          const excerpt = fieldExcerpt(report, field);
          return excerpt && excerpt.number >= source.line && excerpt.number <= source.endLine ? [excerpt] : [];
        }).filter((row, index, rows) => rows.findIndex(other => other.number === row.number && other.text === row.text) === index);
        if (!signal.aborted) setPreview({ name: doc.file_name, source, lines, excerpts: true });
        return;
      }
      let text = report?.extracted_text;
      if (!text) {
        if (!/\.(?:csv|txt)$/iu.test(doc.file_name)) throw new Error();
        const blob = await readReviewOriginal(audience, applicationId, doc.id, signal);
        if (blob.size > 5 * 1024 * 1024) throw new Error();
        const { extractDocumentText } = await import("./documentText");
        const original = await extractDocumentText(doc.file_name, blob, signal);
        text = original.pages[0]?.text;
      }
      if (!text) throw new Error();
      const payment = report?.payment_evidence?.rows.find(row => row.line === source.line);
      const lines = sourceWindow(text, source.line, source.endLine, payment?.end_line);
      if (!lines.length) throw new Error();
      if (!signal.aborted) setPreview({ name: doc.file_name, source, lines, extracted: !!report?.extracted_text });
    } catch {
      if (!signal.aborted) setPreview({ name: doc.file_name, source, error: "Не удалось открыть строку. Проверьте доступ к оригиналу и повторите попытку." });
    }
  }
  return <div className="review-sources">
    {citations.map(source => {
      const doc = documents.find(d => d.id === source.documentId);
      return doc && <a className="helper-field-link" key={doc.id + "/" + source.line} href={`#${id}`}
        onClick={e => { e.preventDefault(); void show(doc, source); }}>{doc.file_name} · {lineLabel(source)}</a>;
    })}
    {preview && <div id={id} className="review-source-preview" aria-live="polite">
      <strong>{preview.name} · {lineLabel(preview.source)}{preview.extracted ? " извлечённого текста" : ""}</strong>
      {preview.excerpts && <><p>{preview.lines?.length ? "Фрагменты исходного текста." : "Текст этих строк не сохранён. Сверьте реквизиты по оригиналу."}</p>
        <DocumentViewer name={preview.name} load={() => readReviewOriginal(audience, applicationId, preview.source.documentId, active.current?.signal)} /></>}
      {preview.lines?.length ? <ol start={preview.lines[0].number}>
        {preview.lines.map((row, index) => <li key={index} value={row.number}>{row.number >= preview.source.line && row.number <= preview.source.endLine
          ? <mark ref={row.number === preview.source.line ? mark : undefined} tabIndex={row.number === preview.source.line ? -1 : undefined}>{row.text || "Пустая строка"}</mark> : row.text}</li>)}
      </ol> : !preview.excerpts && <p>{preview.error || "Открываю источник…"}</p>}
    </div>}
  </div>;
}
