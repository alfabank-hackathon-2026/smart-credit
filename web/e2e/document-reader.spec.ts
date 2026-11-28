import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { strToU8, zipSync } from "fflate";

function filledAcroForm() {
  const utf16 = (s: string) => `<FEFF${Buffer.from(s, "utf16le").swap16().toString("hex")}>`;
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R /AcroForm 4 0 R >>",
    "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 240 120] /Annots [5 0 R 6 0 R] /Resources << >> >>",
    "<< /Fields [5 0 R 6 0 R] >>",
    `<< /Type /Annot /Subtype /Widget /FT /Tx /T (tax) /TU ${utf16("ИНН")} /Rect [5 5 100 25] /V (7707083893) >>`,
    `<< /Type /Annot /Subtype /Widget /FT /Ch /T ${utf16("Срок кредита")} /Rect [5 45 100 65] /Opt [[(seven) ${utf16("7 месяцев")}]] /V (seven) >>`,
  ];
  let pdf = "%PDF-1.7\n";
  const offsets = [0];
  for (const [index, obj] of objects.entries()) {
    offsets.push(pdf.length);
    pdf += `${index + 1} 0 obj\n${obj}\nendobj\n`;
  }
  const xref = pdf.length;
  pdf += `xref\n0 ${offsets.length}\n0000000000 65535 f \n`;
  for (const offset of offsets.slice(1)) pdf += `${String(offset).padStart(10, "0")} 00000 n \n`;
  return Buffer.from(pdf + `trailer\n<< /Size ${offsets.length} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`);
}

test("reads uploaded PDF, DOCX and XLSX content in the browser without external document services", async ({ page }) => {
  const pdf = await readFile(new URL("../../demo/jury-documents/01_llc_approval/business_plan.pdf", import.meta.url));
  const word = zipSync({ "word/document.xml": strToU8('<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>ИНН: 7707083893</w:t></w:r></w:p></w:body></w:document>') });
  const sheet = zipSync({ "xl/worksheets/sheet1.xml": strToU8('<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c t="inlineStr"><is><t>ИНН</t></is></c><c><v>7707083893</v></c></row></sheetData></worksheet>') });
  await page.goto("/");
  const transfers: string[] = [];
  page.on("request", request => {
    if (request.method() !== "GET" || new URL(request.url()).hostname !== new URL(page.url()).hostname) transfers.push(request.url());
  });
  const output = await page.evaluate(async ([pdf, word, sheet, form]) => {
    const modulePath = "/src/assistant/documentReview.ts";
    const { reviewDocuments } = await import(modulePath) as typeof import("../src/assistant/documentReview");
    const blobs = [pdf, word, sheet, form].map(raw => new Blob([Uint8Array.from(atob(raw), c => c.charCodeAt(0))]));
    return reviewDocuments(["plan.pdf", "plan.docx", "plan.xlsx", "form.pdf"].map((name, index) => ({
      document: { id: name, file_name: name, document_type: "BUSINESS_PLAN" }, blob: blobs[index],
    })), { inn: "7800000000", termMonths: 7 });
  }, [pdf.toString("base64"), Buffer.from(word).toString("base64"), Buffer.from(sheet).toString("base64"), filledAcroForm().toString("base64")]);
  expect(output.documents.map(d => d.status)).toEqual(["parsed", "parsed", "parsed", "parsed"]);
  expect(output.documents[0].details.join(" ")).toMatch(/7707083893.*стр. 1/);
  expect(output.documents[3].details.join(" ")).toMatch(/Срок: 7 мес.*стр. 1, поля формы/);
  expect(output.findings.filter(f => /ИНН 7707083893.*7800000000/u.test(f.message))).toHaveLength(4);
  expect(output.findings.some(f => f.message.includes("12 мес.") && f.documentIds.includes("plan.pdf"))).toBeTruthy();
  expect(transfers).toEqual([]);
});

test("spreadsheet references preserve sheet names, blank rows and exact bank account digits", async ({ page }) => {
  const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
  const xlsx = zipSync({
    "xl/workbook.xml": strToU8(`<workbook xmlns:r="${rel}"><sheets><sheet name="Обороты" sheetId="1" r:id="rId9"/></sheets></workbook>`),
    "xl/_rels/workbook.xml.rels": strToU8(`<Relationships><Relationship Id="rId9" Type="${rel}/worksheet" Target="worksheets/sheet4.xml"/></Relationships>`),
    "xl/worksheets/sheet4.xml": strToU8('<worksheet><sheetData><row r="3"><c r="A3" t="inlineStr"><is><t>Счёт</t></is></c><c r="B3"><v>40702810000000000001</v></c></row></sheetData></worksheet>'),
  });
  await page.goto("/");
  const pages = await page.evaluate(async raw => {
    const path = "/src/assistant/documentText.ts";
    const { extractDocumentText } = await import(path) as typeof import("../src/assistant/documentText");
    const workbook = new Blob([Uint8Array.from(atob(raw), c => c.charCodeAt(0))]);
    return (await extractDocumentText("accounts.xlsx", workbook)).pages;
  }, Buffer.from(xlsx).toString("base64"));
  expect(pages).toHaveLength(1);
  expect(pages[0].place).toBe("XLSX · Обороты");
  expect(pages[0].text.split("\n")[2]).toBe("Счёт | 40702810000000000001");
});
