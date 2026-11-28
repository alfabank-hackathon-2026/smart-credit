import { declinesDocumentReading, isDocumentReviewQuestion } from "./documentReviewRequest.ts";

const statusQuestions = new Set([
  "какой статус", "какой текущий статус", "какой статус заявки", "статус заявки", "статус",
  "какой текущий статус заявки", "какой у заявки статус", "какой сейчас статус заявки",
  "на каком этапе заявка", "на каком этапе моя заявка", "где сейчас заявка", "что со статусом заявки",
  "почему не меняется статус", "почему статус заявки не меняется", "почему заявка зависла", "почему заявка еще на рассмотрении",
  "почему заявка застряла", "почему застряла заявка", "почему зависла заявка", "почему моя заявка застряла", "почему моя заявка зависла",
  "почему статус не меняется", "почему заявка не движется",
  "почему заявка стоит", "почему так долго",
]);

export function isStatusQuestion(text: string) {
  const q = text.trim().toLowerCase().replaceAll("ё", "е").replace(/\s+/gu, " ").replace(/[?.!]+$/u, "").trim()
    .replace(/^(?:(?:подскажи(?:те)?|пожалуйста)[, ]+)+/u, "").replace(/[, ]+пожалуйста$/u, "");
  return statusQuestions.has(q);
}

// Keep a noun list such as "проверь выписку и договор" together.
const clauseBoundary = /(?:[!?;]+\s*|(?:,\s*|\s+)(?:а также|а потом|а затем|затем|потом|но|и|а)\s+|[.,]\s+)(?=(?:не\s+|как|где|когда|почему|зачем|что|чего|чем|сколько|кто|статус|посчитай|рассчитай|объясни|поясни|расскажи|назови|скажи|покажи|проверь|проверить|прочти|прочитай|сравни|сверь|разбер|подготовь|составь|подскажи|перейди|открой|уточни|найди|выведи|оцени|подпиши|отправь|отмени|закажи|зарегистрируй|одобри|придумай|пришли|помоги|можно|есть\s+ли))/iu;

export function planQuestion(text: string, canReview: boolean, canGuide: (part: string) => boolean, enabled = true,
  isContinuation: (part: string) => boolean = () => false) {
  if (!enabled) {
    const legacyMissing = /документ/iu.test(text) && /каких.*не хватает|недостающ/iu.test(text) && !declinesDocumentReading(text);
    const documents = canReview && !declinesDocumentReading(text) && (isDocumentReviewQuestion(text) || legacyMissing || isContinuation(text));
    return { documents, documentParts: documents ? [text] : [], guidance: !documents && canGuide(text), remaining: "", skipped: false };
  }
  const parts = text.trim().split(clauseBoundary).map(part => part.trim()).filter(Boolean);
  const declined = parts.some(declinesDocumentReading);
  let skipped = false;
  const documentParts: string[] = [];
  let guidance = false;
  const remaining: string[] = [];
  for (const part of parts) {
    if (declined && /^(?:пожалуйста[, ]+)?(?:не |без )/iu.test(part) && declinesDocumentReading(part)) {
      skipped = true;
      continue;
    }
    if (!declined && canReview && (isDocumentReviewQuestion(part) || isContinuation(part))) documentParts.push(part);
    else if (canGuide(part)) guidance = true;
    else remaining.push(part);
  }
  const documents = documentParts.length > 0;
  const statement = documentParts.some(part => /выписк/iu.test(part)) &&
    !documentParts.some(part => /декларац|отч[её]т|справк|договор|баланс|план/iu.test(part));
  const remote = remaining.filter((part, index) => index === remaining.length - 1 || !/^(?:скажи|скажите|подскажи|подскажите)$/iu.test(part)).map(part => statement && /^(?:объясни|поясни)(?:те)? (?:это )?правило[?.!]*$/iu.test(part)
    ? part.replace(/[?.!]+$/u, "") + " по выписке" : part);
  return { documents, documentParts, guidance, ...(skipped && { skipped }), remaining: remote.join("? ") };
}
