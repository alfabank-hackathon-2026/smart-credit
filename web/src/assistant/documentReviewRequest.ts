import type { BankCase, ClientApplication, Requirement } from "../api/types";
import type { DocumentReviewContext } from "./documentReview";
import { replyDocuments } from "../lib/applicationValidation.ts";
import { documentLabel } from "../lib/labels.ts";

export interface DocumentRequestDraft {
  applicationId: string;
  version: number;
  message: string;
  requirementIds: string[];
  documentTypes: string[];
}

export function declinesDocumentReading(text: string): boolean {
  const q = text.toLocaleLowerCase("ru").replaceAll("ё", "е");
  const file = /файл|документ|выписк|вложени|прикреплен|приложени/u;
  return file.test(q) && (/(?:не\s+(?:(?:надо|нужно|следует)\s+)?(?:провер|чита|прочит|разбир|анализир|сравни|открыва|скачива|обраща)|без\s+(?:чтения|открытия|проверки|разбора|файл|документ|выписк))/u.test(q));
}

export function isDocumentReviewQuestion(text: string): boolean {
  const q = text.toLocaleLowerCase("ru").replaceAll("ё", "е");
  const mentionsDocument = /документ|файл|вложени|выписк|декларац|отчет|справк|таблиц|договор|приложенн|прикрепленн/.test(q);
  if (!mentionsDocument) return false;
  const aboutInterface = /(?:как|куда|где)\s+(?:мне\s+)?(?:загруз|прилож|прикреп|скача|откры|посмотр|провер|сравни|проанализир)|(?:зачем|почему)\s+(?:нуж|запраш)|как\s+(?:работает|проходит|устроена)\s+проверка/.test(q);
  const declined = declinesDocumentReading(q);
  if (aboutInterface || declined) return false;
  const analysis = /проверь|проверить|провери(?:шь|те)|проверка|свер[ьи]|сверить|сравн|сопостав|разбер|разбор|разобра|распарс|проанализ|анализиру|анализ\s|прочита|прочти|извле[кч]|распозна|посмотри/.test(q);
  const formComparison = /анкет|в форме|форму|формой|заявленн/.test(q) && /выписк|отчет|декларац|баланс/.test(q) &&
    /расхожд|расходи|расходят|несоответств|противореч|не совпад|не сход|сравн|сопостав|свер/.test(q);
  const asksToReadFile = /(?:проверь(?:те)?|прочти(?:те)?|прочитай(?:те)?|разбери(?:те)?)\s+(?:(?:эту|этот|прикрепленн\S*|загруженн\S*|банковск\S*)\s+)*(?:выписк|файл|документ|отчет|декларац)/u.test(q);
  if (formComparison && !asksToReadFile) return false;
  const asksAboutContent = /что\s+в\s+(?:этом\s+|этой\s+|мо[йе]й?\s+)?(?:файл|документ|выписк)|что\s+(?:написано|указано)\s+в|ошибк|расхожд|несоответств|корректн|не\s+так|все\s+ли\s+верно/.test(q);
  const draft = /(?:подготовь|составь)\s+.*запрос/.test(q);
  return analysis || asksAboutContent || draft;
}

export function documentReviewContext(record: ClientApplication | BankCase): DocumentReviewContext {
  const form = "application" in record ? record.application : { ...record.draft_fields, ...record.form };
  const active = record.status === "NEEDS_INFO" ? record.info_request : undefined;
  const activeIds = (active?.requirements ?? []).map(item => item.id);
  let requirements: DocumentReviewContext["requirements"];
  if (record.requirements_plan || active?.requirements?.length) {
    const items = new Map<string, Requirement & { excluded_document_ids?: string[] }>((record.requirements_plan?.items ?? []).map(item => [item.id, item]));
    for (const item of active?.requirements ?? []) {
      if (item.kind === "DOCUMENT") {
        const supplied = replyDocuments(item, record.documents);
        const acceptedIds = supplied.map(doc => doc.id);
        const previous = item.status === "PROVIDED" ? record.documents.filter(doc =>
          item.document_ids.includes(doc.id) || (doc.requirement_id === item.id && !acceptedIds.includes(doc.id))) : [];
        items.set(item.id, {
          ...item, document_ids: acceptedIds, excluded_document_ids: previous.map(doc => doc.id),
          status: acceptedIds.length ? "PROVIDED" : "MISSING",
        });
      }
    }
    requirements = [...items.values()].filter(item => item.required_at !== "ASSESSMENT" || activeIds.includes(item.id) || record.status !== "DRAFT");
  } else {
    const productTypes = "product_snapshot" in record ? record.product_snapshot?.required_document_types ?? [] : [];
    requirements = [...new Set([...productTypes, ...(active?.required_document_types ?? [])])].map(type => {
      const docs = record.documents.filter(doc => doc.document_type === type);
      return { id: type, kind: "DOCUMENT", label: documentLabel[type], status: docs.length ? "PROVIDED" : "MISSING", required_at: "SUBMIT", accepted_document_types: [type], document_ids: docs.map(doc => doc.id) };
    });
  }
  return {
    inn: record.company.inn, companyName: record.company.name,
    amountKopecks: form.amount?.amount_kopecks, termMonths: form.term_months, purpose: form.purpose,
    financialBasis: record.company.financial_basis, financialPeriod: record.company.financial_period,
    revenueKopecks: record.company.revenue_12m?.amount_kopecks, profitKopecks: record.company.profit_12m?.amount_kopecks,
    requirements, activeRequirementIds: activeIds,
  };
}
