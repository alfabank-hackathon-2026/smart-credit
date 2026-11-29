type CompanyDates = {
  registered_at: string;
  regime_since: string;
  tax_periods?: readonly { from: string; to?: string }[];
  period_from: string;
  period_to: string;
  obligations_as_of: string;
};

export const COMPANY_DATE_MIN = "1900-01-01";

export function calendarDateError(value: string, today: string, emptyMessage: string): string | undefined {
  if (!value) return emptyMessage;
  if (!/^(?!0000)\d{4}-\d{2}-\d{2}$/.test(value)) return "Укажите дату с годом из четырёх цифр.";
  const date = new Date(value);
  if (Number.isNaN(date.getTime()) || date.toISOString().slice(0, 10) !== value) return "Укажите существующую дату.";
  if (value < COMPANY_DATE_MIN) return `Дата не может быть раньше ${COMPANY_DATE_MIN.slice(0, 4)} года.`;
  if (value > today) return `Укажите дату не позднее ${today.split("-").reverse().join(".")}.`;
}

export function companyDateErrors(dates: CompanyDates, today: string, profileV2 = true) {
  const errors: Partial<Record<Exclude<keyof CompanyDates, "tax_periods">, string>> = {};
  const registeredError = calendarDateError(dates.registered_at, today, "Укажите дату регистрации.");
  if (registeredError) errors.registered_at = registeredError;
  if (!profileV2) return errors;

  const previousEnd = dates.tax_periods?.at(-2)?.to;
  const currentEnd = dates.tax_periods?.at(-1)?.to;
  const regimeError = calendarDateError(dates.regime_since, today, "Укажите, с какой даты действует режим.");
  if (regimeError) errors.regime_since = regimeError;
  else if (!registeredError && dates.regime_since < dates.registered_at) {
    errors.regime_since = "Режим не может действовать до даты регистрации.";
  } else if (previousEnd && dates.regime_since <= previousEnd) {
    errors.regime_since = `Начало должно быть позже окончания предыдущего периода (${previousEnd.split("-").reverse().join(".")}).`;
  } else if (currentEnd && dates.regime_since > currentEnd) {
    errors.regime_since = "Начало режима не может быть позже его окончания.";
  }
  const startError = calendarDateError(dates.period_from, today, "Укажите начало периода.");
  const endError = calendarDateError(dates.period_to, today, "Укажите конец периода.");
  if (startError) errors.period_from = startError;
  if (endError) errors.period_to = endError;
  else if (!startError && dates.period_to < dates.period_from) errors.period_to = "Конец периода не может быть раньше начала.";
  const debtError = calendarDateError(dates.obligations_as_of, today, "Укажите, на какую дату приведён долг.");
  if (debtError) errors.obligations_as_of = debtError;
  return errors;
}

const fieldMessages = {
  registered_at: "Проверьте дату регистрации.",
  regime_since: "Проверьте дату начала налогового режима.",
  period_to: "Проверьте даты начала и конца периода.",
  obligations_as_of: "Проверьте дату, на которую указан долг.",
  vat_status: "Укажите статус НДС.",
  regimes: "Проверьте выбранные налоговые режимы.",
};

export function companyProfileFieldErrors(code: string | undefined, detail: string) {
  if (code !== "INVALID_PROFILE" && code !== "INVALID_TAX_PERIOD" && code !== "UNSUPPORTED_TAX_COMBINATION") return;
  const errors: Partial<Record<keyof typeof fieldMessages, string>> = {};
  for (const [, path, taxField] of detail.matchAll(/\bcompany\.(registered_at|financial_period|obligations_as_of|tax_periods\[\d+\](?:\.(vat_status|regimes))?)\s*:/g)) {
    const field = path === "registered_at" || path === "obligations_as_of" ? path
      : path === "financial_period" ? "period_to" : (taxField as "vat_status" | "regimes" | undefined) ?? "regime_since";
    errors[field] = fieldMessages[field];
  }
  if (Object.keys(errors).length) return errors;
  if (code === "INVALID_TAX_PERIOD") return { regime_since: fieldMessages.regime_since };
  if (code === "UNSUPPORTED_TAX_COMBINATION") return { regimes: fieldMessages.regimes };
}
