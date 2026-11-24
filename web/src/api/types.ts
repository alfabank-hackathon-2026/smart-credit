import type { components as Auth } from "./generated/auth";
import type { components as Client } from "./generated/client";
import type { components as Bank } from "./generated/bank";
import type { components as Assessment } from "./generated/assessment";

type C = Client["schemas"];
type B = Bank["schemas"];

export type AccessToken = Auth["schemas"]["AccessTokenResponse"];
export type CurrentUser = Auth["schemas"]["CurrentUser"];
// The agent account exists in the in-browser demo while the server contract is being agreed.
export type SessionUser = Omit<CurrentUser, "role"> & { role: CurrentUser["role"] | "AGENT" };

export type Money = C["Money"];
export type SignedMoney = C["SignedMoney"];
export type Problem = C["Problem"];
export type PurposeTag = C["PurposeTag"];
export type DocumentType = C["DocumentType"];
export type ClientStatus = C["ClientStatus"];
export type BankStatus = B["BankCase"]["status"];
export type CompanyProfile = C["CompanyProfile"];
export type VersionedCompany = C["VersionedCompany"];
export type Product = C["Product"];
export type DocumentMetadata = C["DocumentMetadata"];
export type InfoRequest = C["InfoRequest"];
export type InfoField = C["InfoField"];
export type Offer = C["Offer"];
export type ClientApplication = C["ClientApplication"];
export type ApplicationForm = C["ApplicationForm"];
export type ApplicationFormPatch = C["ApplicationFormPatch"];
export type ApplicationListItem = C["ApplicationListItem"];
export type ApplicationPage = C["ApplicationPage"];
export type ProvideInfoRequest = C["ProvideInfoRequest"];
export type TimelineEntry = C["TimelineEntry"];
export type ClientAction = ClientApplication["allowed_actions"][number];

export type BankCase = B["BankCase"];
export type CaseListItem = B["CaseListItem"];
export type CasePage = B["CasePage"];
export type Checks = B["Checks"];
export type ScoreResult = B["ScoreResult"];
export type ScoreReason = B["ScoreReason"];
export type AnalystDecisionRequest = B["AnalystDecisionRequest"];
export type AuditEntry = B["AuditEntry"];
export type AuditPage = B["AuditPage"];
export type CaseSummary = { text: string; source: "assistant" | "template" };

type C2 = Client["schemas"];
export type LegalForm = C2["LegalForm"];
export type TaxRegime = C2["TaxRegime"];
export type TaxPeriod = C2["TaxPeriod"];
export type Requirement = C2["Requirement"];
export type RequirementsPlan = C2["RequirementsPlan"];

type A = Assessment["schemas"];
export type AssessmentSubmission = A["Submission"];
export type AssessmentPreferences = A["Preferences"];
export type AssessmentInputEnvelope = A["AssessmentInputEnvelope"];
export type ClientAssessment = A["ClientAssessment"];
export type PublicResult = A["PublicResult"];
export type BankAssessment = A["BankAssessment"];
export type AssessmentResult = A["Result"];
export type Candidate = A["Candidate"];
export type CashMonth = A["CashMonth"];
export type HistoricalCashMonth = A["HistoricalCashMonth"];
export type FinancialSnapshot = A["FinancialSnapshot"];
export type AssessmentFactor = A["Factor"];
export type AssessmentIssue = A["Issue"];
export type AssessmentChange = A["Change"];
export type CheckSource = A["Source"];
export type HelpContext = A["HelpContext"];
export type HelpResponse = A["HelpResponse"];
export type HelpSelectionRequest = A["SelectionRequest"];
