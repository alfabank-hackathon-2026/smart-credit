import assert from "node:assert/strict";
import test from "node:test";
import { loanHints } from "../src/lib/hints.ts";
const base = {amountKopecks:100_000_000,termMonths:12,rateBps:1800,periodMonths:12,today:new Date("2026-01-01Z")};
test("BANK-01: draft does not promise affordability using an annuity",()=>{
 const hints=loanHints({...base,profitKopecks:120_000_000,revenueKopecks:240_000_000,maxPaymentKopecks:9_300_000});
 assert.equal(hints.some(h=>h.id==="coverage"||h.fix),false);
 assert.match(hints.find(h=>h.id==="schedule").text,/Максимальный платёж/);
});
test("young business and missing financials are flagged",()=>{
 const hints=loanHints({...base,registeredAt:"2025-12-01"});
 assert.equal(hints[0].id,"age"); assert.equal(hints[0].level,"bad");
 assert.ok(hints.some(h=>h.id==="financials"));
});
