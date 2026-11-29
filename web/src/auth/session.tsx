import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { authApi, getSessionEpoch, onSessionExpired, refreshAccessToken, refreshFailure, setAccessToken } from "../api/http";
import { ApiError, call } from "../api/problem";
import type { AccessToken, CurrentUser } from "../api/types";
import { clientHandoffEntry, clientHandoffTarget, invalidClientLink } from "./clientHandoff";

import { storagePrefix } from "../lib/runtime";

type Session = {
  user: CurrentUser | null;
  loading: boolean;
  restoreError: string | null;
  clientAccessTarget: string | null;
  retryRestore: () => void;
  login: (email: string, password: string) => Promise<CurrentUser>;
  loginDemo: (email: string) => Promise<CurrentUser>;
  logout: () => Promise<boolean>;
};

const SessionContext = createContext<Session | null>(null);

function forgetLocalData() {
  for (const kind of ["localStorage", "sessionStorage"] as const) {
    try {
      const storage = window[kind];
      for (const key of Object.keys(storage)) {
        if (key.startsWith(storagePrefix) || key.startsWith("smart-credit-assistance-refs-v1:")) storage.removeItem(key);
      }
    } catch { /* storage may be disabled */ }
  }
}

const logoutSignal = "smart-credit-logout";
const sessionChangedSignal = "smart-credit-session-changed";
const restoreMessage = "Не удалось проверить сессию. Проверьте подключение и повторите попытку.";
const ownerKey = storagePrefix + "session-owner";
function bindLocalData(user: CurrentUser) {
  const owner = JSON.stringify([user.id, user.organization?.id]);
  try {
    if (sessionStorage.getItem(ownerKey) !== owner) forgetLocalData();
    sessionStorage.setItem(ownerKey, owner);
  } catch { forgetLocalData(); }
}

function validateUser(user: CurrentUser): CurrentUser {
  if (!user || typeof user.id !== "string" || typeof user.email !== "string" || typeof user.full_name !== "string" ||
      !["CLIENT", "ANALYST", "ADMIN", "AGENT"].includes(user.role) || typeof user.can_submit !== "boolean") {
    throw new Error("Некорректный ответ сервера о пользователе");
  }
  return user;
}

export function SessionProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<CurrentUser | null>(null);
  const [loading, setLoading] = useState(true);

  const [restoreError, setRestoreError] = useState<string | null>(null);
  const [clientAccessTarget, setClientAccessTarget] = useState<string | null>(null);
  const handoff = useRef(clientHandoffEntry(window.location.pathname, window.location.hash));
  const handoffRequest = useRef<Promise<{ access_token: string; redirect_path: string }> | null>(null);
  const [attempt, setAttempt] = useState(0);
  const channel = useRef<BroadcastChannel | null>(null);
  const retryRestore = useCallback(() => {
    setLoading(true);
    setRestoreError(null);
    handoffRequest.current = null;
    setAttempt(n => n + 1);
  }, []);

  const clearSession = useCallback(() => {
    setAccessToken(null);
    forgetLocalData();
    setUser(null);
    setRestoreError(null);
    setLoading(false);
  }, []);

  useEffect(() => {
    const unsubscribe = onSessionExpired(clearSession);
    const sessionChanged = () => {
      // Refresh cookies are shared by tabs. Discard the old actor before restoring.
      setAccessToken(null);
      forgetLocalData();
      handoff.current = null;
      handoffRequest.current = null;
      setClientAccessTarget(null);
      setUser(null);
      retryRestore();
    };
    const onStorage = (event: StorageEvent) => {
      if (event.key === logoutSignal && event.newValue) clearSession();
      if (event.key === sessionChangedSignal && event.newValue) sessionChanged();
    };
    window.addEventListener("storage", onStorage);
    try {
      channel.current = new BroadcastChannel(logoutSignal);
      channel.current.onmessage = event => {
        if (event.data === "logout") clearSession();
        if (event.data === "changed") sessionChanged();
      };
    } catch { /* Storage events also work in browsers without BroadcastChannel. */ }
    return () => {
      unsubscribe();
      window.removeEventListener("storage", onStorage);
      channel.current?.close();
      channel.current = null;
    };
  }, [clearSession, retryRestore]);

  useEffect(() => {
    let active = true;
    let epoch = getSessionEpoch();
    const current = () => active && epoch === getSessionEpoch();
    const entry = handoff.current;
    async function restore() {
      try {
        if (entry) {
          if (!entry.token) throw new ApiError(400, invalidClientLink);
          // React StrictMode repeats effect setup. Share the exchange rather than
          // minting a second refresh cookie from a cancelled first restoration.
          if (!handoffRequest.current) {
            setAccessToken(null);
            handoffRequest.current = call(authApi.POST("/auth/client-handoff", { body: { token: entry.token } }));
          }
          epoch = getSessionEpoch();
          const response = await handoffRequest.current;
          if (!current()) return;
          const target = clientHandoffTarget(response.redirect_path);
          if (!target || typeof response.access_token !== "string" || !response.access_token) {
            throw new ApiError(502, "Не удалось открыть кабинет клиента. Повторите попытку.");
          }
          setAccessToken(response.access_token);
          epoch = getSessionEpoch();
          const me = validateUser(await call(authApi.GET("/auth/me")));
          if (!current()) return;
          if (me.role !== "CLIENT" || !me.can_submit || !me.organization?.id) throw new ApiError(403, invalidClientLink);
          bindLocalData(me);
          handoff.current = null;
          handoffRequest.current = null;
          setRestoreError(null);
          setUser(me);
          setClientAccessTarget(target);
          if (channel.current) channel.current.postMessage("changed");
          else {
            try { localStorage.setItem(sessionChangedSignal, crypto.randomUUID()); } catch { /* storage unavailable */ }
          }
          return;
        }
        const refreshed = await refreshAccessToken();
        if (!current()) return;
        if (!refreshed) {
          if (refreshFailure() === "denied") clearSession();
          else setRestoreError(restoreMessage);
          return;
        }
        const me = validateUser(await call(authApi.GET("/auth/me")));
        if (current()) {
          bindLocalData(me);
          setUser(me);
        }
      } catch (error) {
        if (!current()) return;
        if (entry) {
          setAccessToken(null);
          epoch = getSessionEpoch();
          setUser(null);
          setRestoreError(error instanceof ApiError && [400, 401, 403, 404, 410].includes(error.status)
            ? invalidClientLink : "Не удалось открыть кабинет клиента. Проверьте подключение и повторите попытку.");
        } else if (error instanceof ApiError && [401, 403].includes(error.status)) clearSession();
        else setRestoreError(restoreMessage);
      } finally {
        if (current()) setLoading(false);
      }
    }
    void restore();
    return () => { active = false; };
  }, [attempt, clearSession]);

  const authenticate = useCallback(async (requestToken: () => Promise<AccessToken>) => {
    setAccessToken(null);
    const epoch = getSessionEpoch();
    const token = await requestToken();
    if (epoch !== getSessionEpoch()) throw new Error("Сессия изменилась");
    if (typeof token.access_token !== "string" || !token.access_token) throw new Error("Некорректный токен");
    setAccessToken(token.access_token);
    const loginEpoch = getSessionEpoch();
    try {
      const me = validateUser(await call(authApi.GET("/auth/me")));
      if (loginEpoch !== getSessionEpoch()) throw new Error("Сессия изменилась");
      bindLocalData(me);
      setRestoreError(null);
      setUser(me);
      return me;
    } catch (error) {
      if (loginEpoch === getSessionEpoch()) setAccessToken(null);
      throw error;
    }
  }, []);

  const login = useCallback((email: string, password: string) =>
    authenticate(() => call(authApi.POST("/auth/login", { body: { email, password } }))), [authenticate]);

  const loginDemo = useCallback((email: string) =>
    authenticate(() => call(authApi.POST("/auth/login", {
      baseUrl: "/api/local-demo",
      headers: { "X-Demo-Account": email },
      body: { email, password: "" },
    }))), [authenticate]);

  const logout = useCallback(async () => {
    const epoch = getSessionEpoch();
    try {
      await call(authApi.POST("/auth/logout"));
    } catch {
      return false;
    }
    if (epoch !== getSessionEpoch()) return false;
    clearSession();
    if (channel.current) channel.current.postMessage("logout");
    else {
      try { localStorage.setItem(logoutSignal, crypto.randomUUID()); } catch { /* storage unavailable */ }
    }
    return true;
  }, [clearSession]);

  const value = useMemo(() => ({ user, loading, restoreError, clientAccessTarget, retryRestore, login, loginDemo, logout }), [user, loading, restoreError, clientAccessTarget, retryRestore, login, loginDemo, logout]);
  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

export function useSession(): Session {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useSession outside SessionProvider");
  return session;
}

export function homeFor(user: CurrentUser): string {
  if (user.role === "AGENT") return "/agent/portfolio";
  if (user.role === "CLIENT") return "/cabinet";
  return "/bank";
}
