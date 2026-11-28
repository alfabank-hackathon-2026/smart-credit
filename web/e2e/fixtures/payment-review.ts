import { expect, type Page } from "@playwright/test";

const entries = [
  { number: "101", party: "ООО «Демо Север»", suffix: "0012", hash: "a", name: "01-control.txt" },
  { number: "118", party: "ООО «Демо Восток»", suffix: "0019", hash: "b", name: "10-changed-payment.txt" },
];

export const paymentDocuments = entries.map((entry, i) => ({
  id: `00000000-0000-4000-8000-00000000003${i}`, file_name: entry.name, sha256: entry.hash.repeat(64),
  document_type: "BANK_STATEMENT" as const, content_type: "text/plain", uploaded_at: `2026-11-28T10:00:0${i}Z`, is_mock: false,
}));

export const agreeingPaymentDocument = {
  ...paymentDocuments[0], id: "00000000-0000-4000-8000-000000000032",
  file_name: "11-agreeing-copy.txt", uploaded_at: "2026-11-28T10:00:02Z",
};

export async function servePayments(page: Page, base: string, inn: string, token: string, replySent?: () => boolean) {
  const contentReads: string[] = [];
  const documents = replySent ? [...paymentDocuments, agreeingPaymentDocument] : paymentDocuments;
  for (const [index, doc] of documents.entries()) {
    const isResponse = doc.id === agreeingPaymentDocument.id;
    const entry = isResponse ? entries[0] : entries[index];
    const row = { number: entry.number, amount: "250000.00", date: "2025-11-10", direction: "credit", line: 15, end_line: 24,
      fingerprint: entry.hash.repeat(64), counterparty: entry.party, account_suffix: entry.suffix, purpose: "Оплата по синтетическому заказу " + entry.number };
    const fields = { account: "40702810000000000001", currency: "RUB", inn, period_from: "2025-11-01", period_to: "2026-10-31",
      opening: "100000.00", credits: "250000.00", debits: "0.00", closing: "350000.00" };
    const original = ["1CClientBankExchange", "ВерсияФормата=1.03", "Кодировка=UTF-8", "Отправитель=Smart Credit Demo", "СекцияРасчСчет",
      "ДатаНачала=01.11.2025", "ДатаКонца=31.10.2026", "РасчСчет=" + fields.account, "НачальныйОстаток=" + fields.opening,
      "ВсегоПоступило=" + fields.credits, "ВсегоСписано=" + fields.debits, "КонечныйОстаток=" + fields.closing, "КонецРасчСчет",
      "СекцияДокумент=Платежное поручение", "Номер=" + row.number, "Дата=10.11.2025", "ДатаПоступило=10.11.2025", "Сумма=" + row.amount,
      "Плательщик=" + row.counterparty, "ПлательщикСчет=4070281000000000" + row.account_suffix,
      "Получатель=Демо", "ПолучательСчет=" + fields.account, "ПолучательИНН=" + inn, "НазначениеПлатежа=" + row.purpose, "КонецДокумента", "КонецФайла"].join("\r\n");
    await page.route(url => url.pathname === `${base}/${doc.id}/analysis`, route => {
      expect(route.request().headers().authorization).toBe("Bearer " + token);
      return route.fulfill({ json: {
        document_id: doc.id, sha256: doc.sha256, profile_version: "statement-checks-v2", state: "ready", revision: 1, format: "1CClientBankExchange-1.03-UTF8",
        fields: Object.entries(fields).map(([key, value], i) => ({ key, label: key, value, source: "Строка " + (i + 1) })),
        checks: ["owner", "period", "balance", "totals"].map(code => ({ code, status: "passed", label: code, message: "Проверено" })),
        reply_to_document_ids: isResponse && replySent?.() ? paymentDocuments.map(d => d.id) : undefined,
        payment_evidence: { complete: true, count: 1, digest: row.fingerprint, rows: [row] },
      } });
    });
    await page.route(url => url.pathname === `${base}/${doc.id}/content`, route => {
      expect(route.request().headers().authorization).toBe("Bearer " + token);
      contentReads.push(doc.id);
      return route.fulfill({ body: original, contentType: "text/plain; charset=utf-8" });
    });
  }
  return contentReads;
}
