import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { authApi, getSessionEpoch, onSessionExpired, refreshAccessToken, refreshFailure, setAccessToken } from "../api/http";
import { ApiError, call } from "../api/problem";
import type { CurrentUser } from "../api/types";

type Session = {
  user: CurrentUser | null;
  loading: boolean;
  login: (email: string, password: string) => Promise<CurrentUser>;
  logout: () => Promise<boolean>;
};

const SessionContext = createContext<Session | null>(null);

function forgetLocalData() {
  for (const kind of ["localStorage", "sessionStorage"] as const) {
    try {
      const storage = window[kind];
      for (const key of Object.keys(storage)) {
        if (key.startsWith("smart-credit:") || key.startsWith("smart-credit-assistance-refs-v1:")) storage.removeItem(key);
      }
    } catch { /* storage may be disabled */ }
  }
}

const ownerKey = "smart-credit:session-owner";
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

  useEffect(() => {
    let active = true;
    const epoch = getSessionEpoch();
    const unsubscribe = onSessionExpired(() => { forgetLocalData(); setUser(null); });
    refreshAccessToken()
      .then(async (ok) => {
        const me = ok ? validateUser(await call(authApi.GET("/auth/me"))) : null;
        if (active && epoch === getSessionEpoch()) { if (me) bindLocalData(me); else if (refreshFailure() === "denied") forgetLocalData(); setUser(me); }
      })
      .catch(error => {
        if (active && epoch === getSessionEpoch()) {
          if (error instanceof ApiError && [401, 403].includes(error.status)) forgetLocalData();
          setUser(null);
        }
      })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; unsubscribe(); };
  }, []);

  const login = useCallback(async (email: string, password: string) => {
    setAccessToken(null);
    const epoch = getSessionEpoch();
    const token = await call(authApi.POST("/auth/login", { body: { email, password } }));
    if (epoch !== getSessionEpoch()) throw new Error("Сессия изменилась");
    if (typeof token.access_token !== "string" || !token.access_token) throw new Error("Некорректный токен");
    setAccessToken(token.access_token);
    const loginEpoch = getSessionEpoch();
    try {
      const me = validateUser(await call(authApi.GET("/auth/me")));
      if (loginEpoch !== getSessionEpoch()) throw new Error("Сессия изменилась");
      bindLocalData(me);
      setUser(me);
      return me;
    } catch (error) {
      if (loginEpoch === getSessionEpoch()) setAccessToken(null);
      throw error;
    }
  }, []);

  const logout = useCallback(async () => {
    const epoch = getSessionEpoch();
    try {
      await call(authApi.POST("/auth/logout"));
    } catch {
      return false;
    }
    if (epoch !== getSessionEpoch()) return false;
    setAccessToken(null);
    forgetLocalData();
    setUser(null);
    return true;
  }, []);

  const value = useMemo(() => ({ user, loading, login, logout }), [user, loading, login, logout]);
  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

export function useSession(): Session {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useSession outside SessionProvider");
  return session;
}

export function homeFor(user: CurrentUser): string {
  if (user.role === "AGENT") return "/agent";
  if (user.role === "CLIENT") return "/cabinet";
  return "/bank";
}
