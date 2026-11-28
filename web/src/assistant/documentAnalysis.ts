import { bankApi, clientApi } from "../api/http";
import { ApiError, call } from "../api/problem";
import { analysisLabels, type SavedAnalysis } from "./savedAnalysis";
import type { ReviewDocument } from "./documentReview";

export const analysisAccessLost = "document-analysis-access-lost";

function legacyRoute(error: unknown) {
  // Older gateways return a bare 404 for unknown routes; business errors carry a code.
  if (typeof error === "string") return /^\s*(?:404(?: page)? not found|not found)?\s*$/iu.test(error) ||
    /<title>404 Not Found<\/title>/iu.test(error);
  if (typeof error === "object" && error && Object.keys(error).length === 1 && "message" in error) return error.message === "Not Found";
  return error == null || (typeof error === "object" && !Array.isArray(error) && !Object.keys(error).length);
}

export async function readAnalysis(audience: "client" | "analyst", applicationId: string, doc: Pick<ReviewDocument, "id" | "sha256">, signal?: AbortSignal): Promise<SavedAnalysis | null> {
  const params = { path: { application_id: applicationId, document_id: doc.id } };
  const request = audience === "client"
    ? clientApi.GET("/client/applications/{application_id}/documents/{document_id}/analysis", { params, signal })
    : bankApi.GET("/backoffice/applications/{application_id}/documents/{document_id}/analysis", { params, signal });
  const report = await request.then(response => {
    if (response.response.status === 404) {
      const error = response.error;
      if (legacyRoute(error) || (typeof error === "object" && error?.code === "DOCUMENT_ANALYSIS_DISABLED")) return null;
    }
    return call(Promise.resolve(response));
  }).catch(error => {
    if (!signal?.aborted && error instanceof ApiError && [401, 403, 404].includes(error.status)) {
      window.dispatchEvent(new CustomEvent(analysisAccessLost, { detail: { audience, applicationId, documentId: doc.id, message: error.message } }));
    }
    throw error;
  });
  if (report && (report.document_id !== doc.id || (doc.sha256 && report.sha256 !== doc.sha256) ||
      !Object.hasOwn(analysisLabels, report.state) || !Array.isArray(report.fields) || !Array.isArray(report.checks))) {
    throw new ApiError(409, "Результат проверки не соответствует вложению. Обновите заявку.");
  }
  return report;
}
