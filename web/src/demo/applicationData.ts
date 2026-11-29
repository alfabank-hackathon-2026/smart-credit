import manifest from "../../../demo/jury-documents/manifest.json";
import type { AssessmentSubmission, DocumentType, Requirement } from "../api/types";
import { ApiError } from "../api/problem";
import { demoCompanies } from "../lib/demoCompanies";

export type DemoCompany = (typeof demoCompanies)[number];
const documents = import.meta.glob<string>("../../../demo/jury-documents/[0-9]*/*.txt", { query: "?raw", import: "default" });

function month(now: Date, offset: number) {
  return new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + offset, 1)).toISOString().slice(0, 7);
}

export function scenarioInput(company: DemoCompany, now: Date): AssessmentSubmission {
  const receipts = company.monthly_receipts_kopecks;
  const variable = receipts - Math.trunc(receipts * company.margin_bps / 10000) - 25000000;
  const provenance = { source_ref: "synthetic-company:" + company.inn, observed_at: now.toISOString(), quality: "DECLARED" as const, is_mock: true };
  let balance = company.debt_kopecks;
  const debt_payments = Array.from({ length: balance > 0 ? 24 : 0 }, (_, index) => {
    const principal = Math.trunc(balance / (24 - index));
    const interest = Math.trunc(balance * 150 / 10000);
    balance -= principal;
    return { obligation_id: "demo-existing", period: month(now, index + 1), amount_kopecks: principal + interest };
  });
  return {
    schema_version: 1,
    preferences: { priority: "KEEP_AMOUNT", minimum_useful_amount_kopecks: 100000000, max_term_months: 36 },
    financials: {
      currency: "RUB", provenance, initial_cash_kopecks: company.initial_cash_kopecks,
      largest_customer_share_bps: company.largest_customer_share_bps,
      debt_schedule_known: true, debt_schedule_through: month(now, 120), debt_payments,
      months: Array.from({ length: 12 }, (_, index) => ({
        period: month(now, index - 12), operating_receipts_kopecks: receipts,
        variable_costs_kopecks: variable, fixed_costs_kopecks: 15000000, taxes_kopecks: 6000000,
        maintenance_capex_kopecks: 2000000, owner_drawings_kopecks: 2000000, provenance,
      })),
    },
  };
}

export async function scenarioDocument(company: DemoCompany, requirement: Pick<Requirement, "code" | "accepted_document_types" | "period">) {
  const scenario = manifest.scenarios.find(s => s.inn === company.inn && !s.extension);
  const candidates = manifest.documents.filter(d => d.scenario === scenario?.folder &&
    requirement.accepted_document_types.includes(d.document_type as DocumentType));
  const entry = candidates.find(d => d.requirement_code === requirement.code) ?? candidates[0];
  const path = entry?.files.find(path => path.endsWith(".txt"));
  const load = path && documents["../../../demo/jury-documents/" + path];
  if (!load) throw new ApiError(422, "Для требования «" + requirement.code + "» нет учебного документа. Приложите его в черновике вручную.");
  let text = await load();
  if (requirement.period) {
    const [oldYear, oldMonth] = entry.coverage_from.split("-").map(Number);
    const [year, currentMonth] = requirement.period.from.split("-").map(Number);
    const delta = (year - oldYear) * 12 + currentMonth - oldMonth;
    const period = requirement.period;
    // Rebase operation dates and monthly rows together with the coverage header.
    text = text.replace(/\b(\d{4})-(\d{2})(?:-(\d{2}))?\b/g, (date, y: string, m: string, d?: string) => {
      if (date === entry.coverage_from) return period.from;
      if (date === entry.coverage_to) return period.to;
      const start = new Date(Date.UTC(Number(y), Number(m) - 1 + delta, 1));
      if (!d) return start.toISOString().slice(0, 7);
      const lastDay = new Date(Date.UTC(start.getUTCFullYear(), start.getUTCMonth() + 1, 0)).getUTCDate();
      start.setUTCDate(Math.min(Number(d), lastDay));
      return start.toISOString().slice(0, 10);
    });
  }
  return { type: entry.document_type as DocumentType, name: path!.split("/").at(-1)!, text };
}
