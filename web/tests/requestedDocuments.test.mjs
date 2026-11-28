import { test } from "node:test";
import assert from "node:assert/strict";
import { File } from "node:buffer";
import { requestedPDFError } from "../src/assistance/requestedDocuments.ts";

test("requested upload rejects empty files, oversized files and a fake PDF name or MIME", async () => {
  for (const file of [new File([], "empty.pdf"), new File(["statement"], "fake.pdf", { type: "application/pdf" }), new File([new Uint8Array(5 * 1024 * 1024 + 1)], "large.pdf")]) {
    assert.equal(typeof await requestedPDFError(file), "string");
  }
});

test("requested upload recognizes original PDF bytes independently of the extension", async () => {
  assert.equal(await requestedPDFError(new File(["%PDF-1.4\n%%EOF\n"], "original.bin")), undefined);
});
