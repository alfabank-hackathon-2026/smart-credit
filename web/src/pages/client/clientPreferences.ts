export const MAX_PREFERENCE_TERM = 120;

export function maximumTerm(input: string): { value?: number; error: string | null } {
  const text = input.trim();
  if (!text) return { value: undefined, error: null };
  const value = Number(text);
  if (!/^\d+$/.test(text) || value < 1 || value > MAX_PREFERENCE_TERM) {
    return { value: undefined, error: `Укажите срок от 1 до ${MAX_PREFERENCE_TERM} месяцев.` };
  }
  return { value, error: null };
}

export function preferenceAmountError(value: number | null | undefined, requestedAmount?: number): string | null {
  if (value === undefined) return null;
  if (value === null || value <= 0 || !Number.isSafeInteger(value)) return "Укажите положительную сумму в рублях.";
  if (requestedAmount === 0) return "Сначала укажите запрошенную сумму кредита.";
  if (requestedAmount !== undefined && value > requestedAmount) return "Минимальная сумма больше запрошенной.";
  return null;
}
