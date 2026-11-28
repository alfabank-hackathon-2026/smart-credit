import createClient from "openapi-fetch";
import { createSessionTokens } from "./sessionTokens";
import { ApiError } from "./problem";
import type { paths as AuthPaths } from "./generated/auth";
import type { paths as ClientPaths } from "./generated/client";
import type { paths as ClientAssistancePaths } from "./generated/client-assistance";
import type { paths as BankPaths } from "./generated/bank";
import type { paths as AssessmentPaths } from "./generated/assessment";
import type { paths as AgentAssignmentPaths } from "./generated/agent";
import type { paths as BankCreditPaths } from "./generated/bank-credit";
import type { paths as ClientCreditPaths } from "./generated/client-credit";
import type { paths as WorkflowPaths } from "./generated/assistance-workflow";
import type { paths as PartnerSettlementPaths } from "./generated/partner-settlements";
import type { paths as PartnerOriginationPaths } from "./generated/agent-origination";
import type { AccessToken } from "./types";

import { activeScenario } from "../demo/scenarios";

const MOCK = !!activeScenario || import.meta.env.VITE_API_MOCK === "true";

let mockFetch: Promise<(request: Request) => Promise<Response>> | null = null;

function transport(request: Request): Promise<Response> {
  if (MOCK) {
    mockFetch ??= import("../mock/server").then((m) => m.mockFetch);
    return mockFetch.then((handle) => handle(request));
  }
  return fetch(request);
}

const tokens = createSessionTokens(async (signal) => {
  const response = await transport(new Request("/api/auth/refresh", { method: "POST", credentials: "same-origin", signal }));
  if (response.status === 401 || response.status === 403) return null;
  if (!response.ok) throw new ApiError(response.status, "Не удалось обновить сессию.");
  const body = (await response.json()) as Partial<AccessToken> | null;
  if (!body || typeof body.access_token !== "string" || !body.access_token) throw new ApiError(502, "Некорректный токен.");
  return body.access_token;
});
export const getSessionEpoch = tokens.epoch;
export const setAccessToken = tokens.replace;
export const refreshAccessToken = tokens.refresh;
export const refreshFailure = tokens.failure;
let onSessionLost: (() => void) | null = null;

export function onSessionExpired(handler: () => void) {
  onSessionLost = handler;
  return () => { if (onSessionLost === handler) onSessionLost = null; };
}

function withToken(request: Request): Request {
  const next = new Request(request, { credentials: "same-origin" });
  const token = tokens.token();
  if (token) next.headers.set("Authorization", `Bearer ${token}`);
  return next;
}

export async function authFetch(request: Request): Promise<Response> {
  const epoch = getSessionEpoch();
  const retry = request.clone();
  const response = await transport(withToken(request));
  if (epoch !== getSessionEpoch()) throw new DOMException("Сессия изменилась", "AbortError");
  if (response.status !== 401 || new URL(request.url).pathname.startsWith("/api/auth/")) {
    return response;
  }
  if (epoch !== getSessionEpoch() || request.signal.aborted) return response;
  const refreshed = await refreshAccessToken();
  if (epoch !== getSessionEpoch() || request.signal.aborted) return response;
  if (!refreshed) {
    if (tokens.failure() === "transient") throw new ApiError(503, "Не удалось обновить сессию. Проверьте подключение и повторите.");
    setAccessToken(null);
    onSessionLost?.();
    return response;
  }
  const result = await transport(withToken(retry));
  if (epoch !== getSessionEpoch()) throw new DOMException("Сессия изменилась", "AbortError");
  return result;
}

const options = { baseUrl: "/api", fetch: authFetch };

export const authApi = createClient<AuthPaths>(options);
export const workflowApi = createClient<WorkflowPaths>(options);
export const creditApi = createClient<ClientCreditPaths & BankCreditPaths>(options);
export const clientApi = createClient<ClientPaths>(options);
export const clientAssistanceApi = createClient<ClientAssistancePaths>(options);
export const bankApi = createClient<BankPaths>(options);
export const assessmentApi = createClient<AssessmentPaths>(options);
export const agentAssignmentApi = createClient<AgentAssignmentPaths>(options);
export const partnerSettlementApi = createClient<PartnerSettlementPaths>(options);
export const partnerOriginationApi = createClient<PartnerOriginationPaths>(options);

export const isMock = MOCK;
