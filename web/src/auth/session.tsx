import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { authApi, isMock, onSessionExpired, refreshAccessToken, setAccessToken } from "../api/http";
import { call } from "../api/problem";
import type { SessionUser } from "../api/types";

type Session = {
  user: SessionUser | null;
  loading: boolean;
  login: (email: string, password: string) => Promise<SessionUser>;
  logout: () => Promise<boolean>;
};

const SessionContext = createContext<Session | null>(null);

// Drafts and the accepted offer are kept in this browser; the next user of it must not see them.
function forgetLocalData() {
  try {
    for (const key of Object.keys(localStorage)) if (key.startsWith("smart-credit:")) localStorage.removeItem(key);
  } catch {
    // Storage can be unavailable (private window); then there is nothing to clear.
  }
}

export function SessionProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<SessionUser | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    onSessionExpired(() => setUser(null));
    // A page reload loses the in-memory access token; the refresh cookie restores it.
    refreshAccessToken()
      .then(async (ok) => (ok ? setUser(await call(authApi.GET("/auth/me"))) : setUser(null)))
      .catch(() => setUser(null))
      .finally(() => setLoading(false));
  }, []);

  const login = useCallback(async (email: string, password: string) => {
    const token = await call(authApi.POST("/auth/login", { body: { email, password } }));
    setAccessToken(token.access_token);
    const me = await call(authApi.GET("/auth/me"));
    setUser(me);
    return me;
  }, []);

  // Only a confirmed logout clears the session: if the refresh cookie was not revoked,
  // reloading the page would silently sign the user back in.
  const logout = useCallback(async () => {
    try {
      await call(authApi.POST("/auth/logout"));
    } catch {
      return false;
    }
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

export function homeFor(user: SessionUser): string {
  if (isMock && user.role === "AGENT") return "/agent";
  if (user.role === "CLIENT") return "/cabinet";
  return "/bank";
}
