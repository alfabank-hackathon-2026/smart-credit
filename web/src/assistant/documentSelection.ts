import type { MoneyField, ReviewDocument } from "./documentReview";

type Focus = "review" | "period" | "compare" | "money" | MoneyField;
type Resolved = { kind: "review"; ids: string[]; limited: boolean; focus: Focus };
type Choice = { kind: "clarify"; ids: string[]; focus: Focus; message: string };
export type DocumentSelection = Resolved
  | (Choice & { pending?: (Choice | Resolved)[] })
  | { kind: "missing"; message: string };

const normalize = (text: string) => text.normalize("NFKC").toLocaleLowerCase("ru").replaceAll("ё", "е").trim();
const monthNames = ["январ", "феврал", "март", "апрел", "ма[йяе]", "июн", "июл", "август", "сентябр", "октябр", "ноябр", "декабр"];
const months = monthNames.map(name => new RegExp("(?:^|[^а-я])" + name, "u"));
const kinds: [RegExp, string[]][] = [
  [/выписк/u, ["BANK_STATEMENT"]], [/бизнес[ -]?план/u, ["BUSINESS_PLAN"]],
  [/бухгалтер|баланс(?:а|ом)?(?:\s|$)/u, ["ACCOUNTING_REPORT"]], [/управленческ/u, ["MANAGEMENT_REPORT"]],
  [/книг[ауи].*учета|кудир/u, ["INCOME_LEDGER"]], [/патент/u, ["PATENT"]],
  [/дебитор|кредиторск/u, ["RECEIVABLES_PAYABLES"]],
  [/усн/u, ["TAX_DECLARATION_USN"]], [/ндфл/u, ["TAX_DECLARATION_3NDFL"]],
  [/поручительств/u, ["GUARANTEE_AGREEMENT"]], [/залог/u, ["COLLATERAL_DOCUMENT"]],
];
const isPeriodQuestion = (q: string) => /(?:какой|каком|какого|какие)\s+(?:(?:у (?:него|нее)|он|она)\s+)?(?:период|месяц)|за (?:какие даты|какое время)|какой период.*покры/u.test(q);
function moneyQuestion(q: string): Focus | undefined {
  const phrase = q.split(/\s+(?:в|из|по)\s+(?:(?:этом|этой)\s+)?(?:файл|выписк|договор|документ|отчет)/u, 1)[0];
  const text = phrase.replace(/^(?:а |и )?(?:(?:какая|каков|какой|сколько там|сколько|что с) )?/u, "").replace(/[?.!]+$/u, "").trim();
  if (/^сумм[ау] кредита(?: (?:в (?:нем|ней|документе)|там))?$/u.test(text)) return "amount";
  if (/^сумм[ау](?: (?:в (?:нем|ней|документе)|там))?$/u.test(text)) return "money";
  if (/^(?:поступления|поступило|поступлений)(?: в (?:нем|ней))?$/u.test(text)) return "credits";
  if (/^(?:списания|списано|списаний)(?: в (?:нем|ней))?$/u.test(text)) return "debits";
  if (/^(?:начальный|входящий) остаток(?: в (?:нем|ней))?$/u.test(text)) return "opening";
  if (/^(?:(?:конечный|исходящий) )?(?:остаток|остатком)(?: в (?:нем|ней))?$/u.test(text)) return "closing";
  if (/^выручка(?: в (?:нем|ней))?$/u.test(text)) return "revenue";
  if (/^прибыль(?: в (?:нем|ней))?$/u.test(text)) return "profit";
}
const ordinal = (q: string) => {
  const cleaned = q.replace(/^(?:файл|номер|вариант)\s*№?\s*/u, "").replace(/[.!?]$/u, "");
  if (/^\d{1,3}$/u.test(cleaned)) return Number(cleaned) - 1;
  return ["перв", "втор", "трет", "четверт", "пят"].findIndex(prefix => new RegExp("^" + prefix + "[а-я]+(?: файл| документ| выписк[ау])?$", "u").test(cleaned));
};
const filenameToken = /[\p{L}\d_-]+\.(?:[\p{L}\d_-]+\.)*[\p{L}][\p{L}\d]{0,12}(?![\p{L}\d])/iu;

function docTypes(q: string): Set<string> {
  const types = new Set(kinds.filter(([pattern]) => pattern.test(q)).flatMap(([,values]) => values));
  if (/договор/u.test(q) && !types.has("GUARANTEE_AGREEMENT") && !types.has("COLLATERAL_DOCUMENT")) {
    types.add("GUARANTEE_AGREEMENT"); types.add("COLLATERAL_DOCUMENT");
  }
  if (/декларац/u.test(q) && !/усн|ндфл/u.test(q)) {
    types.add("TAX_DECLARATION_USN"); types.add("TAX_DECLARATION_3NDFL");
  }
  if (/отчет/u.test(q) && !/бухгалтер|управленческ/u.test(q)) {
    types.add("MANAGEMENT_REPORT"); types.add("ACCOUNTING_REPORT");
  }
  return types;
}

function clarify(docs: readonly ReviewDocument[], focus: Focus, reason = "Какой файл проверить?"): DocumentSelection {
  const choices = docs.map((doc, index) => {
    const details: string[] = [];
    if (doc.coverage_period) details.push(doc.coverage_period.from + " — " + doc.coverage_period.to);
    if (docs.some(other => other.id !== doc.id && normalize(other.file_name) === normalize(doc.file_name))) {
      if (doc.uploaded_at) details.push("загружен " + doc.uploaded_at);
      details.push("ID " + doc.id);
    }
    return (index + 1) + ". " + doc.file_name + (details.length ? " (" + details.join(", ") + ")" : "");
  });
  return { kind: "clarify", ids: docs.map(d => d.id), focus, message: reason + " Напишите название или номер.\n" + choices.join("\n") };
}

function namePattern(filename: string) {
  const escaped = filename.replace(/[.*+?^$()|[\]\\{}]/gu, "\\$&");
  return new RegExp("(?<![\\p{L}\\d_.-])" + escaped + "(?![\\p{L}\\d_-]|\\.[\\p{L}\\d])", "gu");
}

function includesName(question: string, filename: string) {
  return !!filename && namePattern(filename).test(question);
}

function typedFileName(q: string) {
  return q.replace(/^(?:выбираю |беру )?(?:файл |выписку )?/u, "").replace(/^[«“"]|[»”"?!]$/gu, "");
}

// A reference across topics must identify the earlier document explicitly.
// A bare amount or period after a question about an offer still belongs to that topic.
export function refersToEarlierDocument(text: string) {
  const q = normalize(text);
  const file = /(?:файл|документ|выписк|отчет|договор)/u;
  if (!file.test(q)) return false;
  return /(?:верн[еи]мся|верни(?:сь|тесь)|возвраща[яю]сь|снова о|ранее (?:выбран|провер|откры)|предыдущ(?:ему|ей|ий|ую) (?:файл|документ|выписк|отчет|договор)|котор[а-я]+ (?:мы |я |вы |ты )?(?:уже |ранее )?(?:просил[аи]? (?:вас |тебя )?)?(?:провер|разбира|смотре|открыва|читал))/u.test(q);
}

export function isDocumentContinuation(text: string, previous: DocumentSelection | undefined, docs: readonly ReviewDocument[]) {
  if (!previous) return false;
  const q = normalize(text);
  const choice = typedFileName(q);
  const namesFile = docs.some(doc => [normalize(doc.file_name), normalize(doc.file_name).replace(/\.[^.]+$/u, "")].includes(choice));
  if (previous.kind === "missing") return namesFile;
  if (previous.kind === "review" && previous.limited && previous.ids.length === 1 && refersToEarlierDocument(q)) {
    const selected = docs.find(doc => doc.id === previous.ids[0]);
    const types = docTypes(q);
    const namesAnotherFile = docs.some(doc => doc.id !== selected?.id && includesName(q, normalize(doc.file_name)));
    if (selected && (!types.size || types.has(selected.document_type)) && !namesAnotherFile) return true;
  }
  if (moneyQuestion(q) && !/(?:файл|выписк|договор|документ|отчет)/u.test(q)) return true;
  if (/^(?:а )?(?:за )?(?:какой период|какие даты|какой месяц)(?: (?:у (?:него|нее)|он охватывает|она охватывает|там указан))?[.!?]?$/u.test(q) ||
    /^(?:а )?(?:проверь|покажи|прочитай|разбери) (?:его|ее|этот файл|этот документ)[.!?]?$/u.test(q)) return true;
  return previous.kind === "clarify" && (ordinal(q) >= 0 || namesFile || filenameToken.exec(choice)?.[0] === choice ||
    /^(?:за |за период |с )?(?:[а-я]+(?:\s+[12]\d{3})?|\d[\d.-]+(?:\s*(?:по|—|–)\s*\d[\d.-]+)?)[.!?]?$/u.test(q) &&
      (months.some(m => m.test(q)) || /\d{4}/u.test(q) || docTypes(q).size > 0));
}

export function selectDocuments(text: string, docs: readonly ReviewDocument[], previous?: DocumentSelection): DocumentSelection {
  const q = normalize(text);
  const exclusion = /[, ]+(?:кроме|за исключением|исключая|без)\s+(.+)$/u.exec(q);
  if (exclusion) {
    const excluded = selectDocuments(exclusion[1], docs);
    if (excluded.kind === "missing" || excluded.kind === "review" && !excluded.limited) {
      return { kind: "missing", message: "Уточните название файла, который нужно проверить." };
    }
    const remaining = docs.filter(d => !excluded.ids.includes(d.id));
    if (!remaining.length) return { kind: "missing", message: "После исключения этих файлов в заявке нет подходящих вложений." };
    const target = selectDocuments(q.slice(0, exclusion.index), remaining, previous);
    return target.kind === "review" ? { ...target, limited: true } : target;
  }
  const follow = isDocumentContinuation(q, previous, docs);
  const pool = follow && previous && previous.kind !== "missing" ? docs.filter(d => previous.ids.includes(d.id)) : docs;
  const focus = moneyQuestion(q) ?? (isPeriodQuestion(q) ? "period" : follow && previous && previous.kind !== "missing" ? previous.focus : "review");
  const missing: DocumentSelection = { kind: "missing", message: "Среди доступных вложений нет подходящего файла. Укажите название вложения." };
  if (!pool.length && follow) return missing;
  if (follow && previous?.kind === "clarify" && ordinal(q) >= 0) {
    const selected = pool.find(d => d.id === previous.ids[ordinal(q)]);
    return selected ? {kind:"review", ids:[selected.id], limited:true, focus} : clarify(pool, focus);
  }
  const quoted = [...q.matchAll(/[«“"]([^»”"]+)[»”"]/gu)].map(m => m[1]);
  const named = q.match(/(?:под названием|по имени|с названием|файл(?:е|ом)?|договор(?:е|ом)?)\s+([\p{L}\d_-]+(?:[\s_-][\p{L}\d_-]+)*?)(?=\s+за\s|[?!.]*$)/u)?.[1];
  const byName = pool.filter(d => {
    const name = normalize(d.file_name);
    const stem = name.replace(/\.[^.]+$/u, "");
    return includesName(q, name) || quoted.includes(stem) || named === stem || follow && typedFileName(q) === stem;
  });
  const fileNames = [...new Set(byName.map(d => normalize(d.file_name)))].sort((a,b) => b.length - a.length);
  const mentionedNames = named && fileNames.some(file => file.replace(/\.[^.]+$/u, "") === named) ? [...fileNames, named] : fileNames;
  const selector = mentionedNames.reduce((rest, name) => rest.replace(namePattern(name), " "), q).replace(/[«“"]([^»”"]+)[»”"]/gu, " ");
  if (quoted.some(name => !fileNames.some(file => file === name || file.replace(/\.[^.]+$/u, "") === name)) || filenameToken.test(selector)) return missing;
  let candidates: readonly ReviewDocument[] = byName.length ? byName : pool;
  const types = docTypes(selector);
  if (types.size) candidates = candidates.filter(d => types.has(d.document_type));
  if (named && !byName.length && !docTypes(named).size && !months.some(month => month.test(named)) &&
      !/^(?:за|от|с|по|на|из|для)\s|[12]\d{3}|прикреплен|вложен|загружен/u.test(named)) {
    return candidates.length ? clarify(candidates, focus, "Уточните название нужного вложения.") : missing;
  }
  const dates = [...selector.matchAll(/\b([12]\d{3}-\d\d-\d\d|\d\d\.\d\d\.[12]\d{3})\b/gu)].map(m => m[1].includes(".") ? m[1].split(".").reverse().join("-") : m[1]);
  const numericMonth = !dates.length && selector.match(/\b(?:[12]\d{3}-(\d\d)|(\d\d)\.[12]\d{3})\b/u);
  const month = numericMonth ? Number(numericMonth[1] ?? numericMonth[2]) - 1 : months.findIndex(m => m.test(selector));
  const year = selector.match(/(?:^|\D)([12]\d{3})(?!\d)/u)?.[1];
  const invalidDate = dates.some(value => {
    const date = new Date(value + "T00:00:00Z");
    return !Number.isFinite(date.valueOf()) || date.toISOString().slice(0, 10) !== value;
  });
  const relativePeriod = /(?:за|в)\s+(?:прошл|предыдущ|последн|текущ|этот)\S*\s+(?:месяц|квартал|год)|квартал|полугод/u.test(selector);
  if (relativePeriod || invalidDate || numericMonth && (month < 0 || month > 11) || dates.length > 2 ||
      dates.length === 2 && dates[0] > dates[1] || months.filter(m => m.test(selector)).length > 1) {
    return candidates.length ? clarify(candidates, focus, "Уточните даты начала и конца периода или укажите нужный файл.") : missing;
  }
  const unknownPeriods = candidates.filter(d => !d.coverage_period);
  if (dates.length || month >= 0 || year) candidates = candidates.filter(d => {
    const p = d.coverage_period;
    if (!p) return false;
    if (dates.length) return p.from <= dates[0] && p.to >= (dates[1] ?? dates[0]);
    const startYear = year ?? p.from.slice(0,4);
    const start = month < 0 ? startYear : startYear + "-" + String(month+1).padStart(2,"0");
    if (p.from.slice(0,start.length) <= start && p.to.slice(0,start.length) >= start) return true;
    if (!year && p.to.slice(0,4) > startYear) {
      const next = String(Number(startYear)+1) + start.slice(4);
      return p.to.slice(0,next.length) >= next;
    }
    return false;
  });
  if (!candidates.length && unknownPeriods.length && (dates.length || month >= 0 || year)) {
    return clarify(unknownPeriods, focus, "В сведениях о вложениях отсутствует период. Какой файл проверить?");
  }
  if (!types.size && !byName.length && /справк|таблиц/u.test(q)) return missing;
  const group = /между|все\s+(?:файл|документ|выписк)|(?:проверь|покажи|прочитай|разбери|сравни|сопоставь|проанализируй)(?:те)?\s+(?:только\s+)?(?:выписки|отчеты|договоры|файлы|документы)(?:[\s?.!,]|$)/u.test(selector) ||
    fileNames.length > 1 && fileNames.length === byName.length || types.size > 1 && /\sи\s/u.test(selector);
  const singular = /(?:^|\s)(?:этот|эту|один|одну|файл|документ)(?:[\s?.!,]|$)/u.test(selector);
  const qualified = !!(types.size || byName.length || year || month >= 0 || dates.length || follow || singular || /только/u.test(selector));
  if (!candidates.length) return qualified ? missing : {kind:"review", ids:[], limited:false, focus};
  if (candidates.length > 1 && !group && qualified) return clarify(candidates, focus);
  return {kind:"review", ids:candidates.map(d=>d.id), limited:qualified, focus};
}

function comparisonSides(part: string, docs: readonly ReviewDocument[]) {
  const match = /^(?:сравни(?:те)?|сопоставь(?:те)?|сверь(?:те)?)\s+(.+)$/u.exec(normalize(part));
  if (!match) return;
  const operands = match[1];
  const recognized = (side: string) => docTypes(side).size > 0 || filenameToken.test(side) || /(?:^|\s)(?:файл|документ)(?:ом|е)?\s/u.test(side) ||
    docs.some(doc => includesName(side, normalize(doc.file_name))) || /^(?:его|ее|этот файл|эту выписку)$/u.test(side);
  for (const delimiter of operands.matchAll(/\s+(?:и|с|со)\s+/gu)) {
    const left = operands.slice(0, delimiter.index);
    const right = operands.slice(delimiter.index + delimiter[0].length);
    if ((left.match(/[«»“”"]/gu)?.length ?? 0) % 2 === 0 && recognized(left) && recognized(right)) return [left, right];
  }
}

export function selectReviewDocuments(parts: readonly string[], docs: readonly ReviewDocument[], previous?: DocumentSelection): DocumentSelection {
  const selections = parts.flatMap(part => {
    const sides = comparisonSides(part, docs);
    if (!sides) return [selectDocuments(part, docs, previous)];
    return sides.map(side => {
      const selector = "проверь " + side;
      if (/^(?:его|ее|этот файл|эту выписку)$/u.test(side) && !previous) {
        return clarify(docs, "compare", "Укажите файл для сравнения.");
      }
      const result = selectDocuments(selector, docs, previous);
      return result.kind === "missing" ? result : { ...result, focus: "compare" as const };
    });
  });
  if (previous?.kind === "clarify" && previous.pending && parts.some(part => isDocumentContinuation(part, previous, docs))) {
    selections.push(...previous.pending);
  }
  const missing = selections.find(selection => selection.kind === "missing");
  if (missing) return missing;
  const active = selections.filter(selection => selection.kind !== "missing");
  if (active.some(selection => selection.ids.some(id => !docs.some(doc => doc.id === id)))) {
    return { kind: "missing", message: "Состав доступных вложений изменился. Уточните название файла." };
  }
  const unresolved = active.find(selection => selection.kind === "clarify");
  if (unresolved) {
    const pending = active.filter(selection => selection !== unresolved);
    return pending.length ? { ...unresolved, pending } : unresolved;
  }
  const resolved = selections.filter(selection => selection.kind === "review");
  const ids = new Set(resolved.flatMap(selection => selection.ids));
  return {
    kind: "review", ids: docs.filter(doc => ids.has(doc.id)).map(doc => doc.id),
    limited: resolved.every(selection => selection.limited), focus: resolved.find(selection => selection.focus !== "review")?.focus ?? "review",
  };
}
