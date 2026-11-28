import { bankApi, clientApi } from "./http";
import { call } from "./problem";

export function readApplicationDocument(audience: "bank" | "client", applicationId: string, documentId: string, download = false, signal?: AbortSignal): Promise<Blob> {
  const params = { path: { application_id: applicationId, document_id: documentId }, query: { download } };
  return call(audience === "bank"
    ? bankApi.GET("/backoffice/applications/{application_id}/documents/{document_id}/content", { params, parseAs: "blob", signal })
    : clientApi.GET("/client/applications/{application_id}/documents/{document_id}/content", { params, parseAs: "blob", signal }));
}
