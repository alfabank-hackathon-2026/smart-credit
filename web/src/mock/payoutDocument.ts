import type { components } from "../api/generated/partner-settlements";
import { money } from "../lib/format";

export type PayoutDocument = components["schemas"]["PayoutDocument"];

// Embed a single rendered page so the synthetic PDF preserves Cyrillic without a remote font.
export function renderPayoutDocument(doc: PayoutDocument) {
  const { snapshot: s } = doc;
  const lines = [doc.number, s.bank_name, s.requested_at, s.recipient_legal_name, s.recipient_partner_id,
    "Сумма заявки — " + money(s.amount, true), s.basis, s.requisites_note,
    ...s.statements.flatMap(row => ["Реестр " + row.id + " за " + row.period,
      "Записей: " + row.entry_count + ". Начислено " + money(row.entry_net, true),
      "Входящий перенос " + money(row.opening_carry, true) + ". Итого " + money(row.total, true)]),
    "Учебный документ. Получение денег не подтверждает."];
  return renderPage("Заявка на выплату вознаграждения", lines);
}

export function renderPage(title: string, lines: string[]) {
  const canvas = document.createElement("canvas");
  canvas.width = 1240;
  canvas.height = 1754;
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("Не удалось сформировать страницу документа.");
  ctx.fillStyle = "white";
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.fillStyle = "#182130";
  ctx.font = "bold 38px sans-serif";
  ctx.fillText(title, 72, 125);
  ctx.font = "24px sans-serif";
  lines.forEach((line, i) => ctx.fillText(line, 72, 205 + i * 58, 1096));
  const jpeg = atob(canvas.toDataURL("image/jpeg", 0.86).split(",")[1]);
  const draw = "q 595 0 0 842 0 0 cm /PageImage Do Q";
  const objects = ["<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /XObject << /PageImage 4 0 R >> >> /Contents 5 0 R >>",
    `<< /Type /XObject /Subtype /Image /Width 1240 /Height 1754 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length ${jpeg.length} >>\nstream\n${jpeg}\nendstream`,
    `<< /Length ${draw.length} >>\nstream\n${draw}\nendstream`];
  let pdf = "%PDF-1.4\n";
  const offsets = [0];
  for (const [index, object] of objects.entries()) {
    offsets.push(pdf.length);
    pdf += `${index + 1} 0 obj\n${object}\nendobj\n`;
  }
  const start = pdf.length;
  pdf += `xref\n0 ${offsets.length}\n0000000000 65535 f \n`;
  for (const offset of offsets.slice(1)) pdf += String(offset).padStart(10, "0") + " 00000 n \n";
  pdf += `trailer\n<< /Size ${offsets.length} /Root 1 0 R >>\nstartxref\n${start}\n%%EOF\n`;
  return btoa(pdf);
}
