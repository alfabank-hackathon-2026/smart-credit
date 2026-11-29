import { ApiError } from "../api/problem";
import { isUuid } from "../lib/util";

export type CommandHistory = Record<string, { fingerprint: string; result: unknown; version: number }>;

export function command(history: CommandHistory, request: Request, actor: string, body: unknown, execute: () => { result: unknown; version: number }) {
  const key = request.headers.get("Idempotency-Key");
  if (!key || !isUuid(key)) throw new ApiError(400, "Требуется ключ запроса.");
  const id = actor + ":" + key;
  const fingerprint = JSON.stringify([new URL(request.url).pathname, request.headers.get("If-Match"), body]);
  const saved = history[id];
  if (saved && saved.fingerprint !== fingerprint) throw new ApiError(409, "Данные повторного запроса изменились.");
  return saved ?? (history[id] = { ...structuredClone(execute()), fingerprint });
}

export function checkCommandVersion(request: Request, version: number) {
  if (request.headers.get("If-Match") !== '"' + version + '"') throw new ApiError(409, "Обновите версию перед повтором.");
}
