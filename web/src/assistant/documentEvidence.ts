import type { SavedAnalysis } from "./savedAnalysis";

type ModelReport = Pick<SavedAnalysis, "checks" | "fields" | "extracted_text">;
type Field = SavedAnalysis["fields"][number];

export function compactModelReport(report?: ModelReport | null) {
  return !!report && !report.extracted_text && report.checks.some(check => check.code === "qwen_fields");
}

export function fieldExcerpt(report: ModelReport, field: Field) {
  const number = Number(/^Строка (\d+)$/u.exec(field.source)?.[1]);
  if (!Number.isSafeInteger(number) || number < 1 || !field.value?.trim() || !field.raw?.includes(field.value) ||
      !report.checks.some(check => check.code === "qwen_fields" && check.status === "passed") ||
      /[\r\n]/u.test(field.raw) || report.checks.some(check => check.code === "model_conflict_" + field.key)) return;
  return { number, text: field.raw };
}

export function reviewSources(documentId: string, ...locations: (string | undefined)[]) {
  const numbers = new Set<number>();
  for (const location of locations) {
    for (const match of (location ?? "").matchAll(/строка\s+(\d+)/giu)) {
      const line = Number(match[1]);
      if (Number.isSafeInteger(line) && line > 0) numbers.add(line);
    }
  }
  return [...numbers].map(line => ({ documentId, line }));
}

// The window is small even when the cited line is near the end of a large report.
export function sourceWindow(text: string, first: number, last: number, paymentEnd?: number) {
  const start = Math.max(1, first - 2);
  const end = Math.max(last + 2, Math.min(paymentEnd ?? first, first + 40));
  const rows: { number: number; text: string }[] = [];
  const breaks = /\r\n?|\n/gu;
  let offset = 0;
  for (let number = 1; number <= end; number++) {
    const lineBreak = breaks.exec(text);
    if (number >= start) rows.push({ number, text: text.slice(offset, lineBreak?.index ?? text.length) });
    if (!lineBreak) break;
    offset = breaks.lastIndex;
  }
  return (rows.at(-1)?.number ?? 0) >= last ? rows : [];
}
