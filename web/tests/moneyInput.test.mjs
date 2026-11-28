import assert from "node:assert/strict";
import test from "node:test";
import { money, parseRubles, rub, rublesInput } from "../src/lib/format.ts";

test("a currency sign is allowed only at the end of a pasted amount", () => {
  assert.equal(parseRubles("1 234,56 ₽"), 123456);
  assert.equal(parseRubles("1₽2"), null);
  assert.equal(parseRubles("12₽₽"), null);
  assert.equal(parseRubles("1\n2"), null);
});

test("money input rejects overlong raw values without reducing them to a smaller amount", () => {
  assert.equal(parseRubles("0".repeat(1000) + "12"), null);
  assert.equal(parseRubles(rublesInput(Number.MAX_SAFE_INTEGER)), Number.MAX_SAFE_INTEGER);
  assert.equal(parseRubles(rublesInput(Number.MIN_SAFE_INTEGER), true), Number.MIN_SAFE_INTEGER);
  assert.equal(parseRubles("90 071 992 547 409,92"), null);
});

test("exact amounts preserve kopecks at both ends of the supported range", () => {
  assert.equal(parseRubles(money(rub(Number.MAX_SAFE_INTEGER), true)), Number.MAX_SAFE_INTEGER);
  assert.equal(parseRubles(money(rub(Number.MIN_SAFE_INTEGER), true), true), Number.MIN_SAFE_INTEGER);
  assert.equal(money(rub(10050), true), "100,5 ₽");
  assert.equal(money(rub(10001), true), "100,01 ₽");
});

test("currency amounts retain kopecks by default", () => {
  assert.equal(money(rub(10049)), "100,49 ₽");
  assert.equal(money(rub(10050)), "100,5 ₽");
  assert.equal(money(rub(10000)), "100 ₽");
});
