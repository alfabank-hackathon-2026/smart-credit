import assert from "node:assert/strict";
import { test } from "node:test";
import { clientHandoffEntry, clientHandoffTarget } from "../src/auth/clientHandoff.ts";

const token = "a".repeat(43);
test("only the public client link extracts a bearer from its fragment", () => {
  assert.deepEqual(clientHandoffEntry("/client-access", "#" + token), { token });
  assert.deepEqual(clientHandoffEntry("/client-access/", "#" + token), { token });
  assert.equal(clientHandoffEntry("/cabinet/applications/123", "#documents"), null);
  assert.equal(clientHandoffEntry("/agent/portfolio", "#" + token), null);
});
test("incomplete and malformed client links fail before requesting a session", () => {
  for (const hash of ["", "#", "#%ZZ", "#documents", "#" + "a".repeat(257), "#a/b?token=" + token]) {
    assert.deepEqual(clientHandoffEntry("/client-access", hash), { token: null });
  }
});
test("a handoff can navigate only to the server-selected application documents", () => {
  const target = "/cabinet/applications/47fa9b7e-3014-4f48-9fac-62874684688b#documents";
  assert.equal(clientHandoffTarget(target), target);
  for (const value of [null, 42, "https://outside.test" + target, "//outside.test", "/agent/portfolio", target + "?next=https://outside.test", target.replace("#documents", "#sign"), "/cabinet/applications/../agent#documents"]) {
    assert.equal(clientHandoffTarget(value), null);
  }
});
