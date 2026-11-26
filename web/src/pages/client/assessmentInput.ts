import { useCallback, useEffect, useState } from "react";
import { assessmentApi } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { AssessmentInputEnvelope, AssessmentSubmission } from "../../api/types";
import { etag } from "../../lib/util";

const path = "/client/applications/{application_id}/assessment-input";

export function readAssessmentInput(id: string, signal?: AbortSignal) {
  return call(assessmentApi.GET(path, { params: { path: { application_id: id } }, signal }));
}

export function writeAssessmentInput(id: string, version: number, body: AssessmentSubmission) {
  return call(assessmentApi.PUT(path, { params: { path: { application_id: id }, header: { "If-Match": etag(version) } }, body }));
}

export function useAssessmentInput(id: string, enabled: boolean) {
  const [envelope, setEnvelope] = useState<AssessmentInputEnvelope | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);
  const retry = useCallback(() => setAttempt(count => count + 1), []);
  useEffect(() => {
    if (!enabled) return;
    const request = new AbortController();
    setError(null);
    readAssessmentInput(id, request.signal).then(next => {
      if (!request.signal.aborted) setEnvelope(next);
    }).catch(error => { if (!request.signal.aborted) setError(error); });
    return () => request.abort();
  }, [id, enabled, attempt]);
  return { envelope, setEnvelope, error, retry };
}

// PUT serializes Go structs, while GET reads PostgreSQL JSONB with a different object key order.
function canonicalFinancials(value: AssessmentSubmission["financials"]) {
  return JSON.stringify(value ?? null, (_key, node: unknown) => {
    if (!node || typeof node !== "object" || Array.isArray(node)) return node;
    return Object.fromEntries(Object.entries(node).sort(([a], [b]) => a.localeCompare(b)));
  });
}

export async function saveFinancialInput(id: string, previous: AssessmentSubmission["financials"], financials: AssessmentSubmission["financials"]) {
  const latest = await readAssessmentInput(id);
  if (canonicalFinancials(latest.assessment_input.financials) !== canonicalFinancials(previous)) {
    throw new ApiError(409, "Финансовые сведения изменились. Загрузите сохранённые данные и проверьте изменения.");
  }
  return writeAssessmentInput(id, latest.version, { ...latest.assessment_input, schema_version: 1, financials });
}
