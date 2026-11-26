import assert from "node:assert/strict";
import test from "node:test";
import { companyDateErrors, companyProfileFieldErrors } from "../src/lib/companyDates.ts";

const today = "2026-11-25";
const dates = {
  registered_at: "2020-06-16",
  regime_since: "2020-06-16",
  period_from: "2025-11-01",
  period_to: "2026-10-31",
  obligations_as_of: today,
};

test("tax regime cannot start before registration", () => {
  assert.match(companyDateErrors({ ...dates, regime_since: "2019-11-10" }, today).regime_since, /регистрации/);
  assert.deepEqual(companyDateErrors(dates, today), {});
});

test("tax regime errors show the latest date the form can accept", () => {
  assert.equal(companyDateErrors({ ...dates, regime_since: "2026-12-22" }, today).regime_since,
    "Укажите дату не позднее 25.11.2026.");
  assert.equal(companyDateErrors({ ...dates, regime_since: today }, today).regime_since, undefined);
});

test("all company dates reject years before 1900, even when the registration date is also ancient", () => {
  for (const field of Object.keys(dates)) {
    assert.match(companyDateErrors({ ...dates, [field]: "1000-11-10" }, today)[field], /1900/, field);
  }
  assert.match(companyDateErrors({ ...dates, registered_at: "1899-12-31" }, today, false).registered_at, /1900/);
  assert.deepEqual(companyDateErrors({ ...dates, registered_at: "1900-01-01" }, today), {});
});

test("financial period allows a single day and rejects a reversed period", () => {
  assert.deepEqual(companyDateErrors({ ...dates, period_from: dates.period_to }, today), {});
  assert.match(companyDateErrors({ ...dates, period_from: "2026-11-01" }, today).period_to, /раньше начала/);
  assert.equal(companyDateErrors({ ...dates, period_from: "" }, today).period_to, undefined);
});

test("calendar input rejects malformed and future dates on the right fields", () => {
  const errors = companyDateErrors({
    ...dates, registered_at: "2026-02-29", regime_since: "10000-11-10",
    period_from: "2027-01-01", period_to: "2027-01-02", obligations_as_of: "2026-11-26",
  }, today);
  assert.deepEqual(Object.keys(errors).sort(), Object.keys(dates).sort());
  assert.deepEqual(companyDateErrors({ ...dates, period_from: "2024-02-29" }, today), {});
  assert.deepEqual(companyDateErrors({ ...dates, regime_since: "" }, today, false), {});
});

test("profile rules map technical details to user-facing field errors", () => {
  const raw = "INVALID_TAX_PERIOD: company.tax_periods[0]: Неверные или пересекающиеся даты";
  const errors = companyProfileFieldErrors("INVALID_TAX_PERIOD", raw);
  assert.match(errors.regime_since, /дату/i);
  assert.doesNotMatch(errors.regime_since, /INVALID_|company\./);
  assert.ok(companyProfileFieldErrors("INVALID_TAX_PERIOD", "INVALID_TAX_PERIOD: company.tax_periods[0].vat_status: Статус НДС не указан").vat_status);
  assert.ok(companyProfileFieldErrors("INVALID_PROFILE", "company.financial_period: Некорректный финансовый период").period_to);
  assert.equal(companyProfileFieldErrors("COMPANY_VERSION_CONFLICT", ""), undefined);
});

test("editing the current tax period respects historical boundaries", () => {
  const tax_periods = [
    { from: "2020-06-16", to: "2025-12-31" }, { from: "2026-01-01", to: "2026-11-01" },
  ];
  const check = (regime_since) => companyDateErrors({ ...dates, regime_since, tax_periods }, today).regime_since;
  assert.match(check("2025-12-31"), /предыдущего периода/);
  assert.match(check("2026-11-02"), /окончания/);
  assert.equal(check("2026-01-01"), undefined);
});
