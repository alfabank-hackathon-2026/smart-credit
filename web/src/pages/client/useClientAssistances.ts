import { useCallback } from "react";
import type { components } from "../../api/generated/client-assistance";
import { clientAssistanceApi } from "../../api/http";
import { call } from "../../api/problem";
import { useCursorPage } from "../../lib/useCursorPage";

const assistanceKey = (item: components["schemas"]["Assistance"]) => item.assistance_id;

export function useClientAssistances(applicationId?: string) {
  const fetchPage = useCallback((cursor: string | undefined, signal: AbortSignal) =>
    call(clientAssistanceApi.GET("/client/assistances", {
      params: { query: { application_id: applicationId, limit: applicationId ? 1 : 20, cursor } },
      signal,
    })), [applicationId]);
  return useCursorPage(fetchPage, assistanceKey);
}
