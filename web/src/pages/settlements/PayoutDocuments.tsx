import { useCallback, useState } from "react";
import type { components } from "../../api/generated/partner-settlements";
import { partnerSettlementApi } from "../../api/http";
import { call } from "../../api/problem";
import { ErrorNote, useAction } from "../../components/ui";
import { dateTime, money } from "../../lib/format";
import { useCursorPage } from "../../lib/useCursorPage";
import { partnerFile } from "../partner/api";

type Document = components["schemas"]["PayoutDocument"];
const key = (item: Document) => item.id;

export function PayoutDocuments({ bank, payoutId }: { bank: boolean; payoutId?: string }) {
  const [open, setOpen] = useState(false);
  return <details className="archive" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary>История заявок на выплату вознаграждения</summary>
    {open && <DocumentList bank={bank} payoutId={payoutId} />}
  </details>;
}

function DocumentList({ bank, payoutId }: { bank: boolean; payoutId?: string }) {
  const path = bank ? "/backoffice/partner-settlements/documents" : "/agent/wallet/documents";
  const read = useCallback((cursor: string | undefined, signal: AbortSignal) => call(partnerSettlementApi.GET(path, {
    params: { query: { payout_id: payoutId, cursor, limit: 20 } }, signal,
  })), [path, payoutId]);
  const list = useCursorPage(read, key);
  const action = useAction();
  async function download(doc: Document) {
    await action.run(async () => {
      const blob = await partnerFile(path + "/" + doc.id + "/content", false);
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = doc.number + ".pdf";
      link.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 10000);
      if (doc.status !== "READY") await list.load();
    });
  }
  return <div className="archive-items"><ErrorNote error={list.failure?.error} onRetry={() => void list.load()} /><ErrorNote error={action.error} />
    {list.loading && <p role="status">Загрузка истории…</p>}
    {list.page && !list.page.items.length && <p>Документов пока нет.</p>}
    {list.page?.items.map(doc => <article key={doc.id}>
      <h4>Заявка на выплату вознаграждения</h4>
      <p>{doc.number} · {dateTime(doc.created_at)} · {money(doc.snapshot.amount, true)}</p>
      <p>{({ FAILED: "Ошибка формирования", PENDING: "Формируется", READY: "Документ готов" })[doc.status]}. Документ фиксирует запрос на выплату.</p>
      <button className="btn btn-secondary" disabled={action.busy} onClick={() => void download(doc)}>{doc.status === "FAILED" ? "Повторить получение PDF" : "Скачать заявку (PDF)"}</button>
    </article>)}
    {list.page?.next_cursor && <button className="btn btn-secondary" onClick={() => void list.load(list.page?.next_cursor)}>Ещё документы</button>}
  </div>;
}
