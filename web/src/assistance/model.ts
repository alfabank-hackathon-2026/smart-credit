import type { components } from "../api/generated/assistance-common";
import type { ApplicationForm, ClientStatus, DocumentMetadata, DocumentType, InfoField, Product, PurposeTag } from "../api/types";

export const AGENT_CAPACITY = 5;
export const ASSISTANCE_CONSENT_VERSION = 1;
export const ASSIGNMENT_WINDOW_MS = 5 * 60_000;

export type NeedFields = components["schemas"]["CreateNeed"];
export type AssistanceStage = "QUEUED" | "OFFERED" | "PENDING_ACTIVATION" | "ACTIVE" | "DECLINED" | "EXPIRED" | "CLOSED";
export type CloseReason = "CLIENT_CANCELLED" | "DRAFT_DELETED" | "NEED_COMPLETED" | "APPLICATION_TERMINAL";
export type HistoryEntry = { at: string; text: string };
export type CoinEntry = HistoryEntry & {
  amount: number;
  applicationId?: string;
  assistanceId?: string;
  stage?: "SUBMISSION" | "TERMINAL";
};

export type PackagePatch = {
  amountKopecks?: number;
  termMonths?: number;
  purpose?: PurposeTag;
  purposeDescription?: string;
  revenueKopecks?: number;
  profitKopecks?: number;
  obligationsKopecks?: number;
};

export type AssistanceApplication = {
  id: string;
  productId: string;
  productName: string;
  version: number;
  status: ClientStatus;
  publicReason?: string;
  form?: ApplicationForm | null;
  documents: DocumentMetadata[];
  documentTypes: DocumentType[];
  preferences?: Pick<NeedFields, "max_payment_kopecks" | "minimum_useful_amount_kopecks">;
  profile?: Pick<PackagePatch, "revenueKopecks" | "profitKopecks" | "obligationsKopecks">;
  infoRequest?: { id: string; message: string; documentTypes: DocumentType[]; fields: InfoField[] };
};

export type ProductMatch = { product: Product; limitation?: string };
export type RecommendationInput = {
  needVersion: number;
  kind: "PRODUCTS" | "NO_MATCH";
  productIds: string[];
  productVersions?: Record<string, number>;
  selectedProductId?: string;
  reason: string;
};
export type Recommendation = Pick<RecommendationInput, "kind" | "reason" | "selectedProductId"> & {
  version: number;
  status: "AWAITING_CLIENT" | "ACCEPTED" | "REJECTED" | "STALE" | "CANCELLED";
  options: ProductMatch[];
  comment?: string;
};
export type ProductChoice = { productId: string; move?: boolean } | { comment: string };

export type ChangeSet = {
  version: number;
  applicationVersion: number;
  context: "SUBMISSION" | "INFO_RESPONSE";
  requestId?: string;
  status: "DRAFT" | "AWAITING_CLIENT" | "APPLIED" | "REJECTED" | "STALE" | "CANCELLED";
  patch: PackagePatch;
  before: PackagePatch;
  documents: DocumentMetadata[];
  comment?: string;
  appliedAction?: Exclude<PackageReview, "return">;
};
export type PackageReview = "apply" | "submit" | "answer" | "return";

export type AssistanceCase = {
  id: string;
  orgId: string;
  company: string;
  agentName?: string;
  need: NeedFields;
  needVersion: number;
  stage: AssistanceStage;
  expiresAt?: string;
  closeReason?: CloseReason;
  application?: AssistanceApplication;
  recommendation?: Recommendation;
  changeSet?: ChangeSet;
  history: HistoryEntry[];
  coins: CoinEntry[];
};

export type BankAttribution = {
  channel: "DIRECT" | "AGENT";
  agentName?: string;
  history: HistoryEntry[];
};
