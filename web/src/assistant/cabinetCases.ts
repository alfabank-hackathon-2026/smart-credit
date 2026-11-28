import { bankApi, clientApi } from "../api/http";
import { ApiError, assertPage, call } from "../api/problem";
import type { CurrentUser } from "../api/types";
import { date, moneyShort } from "../lib/format";
import { bankStatusLabel, clientStatusLabel } from "../lib/labels";
import { isUuid } from "../lib/util";

export async function cabinetCases(role: CurrentUser["role"], signal: AbortSignal, cursor?: string) {
  const params = { query: { limit: 20, cursor } };
  if (role === "AGENT") throw new ApiError(403, "Выберите сопровождение в кабинете агента.");
  if (role === "CLIENT") {
    const page = assertPage(await call(clientApi.GET("/client/applications", { params, signal })));
    return { cursor: page.next_cursor, items: page.items.map(row => ({
      id: checkedId(row.id), label: [date(row.created_at), clientStatusLabel[row.status], row.amount && moneyShort(row.amount), row.id.slice(-8)].filter(Boolean).join(" · "),
    })) };
  }
  const page = assertPage(await call(bankApi.GET("/backoffice/applications", { params, signal })));
  return { cursor: page.next_cursor, items: page.items.map(row => ({
    id: checkedId(row.id), label: [row.company_name, date(row.created_at), bankStatusLabel[row.status], row.id.slice(-8)].filter(Boolean).join(" · "),
  })) };
}

function checkedId(id: string) {
  if (!isUuid(id)) throw new ApiError(502, "Не удалось прочитать список заявок. Попробуйте ещё раз.");
  return id;
}
