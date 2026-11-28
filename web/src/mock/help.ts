import type { BankCase, ClientApplication, HelpSelectionRequest } from "../api/types";
import { bankStatusLabel, documentLabel } from "../lib/labels";
import { money, rate } from "../lib/format";
import questionPolicy from "../../../pkg/assistanthelp/question-policy.json";

const restricted = [...questionPolicy.deny, ...questionPolicy.clarify].map(pattern => new RegExp(pattern, "iu"));

// The offline demo has no inference service. Use the same role-projected record as its case page.
export function demoHelp(record: ClientApplication | BankCase, request: HelpSelectionRequest) {
  const question = (request.question ?? "").toLocaleLowerCase("ru").replaceAll("ё", "е").trim();
  const answers: string[] = [];
  const analyst = "application" in record;
  const topics = "Я могу помочь с заявкой, документами и предложением банка. Что вас интересует?";
  const parts = question.split(/[?!;]+|(?:,\s*|\s+)(?:и|а)\s+(?=как|где|что|сколько|почему|когда)/u).filter(part => part.trim());
  for (const part of parts) {
    const count = answers.length;
    if (/статус|этап|обзор|резюме|делать дальше|следующий шаг|с заявкой/u.test(part)) {
      answers.push(analyst ? `Статус дела — ${bankStatusLabel[record.status]}.` : `${record.stage_label}. ${record.next_action}`);
    }
    if (analyst && /обзор|резюме|оценк.*риск/u.test(part)) {
      answers.push(`${record.company.name} запрашивает ${money(record.application.amount)} на ${record.application.term_months} мес. по продукту «${record.product_name}».`);
      if (record.score) answers.push(`Оценка риска — ${record.score.grade}, ${record.score.score} баллов.`);
      if (record.triggered_rules?.length) answers.push(`Сработавшие правила: ${record.triggered_rules.join(", ")}.`);
    }
    if (/предлож|оферт|одобр|сумм|ставк|срок кредит/u.test(part)) {
      const offer = record.offer;
      if (/запроси|запрош|просит|заявлен/u.test(part)) {
        const amount = analyst ? record.application.amount : record.form?.amount;
        answers.push(amount ? `Запрошенная сумма — ${money(amount)}.` : "В заявке пока не указана сумма.");
      } else {
        answers.push(offer && ["OFFER_AVAILABLE", "OFFER", "COUNTER_OFFER"].includes(record.status) && Date.parse(offer.expires_at) > Date.now()
          ? `Банк предложил ${money(offer.amount)} на ${offer.term_months} мес. под ${rate(offer.rate_bps)} годовых.` : "В заявке сейчас нет действующего предложения банка.");
      }
    }
    if (/документ|выписк|файл|требован/u.test(part)) {
      const needed = record.info_request?.required_document_types ?? [];
      const required = [...(record.info_request?.requirements ?? []).filter(r => r.status === "MISSING" && r.kind === "DOCUMENT").map(r => r.label),
        ...needed.map(t => documentLabel[t])];
      answers.push(required.length ? `Банк запрашивает: ${[...new Set(required)].join(", ")}.` : "Открытых запросов банка на документы в карточке нет.");
    }
    if (record.public_reason && /почему|причин|решени/u.test(part)) answers.push(record.public_reason);
    if (answers.length === count) answers.push(topics);
  }
  const items = (restricted.some(pattern => pattern.test(question)) || !answers.length ? [topics] : [...new Set(answers)])
    .map((text, i) => ({ statement_id: "demo-" + i, text }));
  return { source: "RESPONSE_SOURCE_TEMPLATE", blocks: [{ kind: "BLOCK_KIND_DETAILS", items }] };
}
