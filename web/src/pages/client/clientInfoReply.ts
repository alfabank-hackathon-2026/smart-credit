import type { CompanyProfile } from "../../api/types";

const companyFields = {
  "company.legal_form": "legal_form",
  "company.tax_periods": "tax_periods",
  "company.financial_period": "financial_period",
  "company.financial_basis": "financial_basis",
  "company.obligations_as_of": "obligations_as_of",
} as const;

type CompanyReplyField = keyof typeof companyFields;

export function isCompanyReplyField(path: string | undefined): path is CompanyReplyField {
  return !!path && Object.hasOwn(companyFields, path);
}

export function mergeRequestedProfile(snapshot: CompanyProfile, profile: CompanyProfile, requested: CompanyReplyField[]) {
  const company = { ...snapshot };
  const missing: CompanyReplyField[] = [];
  for (const path of requested) {
    const field = companyFields[path];
    const value = profile[field];
    if (value == null || value === "" || (Array.isArray(value) && value.length === 0)) {
      missing.push(path);
    } else {
      Object.assign(company, { [field]: value, profile_schema_version: profile.profile_schema_version });
    }
  }
  return { company, missing };
}
