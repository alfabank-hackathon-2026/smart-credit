import { useCallback, useEffect, useState } from "react";
import { isMock } from "../api/http";
import { useSession } from "../auth/session";
import { usePolling } from "../lib/util";
import type { AssistanceCase } from "./model";

type Commands = Omit<typeof import("../mock/server")["assistanceCommands"], "sync" | "recordSubmission">;
type AsyncCommands = {
  [K in keyof Commands]: (...args: Parameters<Commands[K]>) => Promise<Awaited<ReturnType<Commands[K]>>>;
};

const updateEvent = "smart-credit:assistance-update";
const empty: AssistanceCase[] = [];

function command<K extends keyof Commands>(key: K): AsyncCommands[K] {
  return (async (...args: Parameters<Commands[K]>) => {
    if (!isMock) throw new Error("Синтетические сопровождения доступны только в деморежиме.");
    const { assistanceCommands: commands } = await import("../mock/server");
    const run = commands[key] as (...input: Parameters<Commands[K]>) => ReturnType<Commands[K]>;
    const value = await run(...args);
    if (!["list", "bank", "catalog"].includes(key)) window.dispatchEvent(new Event(updateEvent));
    return value;
  }) as AsyncCommands[K];
}

export const demoAssistance: AsyncCommands = {
  list: command("list"),
  request: command("request"),
  decide: command("decide"),
  cancel: command("cancel"),
  retry: command("retry"),
  updateNeed: command("updateNeed"),
  catalog: command("catalog"),
  recommend: command("recommend"),
  reviewRecommendation: command("reviewRecommendation"),
  savePackage: command("savePackage"),
  uploadPackageDocument: command("uploadPackageDocument"),
  removePackageDocument: command("removePackageDocument"),
  reviewPackage: command("reviewPackage"),
  bank: command("bank"),
};

export function useAssistanceCases() {
  const { user } = useSession();
  const userId = isMock && (user?.role === "CLIENT" || user?.role === "AGENT") ? user.id : undefined;
  const [snapshot, setSnapshot] = useState<{ userId: string; cases: AssistanceCase[]; error?: unknown }>();
  const refresh = useCallback(async () => {
    if (!userId) return;
    try {
      const cases = await demoAssistance.list();
      setSnapshot({ userId, cases });
    } catch (error) {
      setSnapshot({ userId, cases: empty, error });
    }
  }, [userId]);

  useEffect(() => {
    if (!userId) return;
    const reload = () => void refresh();
    reload();
    window.addEventListener(updateEvent, reload);
    return () => window.removeEventListener(updateEvent, reload);
  }, [refresh, userId]);
  usePolling(refresh, 1800, !!userId);

  const current = snapshot && snapshot.userId === userId ? snapshot : undefined;
  return { cases: current?.cases ?? empty, loading: !!userId && !current, error: current?.error, refresh };
}
