import type { components } from "./generated/partner-common";
import { partnerSettlementApi } from "./http";
import { ApiError, assertPage, call } from "./problem";
import { statementBalances } from "../lib/partnerSettlements";

export type Versioned<T> = { data: T; etag: string };
export async function versioned<T>(request: Promise<{ data?: T; error?: unknown; response: Response }>): Promise<Versioned<T>> {
  // Keep the shared error/session behaviour, including a lost network response.
  let response: Response | undefined;
  const data = await call(request.then(result => { response = result.response; return result; }));
  const etag = response?.headers.get("ETag");
  if (!etag || !/^"[1-9][0-9]*"$/.test(etag)) throw new ApiError(502, "Сервер не вернул версию реестра или перевода. Обновите данные.");
  return { data, etag };
}

export async function allEntries(
  read: (cursor?: string) => Promise<components["schemas"]["EntryPage"]>,
): Promise<components["schemas"]["WalletEntry"][]> {
  const entries: components["schemas"]["WalletEntry"][] = [];
  const cursors = new Set<string>();
  let cursor: string | undefined;
  do {
    const page = assertPage(await read(cursor));
    entries.push(...page.items);
    cursor = page.next_cursor;
    if (cursor && cursors.has(cursor)) throw new ApiError(502, "Не удалось загрузить полный состав реестра.");
    if (cursor) cursors.add(cursor);
  } while (cursor);
  return entries;
}

export async function readStatement(id: string, bank: boolean, signal: AbortSignal) {
  const read = () => versioned(partnerSettlementApi.GET(bank ? "/backoffice/partner-settlements/statements/{statement_id}" : "/agent/wallet/statements/{statement_id}", {
    params: { path: { statement_id: id } }, signal,
  }));
  const statement = await read();
  const entries = await allEntries(cursor => bank
    ? call(partnerSettlementApi.GET("/backoffice/partner-settlements/statements/{statement_id}/entries", { params: { path: { statement_id: id }, query: { limit: 100, cursor } }, signal }))
    : call(partnerSettlementApi.GET("/agent/wallet/entries", { params: { query: { statement_id: id, limit: 100, cursor } }, signal })));
  const latest = await read();
  if (latest.etag !== statement.etag || !statementBalances(latest.data, entries)) {
    throw new ApiError(409, "Состав реестра изменился. Обновите данные перед согласованием.");
  }
  return { ...latest, entries };
}
