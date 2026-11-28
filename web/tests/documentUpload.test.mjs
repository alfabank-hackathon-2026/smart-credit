import assert from "node:assert/strict";
import test from "node:test";
import { documentFileName, documentMetadataError, documentUploadError } from "../src/assistance/documentUpload.ts";

test("upload metadata uses the basename and the API limit of 256 UTF-8 bytes", () => {
  assert.equal(documentFileName("dir\\выписка.txt"), "выписка.txt");
  assert.equal(documentMetadataError({ name: "я".repeat(126) + ".txt", size: 5 * 1024 * 1024 }), null);
  assert.match(documentMetadataError({ name: "я".repeat(127) + ".txt", size: 1 }), /Имя файла/);
  assert.match(documentMetadataError({ name: "a\0b.txt", size: 1 }), /недопустимый символ/);
  assert.match(documentMetadataError({ name: "a.txt", size: 5 * 1024 * 1024 + 1 }), /5 МБ/);
});

test("mock upload recognises PDF content and UTF-8 CSV with quoted line breaks", async () => {
  assert.equal(await documentUploadError(new File(["%PDF-1.4\n%%EOF"], "statement.PDF")), null);
  assert.equal(await documentUploadError(new File(["Дата;Операция\r\n24.11;\"Оплата\nпо счёту\"\r\n"], "operations.csv")), null);
  assert.notEqual(await documentUploadError(new File(["%PDF-1.4 without end marker"], "statement.pdf")), null);
  assert.notEqual(await documentUploadError(new File(["Дата;Операция\n24.11;\"Незакрытая строка"], "operations.csv")), null);
});

test("complementary statement dates count only when there is no gap and the files are distinct", async () => {
  const { replyDocuments } = await import("../src/lib/applicationValidation.ts");
  const period = { from: "2026-01-01", to: "2026-03-31" };
  const requirement = { id: "cash", code: "CASH_FLOW", period, accepted_document_types: ["BANK_STATEMENT"], status: "MISSING", document_ids: [] };
  const file = (id, from, to) => ({ id, requirement_id: requirement.id, document_type: "BANK_STATEMENT", sha256: id, coverage_period: { from, to } });
  const jan = file("jan", period.from, "2026-01-31");
  const rest = file("rest", "2026-02-01", period.to);
  const april = file("april", "2026-04-01", "2026-04-30");
  assert.deepEqual(replyDocuments(requirement, [rest, april, jan]).map(d => d.id), ["jan", "rest"]);
  assert.deepEqual(replyDocuments(requirement, [jan, { ...rest, sha256: jan.sha256 }]), []);
  assert.deepEqual(replyDocuments(requirement, [jan, file("gap", "2026-02-02", period.to)]), []);
  assert.deepEqual(replyDocuments({ ...requirement, status: "PROVIDED", document_ids: ["jan"] }, [jan, rest]), []);
});
