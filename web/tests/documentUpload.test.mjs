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
