import type { BankCase } from "../../api/types";
import { date } from "../../lib/format";
import { obligationsDateRange, reportingPeriodLabel } from "../../lib/companyDates";
import type { DocumentRequestDraft } from "../../assistant/documentReviewRequest";

export function profileClarification(kase: BankCase) {
  const plan = kase.requirements_plan;
  const codes = plan ? (plan.route === "MANUAL_REVIEW" ? plan.reason_codes : []) : kase.triggered_rules ?? [];
  const messages: string[] = [];
  const paths = new Set<string>();
  function ask(message: string, ...fields: string[]) {
    messages.push(message);
    for (const field of fields) paths.add("company." + field);
  }
  if (codes.includes("FINANCIAL_PERIOD_UNSUPPORTED")) {
    ask(`Укажите в профиле компании отчётный период ${reportingPeriodLabel(plan?.reference_date)}. В ответе укажите выручку и прибыль за этот период.`, "financial_period", "revenue_12m", "profit_12m");
  }
  if (codes.includes("DEBT_DATE_STALE")) {
    const range = obligationsDateRange(plan?.reference_date);
    const asOf = range ? ` в пределах с ${date(range.from)} по ${date(range.to)}` : "";
    ask(`Укажите в профиле дату сведений о долгах${asOf}. В ответе укажите остаток кредитных обязательств на эту дату.`, "obligations_as_of", "obligations");
  }
  if (codes.some(code => ["TAX_HISTORY_INCOMPLETE", "TAX_REGIME_REQUIRES_REVIEW", "UNSUPPORTED_TAX_COMBINATION", "INVALID_TAX_PERIOD"].includes(code))) {
    ask("Проверьте в профиле налоговые режимы и даты их действия. Подтвердите фактические сведения для проверки аналитиком.", "tax_periods");
  }
  if (codes.includes("FINANCIAL_BASIS_UNSUPPORTED")) {
    ask("Уточните в профиле, на каких документах основаны финансовые показатели.", "financial_basis");
  }
  if (codes.includes("LEGAL_FORM_INN_MISMATCH")) {
    ask("Сверьте организационную форму компании с её ИНН.", "legal_form");
  }
  const matching = plan?.items.filter(item => item.kind === "FIELD" && paths.has(item.field_path ?? "")) ?? [];
  const complete = [...paths].every(path => matching.some(item => item.field_path === path));
  const draft: DocumentRequestDraft | null = messages.length && complete ? {
    applicationId: kase.id, version: kase.version, requirementIds: matching.map(item => item.id),
    documentTypes: [], message: messages.join("\n"),
  } : null;
  const label = codes.length === 1 && codes[0] === "FINANCIAL_PERIOD_UNSUPPORTED" ? "Запросить уточнение периода" : "Запросить уточнения у клиента";
  return { paths, codes, label, draft };
}
