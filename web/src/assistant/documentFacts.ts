import type { SavedAnalysis } from "./savedAnalysis";
import type { Extraction } from "./documentText";
import { fieldExcerpt } from "./documentEvidence.ts";

export interface Fact<T> { value: T; at: string }
export interface Period { from: string; to: string }

export interface DocumentFacts {
  owner?: Fact<string>;
  inn?: Fact<string>;
  type?: Fact<string>;
  account?: Fact<string>;
  currency?: Fact<string>;
  period?: Fact<Period>;
  amount?: Fact<number>;
  amountCurrency?: Fact<string>;
  term?: Fact<number>;
  purpose?: Fact<string>;
  credits?: Fact<number>;
  debits?: Fact<number>;
  opening?: Fact<number>;
  closing?: Fact<number>;
  revenue?: Fact<number>;
  profit?: Fact<number>;
  details: string[];
  issues: string[];
  limits: string[];
  conflicts?: { label: string; first: Fact<string>; second: Fact<string> }[];
}

const DATE = "(?:\\d{4}-\\d{2}-\\d{2}|\\d{2}\\.\\d{2}\\.\\d{4})";
const datePair = new RegExp(`^.*?(${DATE})\\s*(?:-|–|—|по)\\s*(${DATE})[. ]*$`, "iu");
const loanAmountLabel = /^(?:Запрашиваемая сумма|Сумма (?:заявки|кредита))\s*[:=|;]\s*([^;|]+)(?:[;|]|$)/iu;
const currencyToken = "RUB|RUR|USD|EUR|CNY|₽|руб(?:ль|ля|ли|лей|\\.)?";
const currencySuffix = new RegExp(`(${currencyToken})$`, "iu");
const currencyAfterNumber = new RegExp(`^\\s*(${currencyToken})(?![\\p{L}\\d])`, "iu");
const currencyHeader = new RegExp(`^Валюта(?: сч[её]та)?\\s*[:=|;]\\s*(${currencyToken}|643|810)(?=\\s|[.,]|$)`, "iu");

function currencyCode(raw: string) {
  if (/^(?:RUB|RUR|643|810|₽|руб(?:ль|ля|ли|лей|\.)?)$/iu.test(raw)) return "RUB";
  if (/^(?:USD|EUR|CNY)$/iu.test(raw)) return raw.toUpperCase();
}

function date(value: string): string | undefined {
  value = value.trim();
  if (/^\d{2}\.\d{2}\.\d{4}$/.test(value)) value = value.split(".").reverse().join("-");
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return;
  const stamp = new Date(value + "T00:00:00Z");
  if (Number.isFinite(stamp.getTime()) && stamp.toISOString().slice(0, 10) === value) return value;
}

function parseMoneyNumber(value: string): number | undefined {
  const match = /^(-?)(\d{1,15}|\d{1,3}(?:[ \u00a0\u202f]\d{3})+)(?:[.,](\d{1,2}))?$/u.exec(value.trim());
  if (!match) return;
  const whole = match[2].replace(/\s/gu, "");
  const amount = Number(whole + (match[3] ?? "").padEnd(2, "0")) * (match[1] ? -1 : 1);
  return Number.isSafeInteger(amount) ? amount : undefined;
}

export function parseDocumentMoney(value: string): number | undefined {
  return parseMoneyNumber(value.trim().replace(/(?:руб\.?|₽|RUB)$/iu, ""));
}

export function formatAmount(value: number, currency?: string) {
  if (!Number.isSafeInteger(value)) return "сумма вне диапазона точного сравнения";
  const cents = BigInt(Math.abs(value));
  const fraction = cents % 100n;
  const number = (value < 0 ? "-" : "") + (cents / 100n).toLocaleString("ru-RU") +
    (fraction ? "," + String(fraction).padStart(2, "0") : "");
  return currency ? `${number} ${currency === "RUB" ? "₽" : currency}` : number;
}

export function statementBalance({ opening, credits, debits, closing }: DocumentFacts) {
  if (!opening || !credits || !debits || !closing) return;
  const matches = BigInt(opening.value) + BigInt(credits.value) - BigInt(debits.value) === BigInt(closing.value);
  return { opening, credits, debits, closing, matches };
}

export function readFacts(extracted: Extraction, declaredType?: string, report?: Pick<SavedAnalysis, "fields" | "checks">): DocumentFacts {
  const modelFields = report?.checks.some(check => check.code === "qwen_fields") ? report.fields : [];
  const excerptsOnly = !!report && extracted.pages.length === 0;
  const conflictPrefix = "model_conflict_";
  const conflicted = new Set(report?.checks.filter(c => c.code.startsWith(conflictPrefix)).map(c => c.code.slice(conflictPrefix.length)));
  const result: DocumentFacts = { details: [], issues: [], limits: [...extracted.warnings] };
  const lines: { text: string; at: string }[] = [];
  let rowCount = 0;
  for (const page of extracted.pages) {
    let index = 0;
    for (const row of page.text.matchAll(/([^\r\n]*)(?:\r\n?|\n|$)/gu)) {
      index++;
      if (!report && ++rowCount > 50_000) {
        result.limits.push("В документе больше 50 000 строк. Для проверки нужен оригинал.");
        return result;
      }
      const text = row[1].trim().replace(/[\t\u00a0\u202f]+/gu, " ");
      if (text) lines.push({ text, at: `${page.place}, строка ${index}` });
    }
  }
  // Only use header fields for identification. Payer and payee in transaction rows may belong to other companies.
  const oneC = lines[0]?.text === "1CClientBankExchange";
  let header = lines;
  if (oneC) {
    const sections = lines.flatMap((line, index) => line.text === "СекцияРасчСчет" ? [index] : []);
    if (sections.length > 1) {
      result.limits.push("В выгрузке 1С несколько секций счёта. Периоды и обороты по разным секциям требуют отдельного разбора.");
      return result;
    }
    if (!sections.length) {
      result.limits.push("В выгрузке 1С нет секции с реквизитами счёта и итогами.");
      return result;
    }
    const end = lines.findIndex((line, index) => index > sections[0] && line.text === "КонецРасчСчет");
    if (end === -1) { result.limits.push("Секция счёта в выгрузке 1С не завершена."); return result; }
    header = lines.slice(sections[0] + 1, end);
    result.type = { value: "BANK_STATEMENT", at: lines[0].at };
  } else {
    const start = lines.findIndex(line => /^(?:ОПЕРАЦИИ|Операция:|СекцияДокумент=|Движение средств по сч[её]ту)/iu.test(line.text));
    if (start >= 0) header = lines.slice(0, start);
    else if (declaredType === "BANK_STATEMENT") header = lines.slice(0, 150);
  }
  const field = <T>(pattern: RegExp, convert: (input: string) => T | undefined, label?: string, modelKey?: string): Fact<T> | undefined => {
    if (modelKey && conflicted.has(modelKey)) return undefined;
    let first: Fact<T> | undefined;
    let firstRaw = "";
    for (const line of header) {
      const raw = pattern.exec(line.text)?.[1];
      if (!raw) continue;
      const value = convert(raw);
      if (value == null) continue;
      if (first && first.value !== value) {
        if (modelKey) conflicted.add(modelKey);
        if (label) (result.conflicts ??= []).push({ label, first: { value: firstRaw, at: first.at }, second: { value: raw, at: line.at } });
        return undefined;
      }
      if (!first) { first = { value, at: line.at }; firstRaw = raw; }
    }
    for (const selected of modelFields) {
      if (selected.key !== modelKey) continue;
      const number = /^Строка (\d+)$/u.exec(selected.source)?.[1];
      if (!number) continue;
      const at = `файл, строка ${number}`;
      const source = excerptsOnly ? fieldExcerpt(report, selected) : lines.find(line => line.at === at);
      const raw = selected.value.replace(/[\t\u00a0\u202f]+/gu, " ");
      if (!raw || !source || !source.text.replace(/[\t\u00a0\u202f]+/gu, " ").includes(raw)) continue;
      const value = convert(raw);
      if (value == null) continue;
      if (first && first.value !== value) {
        conflicted.add(selected.key);
        (result.conflicts ??= []).push({ label: label ?? selected.label, first: { value: firstRaw, at: first.at }, second: { value: raw, at } });
        return undefined;
      }
      first = { value, at };
      firstRaw = raw;
    }
    return first;
  };
  const short = (v: string) => v.trim().length <= 180 ? v.trim() : undefined;
  result.owner = field(/^(?:владелец(?: сч[её]та)?|наименование (?:клиента|организации|за[её]мщика)|клиент|за[её]мщик)\s*[:=|;]\s*(.+)$/iu, short, undefined, "owner");
  result.inn = field(/^ИНН (?:владельца(?: сч[её]та)?|клиента|организации|за[её]мщика|из демо-каталога)\s*[:=|;]\s*(\d{10}|\d{12})\s*$/iu, short, undefined, "inn");
  const multipleParties = header.some(line => /^(?:банк(?: получателя| плательщика)?|реквизиты банка|плательщик|получатель|контрагент)(?:[:=|;\s]|$)/iu.test(line.text));
  if (!result.inn && !conflicted.has("inn") && !multipleParties) result.inn = field(/^ИНН\s*[:=|;]\s*(\d{10}|\d{12})\s*$/iu, short);
  result.type ??= field(/^Тип документа\s*[:=|;]\s*([A-Z][A-Z_]{2,60})$/, short);
  result.account = field(/^(?:Идентификатор сч[её]та|РасчСчет|Расч[её]тный сч[её]т|Номер сч[её]та|Сч[её]т)\s*[:=|;№]\s*(\d{20}|DEMO-[A-Z0-9-]+)$/iu, short);
  result.currency = field(currencyHeader, currencyCode, "Валюта", "currency");
  if (oneC && !result.currency && !conflicted.has("currency") && result.account && /^(?:\d{5})(?:810|643)\d{12}$/.test(result.account.value)) {
    result.currency = { value: "RUB", at: result.account.at };
  }
  const first = field(/^(?:Начало периода|ДатаНачала|Период с)\s*[:=|;]\s*(.+)$/iu, date);
  const last = field(/^(?:Конец периода|ДатаКонца|Период по)\s*[:=|;]\s*(.+)$/iu, date);
  let from = first?.value, to = last?.value, at = [first?.at, last?.at].filter(Boolean).join(", ");
  if (!from && !to) {
    const labeled = header.find(line => /^(?:Период(?: покрытия| выписки)?|Выписка по сч[её]ту.{0,50}за период)\b/iu.test(line.text + " ") || /^Период[\s:=|;]/iu.test(line.text));
    const pair = labeled && datePair.exec(labeled.text);
    if (pair) { from = date(pair[1]); to = date(pair[2]); at = labeled.at; }
  }
  if (from && to) {
    if (from <= to) result.period = { value: { from, to }, at };
    else result.issues.push(`Начало периода ${from} позже окончания ${to} (${at}).`);
  }
  result.credits = field(/^(?:Всего поступлений|Оборот по кредиту|ВсегоПоступило)\s*[:=|;]\s*(.+)$/iu, parseDocumentMoney, "Поступления");
  result.debits = field(/^(?:Всего списаний|Оборот по дебету|ВсегоСписано)\s*[:=|;]\s*(.+)$/iu, parseDocumentMoney, "Списания");
  result.opening = field(/^(?:Входящий остаток|НачальныйОстаток|Начальный остаток)\s*[:=|;]\s*(.+)$/iu, parseDocumentMoney, "Входящий остаток");
  result.closing = field(/^(?:Исходящий остаток|КонечныйОстаток|Конечный остаток)\s*[:=|;]\s*(.+)$/iu, parseDocumentMoney, "Конечный остаток");
  const parseLoanAmount = (raw: string) => parseMoneyNumber(raw.trim().replace(currencySuffix, ""));
  result.amount = field(loanAmountLabel, parseLoanAmount, "Запрошенная сумма", "amount");
  result.amountCurrency = result.currency;
  if (result.amount && !conflicted.has("currency")) {
    const amountLines = excerptsOnly ? modelFields.filter(f => f.key === "amount").flatMap(f => {
      const excerpt = fieldExcerpt(report, f);
      return excerpt ? [{ text: excerpt.text, at: `файл, строка ${excerpt.number}` }] : [];
    }) : header;
    for (const line of amountLines) {
      let raw = loanAmountLabel.exec(line.text)?.[1].trim();
      if (!raw && line.at === result.amount.at) {
        // In prose only accept an unambiguous money expression on the model-cited line.
        const numbers = [...line.text.matchAll(/-?\d+(?:[ \u00a0\u202f]\d{3})*(?:[.,]\d{1,2})?/gu)];
        if (numbers.length === 1) {
          const number = numbers[0];
          const rest = line.text.slice(number.index! + number[0].length);
          const unit = currencyAfterNumber.exec(rest);
          if (unit && !currencyAfterNumber.test(rest.slice(unit[0].length))) raw = number[0] + unit[1];
        }
      }
      if (!raw || parseLoanAmount(raw) !== result.amount.value) continue;
      const suffix = currencySuffix.exec(raw)?.[1];
      const value = suffix && currencyCode(suffix);
      if (!value) continue;
      const unit = { value, at: line.at };
      if (result.amountCurrency && result.amountCurrency.value !== value) {
        (result.conflicts ??= []).push({ label: "Валюта суммы кредита", first: result.amountCurrency, second: unit });
        delete result.amountCurrency;
        break;
      }
      result.amountCurrency ??= unit;
    }
  }
  result.term = field(/^(?:(?:Запрашиваемая сумма|Сумма (?:заявки|кредита))\s*[:=|;][^;|]+[;|]\s*)?(?:Срок кредита|Срок)\s*[:=|;]\s*(\d{1,3})\s*(?:мес|месяц)/iu,
    v => /^\d{1,3}$/u.test(v) ? Number(v) : undefined, undefined, "term");
  result.purpose = field(/^Цель(?: кредита)?\s*[:=|;]\s*([^;|]{1,160})$/iu, short, undefined, "purpose");
  result.revenue = field(/^Выручка(?: за (?:12 месяцев|календарный год|отч[её]тный период))?\s*[:=|;]\s*([^;|]+?)(?:[;|]|\.?$)/iu, parseDocumentMoney, "Выручка", "revenue");
  result.profit = field(/^(?:Выручка[^;|]*[;|]\s*)?(?:Управленческая прибыль|Чистая прибыль(?:\s*\/\s*убыток)?)(?: за (?:12 месяцев|календарный год|отч[её]тный период))?\s*[:=|;]\s*(.+?)\.?$/iu, parseDocumentMoney, "Прибыль", "profit");
  if (header.some(line => /(?:тыс(?:\.|яч[аи]?)?|млн\.?|миллион[а-я]*)\s*(?:руб|₽|RUB)/iu.test(line.text))) {
    result.limits.push("В документе встречаются суммы в тысячах или миллионах рублей. Сверьте суммы и единицы измерения вручную.");
    for (const key of ["revenue", "profit", "amount", "credits", "debits", "opening", "closing"] as const) delete result[key];
  }
  if (!result.type && header.slice(0, 6).some(line => /выписка по (?:расч[её]тному )?сч[её]ту/iu.test(line.text))) {
    const line = header.slice(0, 6).find(line => /выписка по/iu.test(line.text))!;
    result.type = { value: "BANK_STATEMENT", at: line.at };
  }

  for (const [label, value] of [["Владелец", result.owner], ["ИНН", result.inn], ["Валюта", result.currency], ["Цель", result.purpose]] as const) {
    if (value) result.details.push(`${label}: ${value.value} (${value.at}).`);
  }
  if (result.account) result.details.push(`Счёт …${result.account.value.slice(-4)} (${result.account.at}).`);
  if (result.period) result.details.push(`Период ${from} — ${to} (${at}).`);
  if (result.amount && result.amountCurrency && !result.currency) result.details.push(`Валюта суммы кредита: ${result.amountCurrency.value} (${result.amountCurrency.at}).`);
  for (const [label, value] of [["Поступления", result.credits], ["Списания", result.debits], ["Входящий остаток", result.opening], ["Исходящий остаток", result.closing], ["Запрошенная сумма", result.amount], ["Выручка", result.revenue], ["Прибыль", result.profit]] as const) {
    const unit = value === result.amount ? result.amountCurrency : result.currency;
    if (value) result.details.push(`${label}: ${formatAmount(value.value, unit?.value)} (${value.at}).`);
  }
  if (result.term) result.details.push(`Срок: ${result.term.value} мес. (${result.term.at}).`);
  const balance = statementBalance(result);
  if (balance && !balance.matches) {
    result.issues.push(`Конечный остаток не совпадает с начальным остатком плюс поступления минус списания (${balance.closing.at}).`);
  }
  if (!result.details.length) {
    result.limits.push("Текст извлечён. Проверяемые поля заявки в нём не распознаны.");
    result.details.push(...lines.slice(0, 2).map(line => `${line.at}: «${line.text.slice(0, 140)}»`));
  } else if ((result.type?.value ?? declaredType) === "BANK_STATEMENT") {
    const missing = [["период", result.period], ["поступления", result.credits], ["списания", result.debits]]
      .filter(([, fact]) => !fact).map(([label]) => label);
    if (missing.length) result.limits.push(`В тексте выписки не удалось определить: ${missing.join(", ")}. Проверьте эти поля в оригинале.`);
  }
  return result;
}
