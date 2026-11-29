import { assessmentApi, clientApi } from "../api/http";
import { ApiError, call } from "../api/problem";
import type { CurrentUser } from "../api/types";
import { demoProfile } from "../lib/demoCompanies";
import { etag, uuid } from "../lib/util";
import { scenarioDocument, scenarioInput, type DemoCompany } from "./applicationData";

export function applicationAttempt(company: DemoCompany) {
  return { company, key: uuid(), now: new Date(), uploads: new Map<string, string>(), applicationId: "" };
}

export async function prepareApplication(user: CurrentUser, attempt: ReturnType<typeof applicationAttempt>) {
  const { company, now } = attempt;
  if (user.role !== "CLIENT" || !user.can_submit || user.email !== company.email || user.organization?.inn !== company.inn) {
    throw new ApiError(403, "Войдите в учётную запись выбранной учебной компании.");
  }
  const profile = demoProfile(company, now);
  try {
    await call(clientApi.GET("/client/company"));
  } catch (error) {
    if (!(error instanceof ApiError) || error.status !== 404) throw error;
    await call(clientApi.PUT("/client/company", { body: profile }));
  }
  if (!attempt.applicationId) {
    const products = await call(clientApi.GET("/client/products"));
    const product = products.items.find(p => p.code === "SME_CASHFLOW_V2");
    if (!product) throw new ApiError(422, "В каталоге нет продукта для оценки денежного потока. Проверьте подготовку стенда.");
    const draft = await call(clientApi.POST("/client/applications", {
      params: { header: { "Idempotency-Key": attempt.key } }, body: { product_id: product.id },
    }));
    attempt.applicationId = draft.id;
  }
  const params = { path: { application_id: attempt.applicationId } };
  let draft = await call(clientApi.GET("/client/applications/{application_id}", { params }));
  if (draft.status !== "DRAFT") return "/cabinet/applications/" + draft.id;
  draft = await call(clientApi.PATCH("/client/applications/{application_id}", {
    params: { ...params, header: { "If-Match": etag(draft.version) } },
    headers: { "Content-Type": "application/merge-patch+json" },
    body: {
      company: profile, amount: { amount_kopecks: company.suggested_amount_kopecks, currency: "RUB" },
      term_months: company.suggested_term_months, purpose: "WORKING_CAPITAL",
      purpose_description: "Закупка материалов и пополнение оборотных средств",
    },
  }));
  for (const requirement of draft.requirements_plan?.items ?? []) {
    // Leave the patent absent so the ordinary bank validation requests it.
    if (requirement.kind !== "DOCUMENT" || requirement.required_at === "ON_REQUEST" ||
        requirement.status === "PROVIDED" || requirement.code === "PATENT_RIGHT") continue;
    const document = await scenarioDocument(company, requirement);
    let key = attempt.uploads.get(requirement.id);
    if (!key) attempt.uploads.set(requirement.id, key = uuid());
    await call(clientApi.POST("/client/applications/{application_id}/documents", {
      params: { ...params, header: { "Idempotency-Key": key } },
      body: { document_type: document.type, file: "" },
      bodySerializer: () => {
        const data = new FormData();
        data.append("document_type", document.type);
        data.append("requirement_id", requirement.id);
        if (requirement.period) {
          data.append("coverage_from", requirement.period.from);
          data.append("coverage_to", requirement.period.to);
        }
        data.append("file", new File([document.text], document.name, { type: "text/plain" }));
        return data;
      },
    }));
  }
  const current = await call(assessmentApi.GET("/client/applications/{application_id}/assessment-input", { params }));
  await call(assessmentApi.PUT("/client/applications/{application_id}/assessment-input", {
    params: { ...params, header: { "If-Match": etag(current.version) } }, body: scenarioInput(company, now),
  }));
  return "/cabinet/applications/" + draft.id;
}
