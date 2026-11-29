import { command, type CommandHistory } from "./command";
import { renderPage } from "./payoutDocument";
import type { DemoSettlement } from "./settlements";
import { openLoan, loanCommand, type DemoLoan } from "./servicing";
import { demoHelp } from "./help";
import type {
  AnalystDecisionRequest,
  AuditEntry,
  BankCase,
  BankStatus,
  ClientApplication,
  ClientStatus,
  CompanyProfile,
  DocumentMetadata,
  DocumentType,
  Offer,
  Product,
  ScoreResult,
  CurrentUser,
  TimelineEntry,
} from "../api/types";
import { clientStatusLabel } from "../lib/labels";
import {
  BANK_DECISION_COMMENT_MAX, BANK_PUBLIC_REASON_MAX, CANCEL_REASON_MAX, INFO_REQUEST_MESSAGE_MAX,
  PURPOSE_DESCRIPTION_MAX, isBoundedText, validateInfoValue, validatePurposeDescription,
} from "../lib/applicationValidation";
import { uuid } from "../lib/util";
import { hasLegacyFinancials, hasProfileV2Fields, type FinancialCompany } from "../lib/profileCompatibility";
import { ApiError } from "../api/problem";
import type { AssistanceApplication, ChangeSet, NeedFields, PackageReview } from "../assistance/model";
import { submitProblems } from "../assistance/rules";
import { documentFileName, documentUploadError } from "../assistance/documentUpload";
import { createAssistanceCommands, type StoredAssistance } from "./assistance";

import { activeScenario, demoBase, demoCachePrefix, isPartnerScenario, scenarioAccount, type Scenario, type Participant } from "../demo/scenarios";
import { openCase, prospect, setOptions, linkCase, requestItem, partnerRequest, type PartnerDemoCase } from "./partner";
import type { components as PartnerComponents } from "../api/generated/partner-common";
import { addDemoRevision, advanceDemoReview, bankReview, demoCounterofferAssessment, demoCreditTerms, demoReviewRequest, routeReview,
  submitDemoDecision, type DemoCounteroffer } from "./counteroffer";

const STEP_MS = 1500;
const KEY = activeScenario ? "scenario-state:" + activeScenario.id : "smart-credit-mock-v1";
// Scenario data is shared between tabs; the selected actor belongs to each tab.
const sessionKey = KEY + ":session";
const storage = () => localStorage;



type User = CurrentUser & { password: string; orgId?: string };

const ORG = {
  bakery: "20000000-0000-4000-8000-0000000000a1",
  warehouse: "20000000-0000-4000-8000-0000000000a2",
  service: "20000000-0000-4000-8000-0000000000a3",
  workshop: "20000000-0000-4000-8000-0000000000a4",
  closing: "20000000-0000-4000-8000-0000000000a5",
};

function client(id: string, email: string, full_name: string, orgId: string, inn: string, name: string): User {
  return { id, email, full_name, role: "CLIENT", can_submit: true, password: "demo", orgId, organization: { id: orgId, inn, name } };
}

const users: User[] = [
  client("30000000-0000-4000-8000-0000000000a1", "bakery@demo.local", "Ирина Тестовая", ORG.bakery, "7707083893", "ООО «Северная пекарня»"),
  client("30000000-0000-4000-8000-0000000000a2", "warehouse@demo.local", "Алексей Тестовый", ORG.warehouse, "7810755500", "ООО «Балтийский склад»"),
  client("30000000-0000-4000-8000-0000000000a3", "service@demo.local", "Мария Тестовая", ORG.service, "5401010012", "ООО «Сибирский сервис»"),
  client("30000000-0000-4000-8000-0000000000a4", "workshop@demo.local", "Павел Тестовый", ORG.workshop, "6671160003", "ООО «Уральская мастерская»"),
  client("30000000-0000-4000-8000-0000000000a5", "closing@demo.local", "Олег Тестовый", ORG.closing, "1111111117", "ООО «Закрытие»"),
  { ...client("30000000-0000-4000-8000-0000000000a6", "viewer@demo.local", "Мария Бухгалтер", ORG.service, "5401010012", "ООО «Сибирский сервис»"), can_submit: false },
  { id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaad", email: "admin@demo.local", full_name: "Администратор банка", role: "ADMIN", can_submit: false, password: "demo", organization: null },
  { id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", email: "analyst@demo.local", full_name: "Анна Аналитик", role: "ANALYST", can_submit: false, password: "demo", organization: null },
  { id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaab", email: "agent@demo.local", full_name: "Елена Агент", role: "AGENT", can_submit: false, password: "demo", organization: null },
  { id: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaac", email: "agent2@demo.local", full_name: "Иван Агент", role: "AGENT", can_submit: false, password: "demo", organization: null },
];

const rub = (rubles: number) => ({ amount_kopecks: Math.round(rubles * 100), currency: "RUB" as const });

const PRODUCTS: (Product & { maxShareBps: number; minAgeMonths: number; rates: Record<"A" | "B", number> })[] = [
  {
    id: "11111111-1111-4111-8111-111111111111",
    code: "EXPRESS",
    ...(activeScenario?.id === "line" ? { financing_modes: ["SINGLE", "NON_REVOLVING_LINE"] as Product["financing_modes"] } : {}),
    name: "Экспресс-оборотный",
    description: "Небольшая сумма на текущие расходы: закупки, зарплаты, кассовые разрывы. Решение обычно в день обращения.",
    purpose_tags: ["WORKING_CAPITAL"],
    min_amount: rub(100_000),
    max_amount: rub(2_000_000),
    min_term_months: 3,
    max_term_months: 12,
    indicative_rate_bps: 1900,
    required_document_types: ["BANK_STATEMENT"],
    version: 1,
    maxShareBps: 2500,
    minAgeMonths: 6,
    rates: { A: 1900, B: 2100 },
  },
  {
    id: "22222222-2222-4222-8222-222222222222",
    code: "DEVELOPMENT",
    name: "Кредит на развитие",
    description: "Для оборудования, новой точки или крупного проекта. Срок до трёх лет, нужен бизнес-план.",
    purpose_tags: ["WORKING_CAPITAL", "EQUIPMENT", "EXPANSION", "OTHER"],
    min_amount: rub(500_000),
    max_amount: rub(8_000_000),
    min_term_months: 6,
    max_term_months: 36,
    indicative_rate_bps: 1800,
    required_document_types: ["BANK_STATEMENT", "BUSINESS_PLAN"],
    version: 1,
    maxShareBps: 5000,
    minAgeMonths: 12,
    rates: { A: 1800, B: 2000 },
  },
];

const publicProduct = ({ maxShareBps: _a, minAgeMonths: _b, rates: _c, ...p }: (typeof PRODUCTS)[number]): Product => p;

type Persona = {
  checks: NonNullable<BankCase["checks"]>;
  score: number;
  grade: "A" | "B" | "C" | "D" | "E";
  factors: [number, number, number, number];
  askInfoFirst?: boolean;
};

const personas: Record<string, Persona> = {
  "7707083893": { checks: chk("ACTIVE", "2019-04-15", "10.71", 1_200_000, 0, 0), score: 850, grade: "A", factors: [50, 75, 25, 200] },
  "7810755500": { checks: chk("ACTIVE", "2016-09-20", "52.10", 3_500_000, 1, 12), score: 590, grade: "C", factors: [50, 25, -35, 50] },
  "5401010012": { checks: chk("ACTIVE", "2021-02-10", "43.21", 900_000, 0, 0), score: 720, grade: "B", factors: [25, 0, -5, 200], askInfoFirst: true },
  "6671160003": { checks: chk("ACTIVE", "2018-11-05", "25.62", 2_100_000, 0, 0), score: 760, grade: "B", factors: [50, 25, -15, 200] },
  "1111111117": { checks: chk("LIQUIDATING", "2017-03-01", "47.11", 4_000_000, 3, 95), score: 300, grade: "E", factors: [50, -100, -50, -100] },
};

function chk(company_status: "ACTIVE" | "LIQUIDATING", registered_at: string, okved: string, debt: number, overdue: number, maxDays: number) {
  return { company_status, registered_at, okved, total_debt: rub(debt), overdue_count_12m: overdue, max_overdue_days: maxDays, bureau_error: null };
}

const factorNames = ["business_age", "profit_margin", "bureau_debt_load", "payment_discipline"] as const;
const factorReason: Record<(typeof factorNames)[number], [string, string]> = {
  business_age: ["STABLE_BUSINESS", "SHORT_HISTORY"],
  profit_margin: ["HEALTHY_PROFIT_MARGIN", "LOW_PROFIT_MARGIN"],
  bureau_debt_load: ["MANAGEABLE_BUREAU_DEBT", "HIGH_BUREAU_DEBT"],
  payment_discipline: ["GOOD_PAYMENT_DISCIPLINE", "RECENT_OVERDUE"],
};

function scoreFor(p: Persona): ScoreResult {
  const contributions = factorNames.map((f, i) => ({ factor_name: f, points: p.factors[i], description: "" }));
  const reasons = contributions
    .filter((c) => c.points !== 0)
    .sort((a, b) => Math.abs(b.points) - Math.abs(a.points))
    .slice(0, 3)
    .map((c) => ({
      code: factorReason[c.factor_name][c.points > 0 ? 0 : 1] as ScoreResult["reasons"][number]["code"],
      description: "",
      direction: (c.points > 0 ? "DECREASES_RISK" : "INCREASES_RISK") as "DECREASES_RISK" | "INCREASES_RISK",
      contribution: Math.abs(c.points),
    }));
  return {
    assessment_status: "ASSESSED",
    score: p.score,
    grade: p.grade,
    reasons,
    model_version: "monotone-scorecard-v1",
    feature_schema_version: "borrower-features-v1",
    data_issues: [],
    factor_contributions: contributions,
    baseline_score: 500,
    as_of_date: new Date().toISOString().slice(0, 10),
  };
}

function personaFor(company: FinancialCompany): Persona {
  const known = personas[company.inn];
  if (known) return known;
  const age = monthsSince(company.registered_at);
  const margin = company.revenue_12m.amount_kopecks > 0 ? company.profit_12m.amount_kopecks / company.revenue_12m.amount_kopecks : 0;
  const factors: Persona["factors"] = [age >= 36 ? 50 : age >= 12 ? 25 : -50, margin >= 0.1 ? 75 : margin > 0 ? 0 : -100, company.obligations.amount_kopecks > company.revenue_12m.amount_kopecks / 2 ? -50 : 25, 150];
  const score = Math.max(0, Math.min(1000, 500 + factors.reduce((a, b) => a + b, 0)));
  const grade = score >= 800 ? "A" : score >= 650 ? "B" : score >= 500 ? "C" : score >= 350 ? "D" : "E";
  return { checks: chk("ACTIVE", company.registered_at, company.okved, company.obligations.amount_kopecks / 100, 0, 0), score, grade, factors };
}

function monthsSince(isoDate: string): number {
  const d = new Date(isoDate);
  const now = new Date();
  return (now.getFullYear() - d.getFullYear()) * 12 + now.getMonth() - d.getMonth();
}

type BankPart = {
  status: BankStatus;
  nextAt: number | null;
  version: number;
  assignee?: string;
  // The case leaves the pool while the client answers, then returns to this analyst.
  infoAssignee?: string;
  checks?: BankCase["checks"];
  score?: ScoreResult;
  triggered_rules: string[];
  recommendation?: BankCase["recommendation"];
  public_reason?: string;
  infoRounds: number;
  audit: AuditEntry[];
};

type ClientEvent = { type: "INFO" | "ACCEPT" | "DECLINE" | "SIGN" | "CANCEL"; at: number; reason?: string; agentId?: string };

type MockApp = {
  orgId: string;
  app: Omit<ClientApplication, "status" | "stage_label" | "next_action" | "allowed_actions">;
  draft: boolean;
  bank?: BankPart;
  event?: ClientEvent;
  shownStatus?: ClientStatus;
  timeline: TimelineEntry[];
  postingId?: string;
  servicing?: DemoLoan;
  files?: Record<string, string>;
  uploads?: CommandHistory;
  assistancePreferences?: Pick<NeedFields, "max_payment_kopecks" | "minimum_useful_amount_kopecks">;
  counteroffer?: DemoCounteroffer;
};

type State = {
  session: string | null;
  partnerCases: PartnerDemoCase[];
  prospects: PartnerComponents["schemas"]["Prospect"][];
  focusId?: string;
  settlement?: DemoSettlement;
  companies: Record<string, { version: number; profile: CompanyProfile }>;
  apps: MockApp[];
  assistances: StoredAssistance[];
};

function load(): State {
  try {
    // Preserve scenarios opened before shared storage was introduced.
    const legacy = activeScenario ? sessionStorage.getItem(KEY) : null;
    const raw = storage().getItem(KEY) ?? legacy;
    if (raw) {
      const stored = JSON.parse(raw) as State;
      if (activeScenario) {
        if (legacy && !localStorage.getItem(KEY)) {
          localStorage.setItem(KEY, JSON.stringify({ ...stored, session: null }));
          sessionStorage.setItem(sessionKey, stored.session ?? "");
        }
        sessionStorage.removeItem(KEY);
        stored.session = sessionStorage.getItem(sessionKey) || null;
      }
      for (const m of stored.apps) {
        if (m.bank?.status === "DISBURSED" && !m.app.loan_id) m.app.loan_id = m.app.id;
      }
      return { ...stored, assistances: stored.assistances ?? [], partnerCases: stored.partnerCases ?? [], prospects: stored.prospects ?? [] };
    }
  } catch {
  }
  return seed();
}

function save() {
  try {
    storage().setItem(KEY, JSON.stringify(activeScenario ? { ...state, session: null } : state));
    if (activeScenario) sessionStorage.setItem(sessionKey, state.session ?? "");
  } catch {
    if (activeScenario) {
      state = load();
      throw new ApiError(507, "Не удалось сохранить демо. Освободите место в браузере или выберите файл меньшего размера.");
    }
  }
}

export function resetMock() {
  const session = state.session;
  state = seed();
  state.session = session;
  save();
}

function profile(inn: string, name: string, registered: string, okved: string, revenue: number, profit: number, obligations: number): CompanyProfile {
  return { inn, name, okved, registered_at: registered, revenue_12m: rub(revenue), profit_12m: rub(profit), obligations: rub(obligations) };
}

function seed(): State {
  const s: State = {
    session: null, partnerCases: [], prospects: [],
    companies: {
      [ORG.warehouse]: { version: 1, profile: profile("7810755500", "ООО «Балтийский склад»", "2016-09-20", "52.10", 15_000_000, 1_800_000, 3_500_000) },
      [ORG.service]: { version: 1, profile: profile("5401010012", "ООО «Сибирский сервис»", "2021-02-10", "43.21", 5_200_000, 420_000, 900_000) },
      [ORG.workshop]: { version: 1, profile: profile("6671160003", "ООО «Уральская мастерская»", "2018-11-05", "25.62", 11_000_000, 1_200_000, 2_100_000) },
      [ORG.closing]: { version: 1, profile: profile("1111111117", "ООО «Закрытие»", "2017-03-01", "47.11", 3_000_000, -200_000, 4_000_000) },
    },
    apps: [],
    assistances: [],
  };
  const now = Date.now();
  const waiting = newApp(s, ORG.warehouse, PRODUCTS[0], new Date(now - 3 * 86400_000).toISOString());
  waiting.app.form = { amount: rub(1_800_000), term_months: 12, purpose: "WORKING_CAPITAL" };
  waiting.app.documents = [demoDoc("BANK_STATEMENT", "vypiska_2026.pdf", waiting.app.created_at)];
  waiting.draft = false;
  waiting.bank = { status: "SUBMITTED", nextAt: 0, version: 1, triggered_rules: [], infoRounds: 0, audit: [] };
  audit(waiting, "CASE_RECEIVED", "CLIENT", undefined, "SUBMITTED", "Заявка получена из client.events");
  while (autoStatuses.includes(waiting.bank.status)) {
    waiting.bank.nextAt = 0;
    step(waiting, now);
  }
  const large = newApp(s, ORG.workshop, PRODUCTS[1], new Date(now - 3600_000).toISOString());
  large.app.form = { amount: rub(7_000_000), term_months: 30, purpose: "EQUIPMENT" };
  large.app.documents = [demoDoc("BANK_STATEMENT", "vypiska.pdf", large.app.created_at), demoDoc("BUSINESS_PLAN", "plan_stanok.pdf", large.app.created_at)];
  return s;
}

function demoDoc(type: DocumentType, name: string, at: string): DocumentMetadata {
  return { id: uuid(), document_type: type, file_name: name, sha256: "0".repeat(64), uploaded_at: at, is_mock: true };
}

function newApp(s: State, orgId: string, product: Product, createdAt = new Date().toISOString()): MockApp {
  const m: MockApp = {
    orgId,
    draft: true,
    timeline: [],
    app: {
      id: uuid(),
      product_id: product.id,
      product_version: product.version,
      company: structuredClone(s.companies[orgId].profile),
      documents: [],
      created_at: createdAt,
      updated_at: createdAt,
      version: 1,
    },
  };
  s.apps.push(m);
  return m;
}

const productOf = (m: MockApp) => PRODUCTS.find((p) => p.id === m.app.product_id)!;


const autoStatuses: BankStatus[] = ["SUBMITTED", "VALIDATION", "ENRICHMENT", "SCORING", "DECISION", "SIGNING"];

function audit(m: MockApp, action: string, actor: AuditEntry["actor_type"], from: BankStatus | undefined, to: BankStatus | undefined, reason: string, actorId?: string) {
  m.bank!.audit.push({ id: uuid(), action, actor_type: actor, actor_id: actorId, from_status: from, to_status: to, reason, occurred_at: new Date().toISOString() });
}

function move(m: MockApp, to: BankStatus, reason: string, actor: AuditEntry["actor_type"] = "SYSTEM", actorId?: string) {
  const b = m.bank!;
  audit(m, "TRANSITION", actor, b.status, to, reason, actorId);
  b.status = to;
  b.version++;
  b.nextAt = autoStatuses.includes(to) ? Date.now() + STEP_MS : null;
  touch(m);
}

function touch(m: MockApp) {
  m.app.version++;
  m.app.updated_at = new Date().toISOString();
}

function step(m: MockApp, now: number, cases: PartnerDemoCase[] = []) {
  const b = m.bank!;
  if (!autoStatuses.includes(b.status)) {
    b.nextAt = null;
    return false;
  }
  if (b.nextAt === null || b.nextAt > now) return false;
  const product = productOf(m);
  if (!hasLegacyFinancials(m.app.company) || hasProfileV2Fields(m.app.company)) {
    b.recommendation = "MANUAL_REVIEW";
    b.public_reason = "Нужна проверка данных сотрудником банка.";
    move(m, "MANUAL_REVIEW", "Профиль не поддерживается текущим демо-конвейером");
    return true;
  }
  const persona = personaFor(m.app.company);
  switch (b.status) {
    case "SUBMITTED":
      move(m, "VALIDATION", "Дело создано, запущена проверка полноты");
      break;
    case "VALIDATION": {
      if (cases.some(c => c.item.link?.application_id === m.app.id && c.tasks.some(task => task.status === "OPEN"))) return false;
      const missing = product.required_document_types.filter((t) => !m.app.documents.some((d) => d.document_type === t));
      if (missing.length || (persona.askInfoFirst && b.infoRounds === 0)) {
        b.infoRounds++;
        m.app.info_request = {
          id: uuid(),
          message: missing.length
            ? "Не хватает обязательных документов. Приложите их, чтобы банк продолжил рассмотрение."
            : "Уточните текущие кредиты и займы и приложите свежую выписку по счёту: в выписке за прошлый период нет последних двух месяцев.",
          required_fields: missing.length ? [] : ["COMPANY_OBLIGATIONS"],
          required_document_types: missing.length ? missing : ["BANK_STATEMENT"],
          created_at: new Date().toISOString(),
        };
        move(m, "NEEDS_INFO", "Неполные данные: создан запрос клиенту");
      } else move(m, "ENRICHMENT", "Обязательные поля и документы на месте");
      break;
    }
    case "ENRICHMENT":
      b.checks = persona.checks;
      audit(m, "BUREAU_CALL", "SYSTEM", undefined, undefined, "GetCompanyProfile: OK; GetCreditHistory: OK");
      move(m, "SCORING", "Получены ответы ЕГРЮЛ/ФНС и БКИ (моки)");
      break;
    case "SCORING":
      b.score = scoreFor(persona);
      move(m, "DECISION", `Score ${persona.score}, grade ${persona.grade}`);
      break;
    case "DECISION":
      decide(m, persona, product);
      break;
    case "SIGNING":
      m.app.loan_id = uuid();
      m.postingId = uuid();
      move(m, "DISBURSED", "Демо-выдача после подписания (симуляция)");
      break;
  }
  return true;
}

function decide(m: MockApp, persona: Persona, product: (typeof PRODUCTS)[number]) {
  const b = m.bank!;
  const form = m.app.form!;
  if (persona.checks.company_status !== "ACTIVE" || persona.checks.max_overdue_days >= 90) {
    b.triggered_rules = ["STOP_FACTOR_COMPANY_STATUS"];
    b.recommendation = "REJECT";
    b.public_reason = "По данным государственного реестра компания находится в процессе ликвидации. Банк не может выдать кредит в этой ситуации.";
    return move(m, "REJECTED", "Стоп-фактор: статус компании LIQUIDATING");
  }
  if (persona.grade === "E") {
    b.recommendation = "REJECT";
    b.public_reason = "Сейчас банк не готов выдать кредит: финансовые показатели не соответствуют требованиям продукта.";
    return move(m, "REJECTED", "Grade E");
  }
  if (persona.grade === "C" || persona.grade === "D") {
    b.triggered_rules = ["GRADE_REQUIRES_REVIEW"];
    b.recommendation = "MANUAL_REVIEW";
    return move(m, "MANUAL_REVIEW", `Grade ${persona.grade}: нужен ручной разбор`);
  }
  if (!hasLegacyFinancials(m.app.company)) {
    b.recommendation = "MANUAL_REVIEW";
    return move(m, "MANUAL_REVIEW", "Не хватает финансовых данных");
  }
  const rules: string[] = [];
  if (form.amount.amount_kopecks * 10000 > m.app.company.revenue_12m.amount_kopecks * product.maxShareBps) rules.push("LARGE_REQUEST");
  if (monthsSince(persona.checks.registered_at ?? m.app.company.registered_at) < product.minAgeMonths) rules.push("COMPANY_TOO_YOUNG");
  if (persona.checks.max_overdue_days > 30) rules.push("OVERDUE_OVER_30");
  if (rules.length) {
    b.triggered_rules = rules;
    b.recommendation = "COUNTER";
    if (["counter", "counter-apply"].includes(activeScenario?.id ?? "") && m.app.id === state.focusId && rules.length === 1 && rules[0] === "LARGE_REQUEST" &&
        form.amount.amount_kopecks > rub(4000000).amount_kopecks && rub(4000000).amount_kopecks * 10000 <= m.app.company.revenue_12m.amount_kopecks * product.maxShareBps) {
      m.app.offer = offer("COUNTER_OFFER", product, rub(4000000), 24, product.rates[persona.grade], "Запрошенная сумма превышает половину годовой выручки. Предложение на 4 млн ₽ укладывается в лимит продукта.");
      return move(m, "COUNTER_OFFER", "Предложены изменённые условия");
    }
    return move(m, "MANUAL_REVIEW", `Правила продукта не выполнены: ${rules.join(", ")}`);
  }
  b.recommendation = "APPROVE";
  m.app.offer = offer("OFFER", product, form.amount, form.term_months, product.rates[persona.grade], "Банк одобрил заявку на запрошенных условиях: у компании стабильная выручка и нет просрочек.");
  if (form.credit_request?.financing_mode === "NON_REVOLVING_LINE" && product.financing_modes?.includes("NON_REVOLVING_LINE")) {
    m.app.offer.credit_terms = { financing_mode: "NON_REVOLVING_LINE", drawdown_deadline: new Date(Date.now() + 90 * 86400000).toISOString().slice(0, 10),
      repayment_method: "DIFFERENTIATED", interest_day_count: "ACT_365_FIXED", security_requirements: [] };
  }
  move(m, "OFFER", "Автооферта: правила продукта выполнены");
}

function offer(kind: Offer["kind"], product: Product, amount: Offer["amount"], term: number, rateBps: number, explanation: string): Offer {
  return {
    id: uuid(),
    kind,
    product_id: product.id,
    product_version: product.version,
    product_name: product.name,
    amount,
    term_months: term,
    rate_bps: rateBps,
    expires_at: new Date(Date.now() + 72 * 3600_000).toISOString(),
    explanation,
  };
}

function deliver(m: MockApp, now: number) {
  const e = m.event;
  if (!e || e.at > now || !m.bank) return;
  m.event = undefined;
  const b = m.bank;
  if (e.type === "INFO" && b.status === "NEEDS_INFO") {
    m.app.info_request = undefined;
    b.score = undefined;
    // The answer returns the case to the analyst who asked for the data,
    // so they can decide without taking it from the pool again.
    if (b.infoAssignee) b.assignee = b.infoAssignee;
    b.infoAssignee = undefined;
    move(m, "VALIDATION", "InfoProvided: клиент ответил на запрос", "CLIENT");
  } else if (e.type === "ACCEPT" && (b.status === "OFFER" || b.status === "COUNTER_OFFER")) {
    move(m, "OFFER_ACCEPTED", e.agentId ? "Агент принял предложение" : "OfferAccepted: клиент принял оферту", e.agentId ? "AGENT" : "CLIENT", e.agentId);
  } else if (e.type === "DECLINE") {
    b.public_reason = "Вы отказались от предложения банка. Заявка закрыта.";
    move(m, "CANCELLED", "OfferDeclined", e.agentId ? "AGENT" : "CLIENT", e.agentId);
  } else if (e.type === "SIGN" && b.status === "OFFER_ACCEPTED") {
    move(m, "SIGNING", "ContractSigned: демо-подпись", "CLIENT");
  } else if (e.type === "CANCEL") {
    b.public_reason = e.reason ? `Заявка отозвана: ${e.reason}` : "Заявка отозвана по вашему запросу.";
    move(m, "CANCELLED", "ApplicationCancelled", "CLIENT");
  } else touch(m);
}

function tick(now = Date.now()) {
  let changed = false;
  for (const m of state.apps) {
    if (m.event && m.event.at <= now) {
      deliver(m, now);
      changed = true;
    }
    if (m.bank) while (step(m, now, state.partnerCases)) changed = true;
    if (m.bank && m.counteroffer) {
      const demo = m.counteroffer;
      const linked = state.partnerCases.find(c => c.item.id === demo.review.current.case_id)?.item;
      changed = routeReview(demo, linked?.assigned_agent_id, linked?.status === "LINKED") || changed;
      const result = advanceDemoReview(demo, now, m.bank.status);
      changed = result.changed || changed;
      if (result.final) {
        m.app.offer = result.final;
        move(m, "OFFER", "Оферта выпущена после согласования с агентом");
      }
    }
    if (m.bank?.status && (m.bank.status === "OFFER" || m.bank.status === "COUNTER_OFFER") && m.app.offer && new Date(m.app.offer.expires_at).getTime() < now) {
      m.bank.public_reason = "Срок оферты истёк.";
      move(m, "EXPIRED", m.bank.public_reason);
      const expiry = new Date(now).toISOString();
      m.bank.audit[m.bank.audit.length - 1].occurred_at = expiry;
      m.app.updated_at = expiry;
      recordTimeline(m, expiry);
      changed = true;
    }
    changed = recordTimeline(m) || changed;
  }
  if (changed) save();
  assistanceCommands.sync();
}


function clientStatus(m: MockApp): ClientStatus {
  if (m.draft) return "DRAFT";
  switch (m.bank!.status) {
    case "SUBMITTED":
      return "SUBMITTED";
    case "NEEDS_INFO":
      return "NEEDS_INFO";
    case "AGENT_NEGOTIATION":
      return "TERMS_NEGOTIATION";
    case "OFFER":
    case "COUNTER_OFFER":
      return "OFFER_AVAILABLE";
    case "OFFER_ACCEPTED":
    case "SIGNING":
      return "FORMALIZING";
    case "DISBURSED":
      return "DISBURSED";
    case "REJECTED":
      return "REJECTED";
    case "CANCELLED":
    case "EXPIRED":
      return "CLOSED";
    default:
      return "UNDER_REVIEW";
  }
}

const nextAction: Record<ClientStatus, string> = {
  DRAFT: "Заполните условия, приложите документы и отправьте заявку",
  SUBMITTED: "Банк получил заявку и начинает проверку",
  UNDER_REVIEW: "Банк проверяет данные и оценивает заявку. Обычно это занимает несколько минут",
  NEEDS_INFO: "Ответьте на вопрос банка, чтобы продолжить рассмотрение",
  TERMS_NEGOTIATION: "Ожидайте окончательное предложение банка",
  OFFER_AVAILABLE: "Посмотрите условия и примите предложение до окончания срока",
  FORMALIZING: "Подпишите договор, чтобы банк выдал кредит",
  DISBURSED: "Кредит выдан, деньги на расчётном счёте",
  REJECTED: "Банк отказал в кредите. Причина указана ниже",
  CLOSED: "Заявка закрыта",
};

const pendingByEvent: Record<ClientEvent["type"], NonNullable<ClientApplication["pending_action"]>> = {
  INFO: "INFO_SENT",
  ACCEPT: "ACCEPT_PENDING",
  DECLINE: "DECLINE_PENDING",
  SIGN: "SIGN_PENDING",
  CANCEL: "CANCEL_PENDING",
};

function view(m: MockApp): ClientApplication {
  const status = clientStatus(m);
  const pending = m.event ? pendingByEvent[m.event.type] : undefined;
  const allowed: ClientApplication["allowed_actions"] = [];
  if (!pending) {
    if (status === "DRAFT") allowed.push("EDIT_DRAFT", "DELETE_DRAFT", "UPLOAD_DOCUMENT", "SUBMIT");
    if (status === "NEEDS_INFO") allowed.push("PROVIDE_INFO", "UPLOAD_DOCUMENT");
    if (status === "OFFER_AVAILABLE") allowed.push("ACCEPT_OFFER", "DECLINE_OFFER");
    if (m.bank?.status === "OFFER_ACCEPTED") allowed.push("SIGN");
    if (["SUBMITTED", "UNDER_REVIEW", "NEEDS_INFO", "TERMS_NEGOTIATION", "OFFER_AVAILABLE"].includes(status) || m.bank?.status === "OFFER_ACCEPTED") allowed.push("CANCEL");
  }
  const showOffer = m.bank && ["OFFER", "COUNTER_OFFER", "OFFER_ACCEPTED", "SIGNING", "DISBURSED"].includes(m.bank.status);
  const f = m.app.form;
  return {
    ...m.app,
    form: f?.amount?.amount_kopecks && f.term_months && f.purpose ? f : undefined,
    purpose_description: f?.purpose_description,
    offer: showOffer ? m.app.offer : undefined,
    info_request: m.bank?.status === "NEEDS_INFO" ? m.app.info_request : undefined,
    public_reason: status === "TERMS_NEGOTIATION" ? undefined : m.bank?.public_reason,
    status,
    stage_label: clientStatusLabel[status],
    next_action: nextAction[status],
    allowed_actions: allowed,
    pending_action: pending,
  };
}

function recordTimeline(m: MockApp, occurredAt = new Date().toISOString()): boolean {
  const status = clientStatus(m);
  if (m.shownStatus === status) return false;
  m.shownStatus = status;
  const text = status === "REJECTED" || status === "CLOSED" ? (m.bank?.public_reason ?? nextAction[status]) : status === "NEEDS_INFO" ? (m.app.info_request?.message ?? nextAction[status]) : nextAction[status];
  m.timeline.push({ id: uuid(), status, message: text, occurred_at: occurredAt });
  return true;
}


function caseView(m: MockApp, me: User): BankCase {
  const b = m.bank!;
  const actions: BankCase["allowed_actions"] = ["VIEW"];
  if (b.status === "MANUAL_REVIEW" && !b.assignee) actions.unshift("TAKE");
  if (b.status === "MANUAL_REVIEW" && b.assignee === me.id) actions.unshift("DECIDE");
  const form = m.app.form!;
  return {
    id: m.app.id,
    loan_id: m.app.loan_id,
    submission_channel: state.partnerCases.some(c => c.item.link?.application_id === m.app.id) ? "AGENT" : undefined,
    status: b.status,
    product_id: m.app.product_id,
    product_name: productOf(m).name,
    product_version: m.app.product_version,
    company: m.app.company,
    documents: m.app.documents,
    application: { credit_request: form.credit_request, amount: form.amount, term_months: form.term_months, purpose: form.purpose, purpose_description: form.purpose_description, document_types: [...new Set(m.app.documents.map((d) => d.document_type))] },
    checks: b.checks,
    score: b.score,
    triggered_rules: b.triggered_rules,
    recommendation: b.recommendation,
    assignee_id: b.assignee,
    info_request: b.status === "NEEDS_INFO" ? m.app.info_request : undefined,
    offer: ["OFFER", "COUNTER_OFFER", "OFFER_ACCEPTED", "SIGNING", "DISBURSED"].includes(b.status) ? m.app.offer : undefined,
    public_reason: b.public_reason,
    allowed_actions: actions,
    audit_version: b.audit.length,
    created_at: m.app.created_at,
    updated_at: m.app.updated_at,
    version: b.version,
  };
}


function json(status: number, body?: unknown, headers: Record<string, string> = {}): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });
}

function problem(status: number, code: string, detail: string): Response {
  return new Response(JSON.stringify({ type: "about:blank", title: detail, status, detail, code, trace_id: uuid() }), {
    status,
    headers: { "Content-Type": "application/problem+json" },
  });
}

class Fail extends Error {
  constructor(readonly response: Response) {
    super("mock failure");
  }
}

const fail = (status: number, code: string, detail: string): never => {
  throw new Fail(problem(status, code, detail));
};

function principal(request: Request): User {
  const token = /^Bearer mock\.(.+)$/.exec(request.headers.get("Authorization") ?? "")?.[1];
  const user = users.find((u) => u.id === token);
  if (!user || state.session !== user.id) fail(401, "UNAUTHORIZED", "Требуется действительная сессия.");
  return user!;
}

function requireClient(request: Request): User {
  const u = principal(request);
  if (u.role !== "CLIENT") fail(403, "FORBIDDEN", "Требуется роль CLIENT.");
  return u;
}

function requireAnalyst(request: Request): User {
  const u = principal(request);
  if (u.role !== "ANALYST" && u.role !== "ADMIN") fail(403, "FORBIDDEN", "Требуется роль ANALYST или ADMIN.");
  return u;
}

function ownApp(user: User, id: string): MockApp {
  const m = state.apps.find((a) => a.app.id === id && a.orgId === user.orgId);
  if (!m) fail(404, "NOT_FOUND", "Заявка не найдена.");
  return m!;
}

function bankCase(id: string): MockApp {
  const m = state.apps.find((a) => a.app.id === id && a.bank);
  if (!m) fail(404, "NOT_FOUND", "Дело не найдено.");
  return m!;
}

function checkVersion(request: Request, version: number) {
  if (request.headers.get("If-Match") !== `"${version}"`) fail(409, "VERSION_CONFLICT", "Данные успели измениться. Обновите страницу и повторите действие.");
}

function startDemoCounteroffer(m: MockApp, c: PartnerDemoCase, product: Product, input: PartnerComponents["schemas"]["CounterofferBankOfferInput"], explanation: string) {
  const form = m.app.form!;
  const requested = productOf(m);
  const expiresAt = new Date(Date.now() + 72 * 3600_000).toISOString();
  const terms = demoCreditTerms(input.amount.amount_kopecks, input.term_months, input.rate_bps);
  m.counteroffer = addDemoRevision(m.counteroffer, {
    application_id: m.app.id, case_id: c.item.id, partner_id: c.item.partner_id,
    original_terms: { product_id: requested.id, product_version: requested.version, product_name: requested.name,
      amount: form.amount, term_months: form.term_months, financing_mode: "SINGLE", security_kinds: [] },
  }, { product_id: product.id, product_version: product.version, product_name: product.name, amount: input.amount,
    term_months: input.term_months, rate_bps: input.rate_bps, credit_terms: { ...terms, ...input.credit_terms } }, explanation, expiresAt);
  routeReview(m.counteroffer, c.item.assigned_agent_id, c.item.status === "LINKED");
  m.app.offer = undefined;
  m.bank!.public_reason = undefined;
  move(m, "AGENT_NEGOTIATION", "Условия переданы агенту на согласование");
  recordTimeline(m);
}

const later = () => Date.now() + STEP_MS;

function submitToBank(m: MockApp, user: CurrentUser) {
  m.draft = false;
  m.bank = { status: "SUBMITTED", nextAt: later(), version: 1, triggered_rules: [], infoRounds: 0, audit: [] };
  audit(m, "CASE_RECEIVED", user.role === "AGENT" ? "AGENT" : "CLIENT", undefined, "SUBMITTED", "ApplicationSubmitted получено из client.events", user.id);
  touch(m);
  recordTimeline(m);
}

function assistanceApplication(org: string, id: string): AssistanceApplication | undefined {
  const m = state.apps.find(item => item.orgId === org && item.app.id === id);
  if (!m) return;
  const request = m.bank?.status === "NEEDS_INFO" && !m.event ? m.app.info_request : undefined;
  const product = productOf(m);
  return {
    id, productId: product.id, productName: product.name, version: m.app.version,
    status: clientStatus(m), publicReason: m.bank?.public_reason, form: m.app.form, documents: m.app.documents,
    documentTypes: m.draft ? product.required_document_types : request?.required_document_types ?? [],
    preferences: m.assistancePreferences,
    profile: {
      revenueKopecks: m.app.company.revenue_12m?.amount_kopecks,
      profitKopecks: m.app.company.profit_12m?.amount_kopecks,
      obligationsKopecks: m.app.company.obligations?.amount_kopecks,
    },
    infoRequest: request ? {
      id: request.id, message: request.message, fields: request.required_fields ?? [], documentTypes: request.required_document_types ?? [],
    } : undefined,
  };
}

function createAssistedDraft(org: string, product: Product, need: NeedFields): string {
  if (!state.companies[org]) throw new ApiError(422, "Сначала заполните профиль компании.", "COMPANY_REQUIRED");
  const m = newApp(state, org, product);
  if (need.requested_amount_kopecks && need.requested_term_months && need.purpose) {
    m.app.form = {
      amount: rub(need.requested_amount_kopecks / 100), term_months: need.requested_term_months,
      purpose: need.purpose, purpose_description: need.purpose_description,
    };
  }
  m.assistancePreferences = {
    max_payment_kopecks: need.max_payment_kopecks, minimum_useful_amount_kopecks: need.minimum_useful_amount_kopecks,
  };
  return m.app.id;
}

function applyAssistancePackage(
  application: AssistanceApplication, changes: ChangeSet, action: PackageReview, user: CurrentUser,
) {
  const index = state.apps.findIndex(item => item.app.id === application.id && item.orgId === user.organization?.id);
  const current = state.apps[index];
  if (!current || current.app.version !== changes.applicationVersion || current.event) {
    throw new ApiError(409, "Данные заявки изменились. Попросите агента обновить пакет.");
  }
  const next = structuredClone(current);
  const product = productOf(next);
  const patch = changes.patch;
  const values = {
    APPLICATION_AMOUNT: patch.amountKopecks,
    APPLICATION_TERM_MONTHS: patch.termMonths,
    APPLICATION_PURPOSE: patch.purpose,
    COMPANY_REVENUE_12M: patch.revenueKopecks,
    COMPANY_PROFIT_12M: patch.profitKopecks,
    COMPANY_OBLIGATIONS: patch.obligationsKopecks,
  } as const;
  for (const field of Object.keys(values) as (keyof typeof values)[]) {
    const value = values[field];
    if (value === undefined) continue;
    const message = validateInfoValue(field, value);
    if (message) throw new ApiError(422, message);
    if (action === "answer" && !application.infoRequest?.fields.includes(field)) {
      throw new ApiError(422, "Пакет содержит сведения, которые банк не запрашивал.");
    }
  }
  const form = { ...next.app.form } as NonNullable<ClientApplication["form"]>;
  if (patch.amountKopecks !== undefined) form.amount = rub(patch.amountKopecks / 100);
  if (patch.termMonths !== undefined) form.term_months = patch.termMonths;
  if (patch.purpose !== undefined) form.purpose = patch.purpose;
  if (patch.purposeDescription !== undefined) {
    if (action === "answer" && !application.infoRequest?.fields.includes("APPLICATION_PURPOSE")) {
      throw new ApiError(422, "Банк не запрашивал пояснение цели.");
    }
    form.purpose_description = patch.purposeDescription;
  }
  if (patch.purpose !== undefined || patch.purposeDescription !== undefined) {
    const message = validatePurposeDescription(form.purpose, form.purpose_description);
    if (message) throw new ApiError(422, message);
  }
  if (Object.keys(form).length) next.app.form = form;
  if (patch.revenueKopecks !== undefined) next.app.company.revenue_12m = rub(patch.revenueKopecks / 100);
  if (patch.profitKopecks !== undefined) next.app.company.profit_12m = rub(patch.profitKopecks / 100);
  if (patch.obligationsKopecks !== undefined) next.app.company.obligations = rub(patch.obligationsKopecks / 100);
  if (changes.documents.some(document => !application.documentTypes.includes(document.document_type))) {
    throw new ApiError(422, "Пакет содержит неподходящие для заявки документы.");
  }
  const replacements = new Set(changes.documents.map(document => document.document_type));
  next.app.documents = [...next.app.documents.filter(document => !replacements.has(document.document_type)), ...changes.documents];
  if (action === "submit") {
    if (!next.draft) throw new ApiError(409, "Заявка уже отправлена.");
    const message = submitProblems(product, form, next.app.documents);
    if (message) throw new ApiError(422, message);
    if (!hasLegacyFinancials(next.app.company)) throw new ApiError(422, "Сначала заполните профиль компании.");
    submitToBank(next, user);
  } else if (action === "answer") {
    const request = application.infoRequest;
    if (!request || request.id !== changes.requestId) throw new ApiError(409, "Запрос банка изменился.");
    const response = {
      APPLICATION_AMOUNT: form.amount?.amount_kopecks,
      APPLICATION_TERM_MONTHS: form.term_months,
      APPLICATION_PURPOSE: form.purpose,
      COMPANY_REVENUE_12M: next.app.company.revenue_12m?.amount_kopecks,
      COMPANY_PROFIT_12M: next.app.company.profit_12m?.amount_kopecks,
      COMPANY_OBLIGATIONS: next.app.company.obligations?.amount_kopecks,
    };
    if (request.fields.some(field => validateInfoValue(field, response[field])) ||
        request.documentTypes.some(type => !next.app.documents.some(document => document.document_type === type))) {
      throw new ApiError(422, "Дополните запрошенные поля и документы перед отправкой ответа.");
    }
    next.event = { type: "INFO", at: later() };
    touch(next);
  } else {
    if (!next.draft) throw new ApiError(409, "Изменения можно применить только к черновику.");
    touch(next);
  }
  state.apps[index] = next;
}

type Handler = (request: Request, params: string[]) => Promise<Response> | Response;
const A = "/api/client/applications/([0-9a-f-]{36})";
const B = "/api/backoffice/applications/([0-9a-f-]{36})";

async function help(request: Request, id: string, analyst: boolean) {
  const record = analyst ? caseView(bankCase(id), requireAnalyst(request)) : view(ownApp(requireClient(request), id));
  const binding = { context_id: `demo:${analyst ? "bank" : "client"}:${id}`, source_revision: String(record.version), catalog_version: "smart-credit-help-v1" };
  if (request.method === "GET") return json(200, { ...binding, targets: [] });
  const selection = await request.json();
  if (selection.context_id !== binding.context_id || selection.source_revision !== binding.source_revision) return problem(409, "CONTEXT_STALE", "Данные заявки изменились.");
  return json(200, { ...binding, ...demoHelp(record, selection) });
}

function issuedLoans(request: Request, bank: boolean): DemoLoan[] {
  const viewer = bank ? requireAnalyst(request) : requireClient(request);
  return state.apps.flatMap(m => {
    const { app } = m;
    if (m.bank?.status !== "DISBURSED" || !app.loan_id || !app.offer || (!bank && viewer.orgId !== m.orgId)) return [];
    return [m.servicing ??= openLoan(app, app.loan_id, m.orgId, app.offer, m.postingId ?? app.id)];
  });
}

const routes: [string, RegExp, Handler][] = [
  ["GET", new RegExp(`^${A}/help$`), (r, [id]) => help(r, id, false)],
  ["POST", new RegExp(`^${A}/help$`), (r, [id]) => help(r, id, false)],
  ["GET", new RegExp(`^${B}/help$`), (r, [id]) => help(r, id, true)],
  ["POST", new RegExp(`^${B}/help$`), (r, [id]) => help(r, id, true)],
  ["GET", /^\/api\/(client|backoffice)\/loans(?:\/([0-9a-f-]{36})(?:\/(transactions|schedule|repayments|tranche-requests))?)?$/, (r, [role, id, section]) => {
    const loans = issuedLoans(r, role === "backoffice");
    const status = new URL(r.url).searchParams.get("status");
    if (!id) return json(200, { items: loans.map(s => s.loan).filter(l => !status || l.status === status) });
    const s = loans.find(s => s.loan.id === id);
    if (!s) return problem(404, "NOT_FOUND", "Кредит не найден.");
    const items = s[section as "transactions" | "schedule" | "repayments" | "tranche-requests"];
    return json(200, section ? { items } : s.loan, { ETag: '"' + s.loan.version + '"' });
  }],
  ["POST", /^\/api\/(client|backoffice)\/loans\/([0-9a-f-]{36})\/(repayments|tranche-requests)(?:\/([0-9a-f-]{36})\/decision)?$/, (r, [role, id, section, requestId]) => {
    const bank = role === "backoffice";
    if (bank !== Boolean(requestId)) return problem(404, "NOT_FOUND", "Операция недоступна.");
    const s = issuedLoans(r, bank).find(s => s.loan.id === id);
    if (!s) return problem(404, "NOT_FOUND", "Кредит не найден.");
    return loanCommand(s, r, principal(r).id, section as "repayments" | "tranche-requests", requestId);
  }],
  [
    "POST",
    /^\/api\/auth\/login$/,
    async (r) => {
      const { email, password } = (await r.json()) as { email: string; password: string };
      const u = users.find((x) => x.email === email.toLowerCase() && x.password === password);
      if (!u) return problem(401, "INVALID_CREDENTIALS", "Неверная почта или пароль.");
      state.session = u.id;
      return json(200, { access_token: `mock.${u.id}`, token_type: "Bearer", expires_in: 900 });
    },
  ],
  ["POST", /^\/api\/auth\/refresh$/, () => (state.session ? json(200, { access_token: `mock.${state.session}`, token_type: "Bearer", expires_in: 900 }) : problem(401, "UNAUTHORIZED", "Нет сессии."))],
  [
    "POST",
    /^\/api\/auth\/logout$/,
    () => {
      state.session = null;
      return json(204);
    },
  ],
  [
    "GET",
    /^\/api\/auth\/me$/,
    (r) => {
      const { password: _p, orgId: _o, ...me } = principal(r);
      return json(200, me);
    },
  ],

  [
    "GET",
    /^\/api\/client\/company$/,
    (r) => {
      const c = state.companies[requireClient(r).orgId!];
      return c ? json(200, c, { ETag: `"${c.version}"` }) : problem(404, "COMPANY_NOT_FOUND", "Профиль компании ещё не заполнен.");
    },
  ],
  [
    "PUT",
    /^\/api\/client\/company$/,
    async (r) => {
      const u = requireClient(r);
      const body = (await r.json()) as CompanyProfile;
      if (hasProfileV2Fields(body)) return problem(422, "PROFILE_V2_NOT_ENABLED", "Сохранение профиля v2 будет доступно после подключения этапа 1.");
      if (!hasLegacyFinancials(body)) return problem(422, "INVALID_COMPANY_PROFILE", "Укажите выручку, прибыль и обязательства.");
      const existing = state.companies[u.orgId!];
      if (existing) checkVersion(r, existing.version);
      const next = { version: (existing?.version ?? 0) + 1, profile: body };
      state.companies[u.orgId!] = next;
      return json(200, next, { ETag: `"${next.version}"` });
    },
  ],
  [
    "GET",
    /^\/api\/client\/products$/,
    (r) => {
      requireClient(r);
      const purpose = new URL(r.url).searchParams.get("purpose");
      const fits = (p: (typeof PRODUCTS)[number]) => !purpose || p.purpose_tags.includes(purpose as never);
      const items = [...PRODUCTS.filter(fits), ...PRODUCTS.filter((p) => !fits(p))].map(publicProduct);
      return json(200, { items, catalog_version: 1 });
    },
  ],
  [
    "GET",
    /^\/api\/client\/products\/([0-9a-f-]{36})$/,
    (r, [id]) => {
      requireClient(r);
      const p = PRODUCTS.find((x) => x.id === id);
      return p ? json(200, publicProduct(p)) : problem(404, "NOT_FOUND", "Продукт не найден.");
    },
  ],
  [
    "POST",
    /^\/api\/client\/applications$/,
    async (r) => {
      const u = requireClient(r);
      const { product_id } = (await r.json()) as { product_id: string };
      const product = PRODUCTS.find((p) => p.id === product_id);
      if (!product) return problem(404, "PRODUCT_NOT_FOUND", "Продукт не найден.");
      if (!state.companies[u.orgId!]) return problem(422, "COMPANY_REQUIRED", "Сначала заполните сведения о компании.");
      return json(201, view(newApp(state, u.orgId!, product)));
    },
  ],
  [
    "GET",
    /^\/api\/client\/applications$/,
    (r) => {
      const u = requireClient(r);
      const status = new URL(r.url).searchParams.get("status");
      const items = state.apps
        .filter((m) => m.orgId === u.orgId)
        .map(view)
        .filter((a) => !status || a.status === status)
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
        .map((a) => ({ id: a.id, product_id: a.product_id, status: a.status, next_action: a.next_action, amount: a.form?.amount, created_at: a.created_at }));
      return json(200, { items, next_cursor: null });
    },
  ],
  [
    "GET",
    new RegExp(`^${A}$`),
    (r, [id]) => {
      const a = view(ownApp(requireClient(r), id));
      return json(200, a, { ETag: `"${a.version}"` });
    },
  ],
  [
    "PATCH",
    new RegExp(`^${A}$`),
    async (r, [id]) => {
      const m = ownApp(requireClient(r), id);
      if (!m.draft) return problem(409, "NOT_DRAFT", "Заявка уже отправлена, её нельзя изменить.");
      checkVersion(r, m.app.version);
      const { company, ...patch } = (await r.json()) as Partial<NonNullable<ClientApplication["form"]>> & { company?: CompanyProfile };
      const current = m.app.form ?? ({} as NonNullable<ClientApplication["form"]>);
      if (patch.purpose_description !== undefined && !isBoundedText(patch.purpose_description, PURPOSE_DESCRIPTION_MAX)) {
        return problem(422, "INVALID_APPLICATION", `Проверьте пояснение цели. Допустимо до ${PURPOSE_DESCRIPTION_MAX} символов.`);
      }
      if (company !== undefined) {
        if (hasProfileV2Fields(company)) return problem(422, "PROFILE_V2_NOT_ENABLED", "Этап 1 ещё не подключён.");
        if (company.inn !== m.app.company.inn || !hasLegacyFinancials(company)) {
          return problem(422, "INVALID_COMPANY_PROFILE", "Проверьте ИНН и финансовые показатели компании.");
        }
        m.app.company = company;
      }
      if (Object.keys(patch).length) {
        m.app.form = { ...current, ...patch } as ClientApplication["form"];
        if (patch.purpose_description === "") delete m.app.form!.purpose_description;
      }
      touch(m);
      return json(200, view(m));
    },
  ],
  [
    "DELETE",
    new RegExp(`^${A}$`),
    (r, [id]) => {
      const user = requireClient(r);
      const index = state.apps.findIndex((a) => a.app.id === id && a.orgId === user.orgId);
      if (index < 0) return problem(404, "APPLICATION_NOT_FOUND", "Заявка не найдена.");
      const m = state.apps[index];
      if (!m.draft) return problem(409, "APPLICATION_STATE_CONFLICT", "Редактировать и удалять можно только черновик заявки.");
      if (r.headers.get("If-Match") !== `"${m.app.version}"`) return problem(409, "APPLICATION_VERSION_CONFLICT", "Заявка уже изменена; обновите карточку и повторите запрос.");
      state.apps.splice(index, 1);
      assistanceCommands.sync();
      save();
      return new Response(null, { status: 204 });
    },
  ],
  [
    "POST",
    new RegExp(`^${A}/documents$`),
    async (r, [id]) => {
      const m = ownApp(requireClient(r), id);
      const form = await r.formData();
      const type = form.get("document_type") as DocumentType;
      const file = form.get("file");
      if (!(file instanceof File)) return problem(400, "FILE_REQUIRED", "Файл не передан.");
      const error = await documentUploadError(file);
      if (error) return problem(422, "INVALID_DOCUMENT", error);
      const doc: DocumentMetadata = { id: uuid(), document_type: type, file_name: documentFileName(file.name), sha256: await sha256(file), uploaded_at: new Date().toISOString(), is_mock: true };
      let bytes: string | undefined;
      if (activeScenario) {
        bytes = await new Promise<string>((resolve, reject) => {
          const reader = new FileReader();
          reader.onload = () => resolve(String(reader.result).split(",")[1]);
          reader.onerror = reject;
          reader.readAsDataURL(file);
        });
        doc.content_type = file.type || "application/octet-stream";
        doc.size_bytes = file.size;
      }
      const attach = () => {
        const allowed = m.draft ? productOf(m).required_document_types : m.bank?.status === "NEEDS_INFO" ? m.app.info_request?.required_document_types : [];
        if (!allowed?.includes(type)) throw new ApiError(422, "Этот документ сейчас не требуется.", "DOCUMENT_TYPE_NOT_ALLOWED");
        if (m.draft) {
          for (const old of m.app.documents.filter(d => d.document_type === type)) if (m.files) delete m.files[old.id];
          m.app.documents = m.app.documents.filter(d => d.document_type !== type);
        }
        if (bytes) (m.files ??= {})[doc.id] = bytes;
        m.app.documents.push(doc);
        touch(m);
        return { result: doc, version: m.app.version };
      };
      const fingerprint = { type, name: doc.file_name, digest: doc.sha256, size: file.size };
      const write = r.headers.has("Idempotency-Key")
        ? command(m.uploads ??= {}, r, principal(r).id, fingerprint, attach) : attach();
      return json(201, write.result);
    },
  ],
  [
    "POST",
    new RegExp(`^${A}/submit$`),
    (r, [id]) => {
      const u = requireClient(r);
      const m = ownApp(u, id);
      if (!m.draft) return json(200, view(m));
      if (!u.can_submit) return problem(403, "SUBMIT_FORBIDDEN", "У вас нет права отправлять заявки.");
      const collection = state.partnerCases.find(c => c.item.link?.application_id === id);
      if (collection?.tasks.some(t => t.status === "OPEN")) return problem(422, "COLLECTION_OPEN", "Сначала ответьте на запросы по папке.");
      const p = productOf(m);
      const f = m.app.form;
      if (!f?.amount?.amount_kopecks || !f.term_months || !f.purpose) return problem(422, "FORM_INCOMPLETE", "Заполните сумму, срок и цель кредита.");
      if (!p.purpose_tags.includes(f.purpose)) return problem(422, "PURPOSE_NOT_SUPPORTED", "Продукт не финансирует выбранную цель.");
      if (f.purpose === "OTHER" && !f.purpose_description?.trim()) return problem(422, "PURPOSE_DESCRIPTION_REQUIRED", "Опишите, на что пойдут деньги.");
      if (f.amount.amount_kopecks < p.min_amount.amount_kopecks || f.amount.amount_kopecks > p.max_amount.amount_kopecks) return problem(422, "AMOUNT_OUT_OF_RANGE", "Сумма вне диапазона продукта.");
      if (f.term_months < p.min_term_months || f.term_months > p.max_term_months) return problem(422, "TERM_OUT_OF_RANGE", "Срок вне диапазона продукта.");
      submitToBank(m, u);
      assistanceCommands.recordSubmission(id);
      return json(200, view(m));
    },
  ],
  [
    "POST",
    new RegExp(`^${A}/info$`),
    async (r, [id]) => {
      const m = ownApp(requireClient(r), id);
      const body = (await r.json()) as { request_id: string; company?: CompanyProfile; fields?: Partial<NonNullable<ClientApplication["form"]>> };
      if (m.bank?.status !== "NEEDS_INFO" || m.app.info_request?.id !== body.request_id) return problem(409, "INFO_REQUEST_MISMATCH", "Запрос банка уже закрыт или изменился.");
      if (m.event) return problem(409, "INFO_REQUEST_MISMATCH", "Ответ уже отправлен.");
      const info = m.app.info_request;
      if (info.required_document_types.some(type => !m.app.documents.some(d => d.document_type === type && d.uploaded_at >= info.created_at))) {
        return problem(422, "DOCUMENTS_MISSING", "Приложите запрошенные документы к ответу.");
      }
      if (body.company && hasProfileV2Fields(body.company)) return problem(422, "PROFILE_V2_NOT_ENABLED", "Этап 1 ещё не подключён.");
      if (body.company && !hasLegacyFinancials(body.company)) return problem(422, "INVALID_COMPANY_PROFILE", "Укажите финансовые показатели.");
      if (body.fields?.purpose_description !== undefined && !isBoundedText(body.fields.purpose_description, PURPOSE_DESCRIPTION_MAX)) {
        return problem(422, "INVALID_INFO_RESPONSE", `Проверьте пояснение цели. Допустимо до ${PURPOSE_DESCRIPTION_MAX} символов.`);
      }
      if (body.company) m.app.company = body.company;
      if (body.fields) m.app.form = { ...m.app.form!, ...body.fields };
      m.event = { type: "INFO", at: later() };
      touch(m);
      return json(202, { application_id: id, pending_action: "INFO_SENT" });
    },
  ],
  ...(
    [
      ["offer/accept", "ACCEPT", ["OFFER", "COUNTER_OFFER"]],
      ["offer/decline", "DECLINE", ["OFFER", "COUNTER_OFFER"]],
      ["sign", "SIGN", ["OFFER_ACCEPTED"]],
    ] as const
  ).map(
    ([path, type, statuses]): [string, RegExp, Handler] => [
      "POST",
      new RegExp(`^${A}/${path}$`),
      async (r, [id]) => {
        const m = ownApp(requireClient(r), id);
        const { offer_id } = (await r.json()) as { offer_id: string };
        if (!m.bank || !(statuses as readonly string[]).includes(m.bank.status) || m.app.offer?.id !== offer_id || m.event) {
          return problem(409, "OFFER_NOT_ACTIONABLE", "Предложение уже неактуально. Обновите страницу.");
        }
        m.event = { type, at: later() };
        touch(m);
        return json(202, { application_id: id, pending_action: pendingByEvent[type] });
      },
    ],
  ),
  [
    "POST",
    new RegExp(`^${A}/cancel$`),
    async (r, [id]) => {
      const m = ownApp(requireClient(r), id);
      const body = (await r.json().catch(() => ({}))) as { reason?: string };
      if (body.reason !== undefined && !isBoundedText(body.reason, CANCEL_REASON_MAX)) {
        return problem(422, "INVALID_CANCEL_ACTION", `Проверьте причину отзыва. Допустимо до ${CANCEL_REASON_MAX} символов.`);
      }
      if (!m.bank || m.event || ["SIGNING", "DISBURSED", "REJECTED", "CANCELLED", "EXPIRED"].includes(m.bank.status)) {
        return problem(409, "CANNOT_CANCEL", "Заявку уже нельзя отозвать.");
      }
      m.event = { type: "CANCEL", at: later(), reason: body.reason };
      touch(m);
      return json(202, { application_id: id, pending_action: "CANCEL_PENDING" });
    },
  ],
  ["GET", new RegExp(`^${A}/timeline$`), (r, [id]) => json(200, { items: ownApp(requireClient(r), id).timeline })],

  [
    "GET",
    /^\/api\/backoffice\/products$/,
    (r) => {
      requireAnalyst(r);
      return json(200, { items: PRODUCTS.map(publicProduct) });
    },
  ],
  [
    "GET",
    /^\/api\/backoffice\/applications$/,
    (r) => {
      const me = requireAnalyst(r);
      const q = new URL(r.url).searchParams;
      const status = q.get("status");
      const productId = q.get("product_id");
      const assignee = q.get("assignee");
      const items = state.apps
        .filter((m) => m.bank)
        .filter((m) => !status || m.bank!.status === status)
        .filter((m) => !productId || m.app.product_id === productId)
        .filter((m) => !assignee || (assignee === "me" ? m.bank!.assignee === me.id : assignee === "unassigned" ? !m.bank!.assignee : m.bank!.assignee === assignee))
        .sort((a, b) => Number(b.bank!.status === "MANUAL_REVIEW") - Number(a.bank!.status === "MANUAL_REVIEW") || a.app.created_at.localeCompare(b.app.created_at))
        .map((m) => ({
          id: m.app.id,
          status: m.bank!.status,
          product_id: m.app.product_id,
          requested_amount: m.app.form!.amount,
          company_name: m.app.company.name,
          assignee_id: m.bank!.assignee ?? null,
          created_at: m.app.created_at,
          version: m.bank!.version,
        }));
      return json(200, { items, next_cursor: null });
    },
  ],
  [
    "GET",
    new RegExp(`^${B}$`),
    (r, [id]) => {
      const c = caseView(bankCase(id), requireAnalyst(r));
      return json(200, c, { ETag: `"${c.version}"` });
    },
  ],
  ["GET", new RegExp(`^${B}/assessment$`), (r, [id]) => {
    requireAnalyst(r);
    const m = bankCase(id);
    if (activeScenario?.id !== "agent-counteroffer") return problem(404, "ASSESSMENT_NOT_FOUND", "Оценка отсутствует.");
    return json(200, demoCounterofferAssessment(id, m.bank!.status, m.bank!.version, m.app.created_at, productOf(m)));
  }],
  ["POST", new RegExp(`^${B}/recheck$`), (r, [id]) => {
    const user = requireAnalyst(r);
    const m = bankCase(id);
    const b = m.bank!;
    if (activeScenario?.id !== "agent-counteroffer") return problem(404, "ASSESSMENT_NOT_FOUND", "Оценка отсутствует.");
    checkVersion(r, b.version);
    if (b.assignee !== user.id || !["MANUAL_REVIEW", "AGENT_NEGOTIATION"].includes(b.status)) {
      return problem(409, "RECHECK_NOT_ALLOWED", "Пересчёт недоступен на текущем этапе.");
    }
    move(m, "MANUAL_REVIEW", "Аналитик пересчитал оценку", "ANALYST", user.id);
    return json(202, { assessment_generation: b.version });
  }],
  ["GET", new RegExp(`^${B}/counteroffer-review$`), (r, [id]) => {
    requireAnalyst(r);
    const m = bankCase(id);
    return m.counteroffer ? json(200, bankReview(m.counteroffer, m.bank!.version), { ETag: `"${m.counteroffer.review.version}"` })
      : problem(404, "NOT_FOUND", "Согласование условий ещё не началось.");
  }],
  ["POST", new RegExp(`^${B}/counteroffer-review/revisions$`), async (r, [id]) => {
    const me = requireAnalyst(r);
    const m = bankCase(id);
    const b = m.bank!;
    const demo = m.counteroffer;
    const c = demo && state.partnerCases.find(item => item.item.id === demo.review.current.case_id);
    if (!demo || !c) return problem(404, "NOT_FOUND", "Согласование условий ещё не началось.");
    if (b.assignee !== me.id) return problem(403, "CASE_NOT_ASSIGNED", "Условия может изменить назначенный аналитик.");
    const body = await r.json() as PartnerComponents["schemas"]["CounterofferReplacement"];
    const command = demoReviewRequest(demo.bankRequests, r, body, me.id);
    if (command.replay) return json(200, command.replay, { ETag: `"${command.replay.review.version}"` });
    command.check(demo.review, body);
    if (!["MANUAL_REVIEW", "AGENT_NEGOTIATION"].includes(b.status) || demo.review.current.status === "APPROVED") {
      return problem(409, "COUNTEROFFER_STATE_CONFLICT", "На этом этапе условия менять нельзя.");
    }
    const input = body.offer;
    const product = PRODUCTS.find(item => item.id === input?.product_id);
    const amount = input?.amount?.amount_kopecks;
    if (!product || !isBoundedText(body.bank_explanation, 2000) || !body.bank_explanation.trim() || input?.amount?.currency !== "RUB" ||
      !Number.isSafeInteger(amount) || amount < product.min_amount.amount_kopecks || amount > product.max_amount.amount_kopecks ||
      !Number.isInteger(input.term_months) || input.term_months < product.min_term_months || input.term_months > product.max_term_months ||
      !Number.isInteger(input.rate_bps) || input.rate_bps < 0) return problem(422, "INVALID_COUNTEROFFER", "Проверьте условия новой версии.");
    startDemoCounteroffer(m, c, product, input, body.bank_explanation);
    if (body.internal_comment) audit(m, "ANALYST_DECISION", "ANALYST", undefined, undefined, body.internal_comment, me.id);
    return json(200, command.save(bankReview(demo, b.version)), { ETag: `"${demo.review.version}"` });
  }],
  [
    "POST",
    new RegExp(`^${B}/take$`),
    (r, [id]) => {
      const me = requireAnalyst(r);
      const m = bankCase(id);
      checkVersion(r, m.bank!.version);
      if (m.bank!.status !== "MANUAL_REVIEW") return problem(409, "NOT_MANUAL", "Дело не ждёт ручного решения.");
      if (m.bank!.assignee && m.bank!.assignee !== me.id) return problem(409, "ALREADY_ASSIGNED", "Дело уже взял другой аналитик.");
      m.bank!.assignee = me.id;
      m.bank!.version++;
      audit(m, "CASE_TAKEN", "ANALYST", undefined, undefined, "Дело взято в работу", me.id);
      return json(200, caseView(m, me));
    },
  ],
  [
    "POST",
    new RegExp(`^${B}/decision$`),
    async (r, [id]) => {
      const me = requireAnalyst(r);
      const m = bankCase(id);
      const b = m.bank!;
      checkVersion(r, b.version);
      if (b.status !== "MANUAL_REVIEW" || b.assignee !== me.id) return problem(409, "NOT_ASSIGNED", "Решение может принять только назначенный аналитик.");
      const d = (await r.json()) as AnalystDecisionRequest;
      if (!["APPROVE", "COUNTER", "REQUEST_INFO", "REJECT"].includes(d.outcome)) return problem(422, "INVALID_DECISION", "Неизвестное решение.");
      if (d.info_request?.requirement_ids !== undefined) return problem(422, "PROFILE_V2_NOT_ENABLED", "Этап 1 ещё не подключён.");
      if (!isBoundedText(d.comment, BANK_DECISION_COMMENT_MAX) || !d.comment.trim()) {
        return problem(422, "INVALID_DECISION", `Проверьте внутренний комментарий. Допустимо от 1 до ${BANK_DECISION_COMMENT_MAX} символов.`);
      }
      if (d.public_reason !== undefined && !isBoundedText(d.public_reason, BANK_PUBLIC_REASON_MAX)) {
        return problem(422, "INVALID_DECISION", `Проверьте пояснение для клиента. Допустимо до ${BANK_PUBLIC_REASON_MAX} символов.`);
      }
      if (d.outcome === "REQUEST_INFO") {
        const message = d.info_request?.message ?? "";
        if (!isBoundedText(message, INFO_REQUEST_MESSAGE_MAX) || !message.trim()) {
          return problem(422, "INVALID_DECISION", `Сообщение должно содержать от 1 до ${INFO_REQUEST_MESSAGE_MAX} символов.`);
        }
      }
      if ((d.outcome === "REJECT" || d.outcome === "COUNTER") && !d.public_reason?.trim()) return problem(422, "PUBLIC_REASON_REQUIRED", "Нужна причина для клиента.");
      if (d.outcome === "APPROVE" || d.outcome === "COUNTER") {
        const product = PRODUCTS.find((p) => p.id === d.offer?.product_id);
        if (!product || !d.offer) return problem(422, "PRODUCT_NOT_FOUND", "Продукт оферты не найден.");
        const o = d.offer;
        if (!o.amount || o.amount.currency !== "RUB" || !Number.isSafeInteger(o.amount.amount_kopecks) || o.amount.amount_kopecks <= 0 ||
            !Number.isInteger(o.term_months) || o.term_months < 1 || o.term_months > 2147483647 ||
            !Number.isInteger(o.rate_bps) || o.rate_bps < 0 || o.rate_bps > 2147483647) {
          return problem(422, "INVALID_DECISION", "Некорректные условия предложения.");
        }
        if (o.amount.amount_kopecks < product.min_amount.amount_kopecks || o.amount.amount_kopecks > product.max_amount.amount_kopecks) {
          return problem(422, "OFFER_AMOUNT_OUT_OF_RANGE", `Сумма вне диапазона продукта «${product.name}».`);
        }
        if (o.term_months < product.min_term_months || o.term_months > product.max_term_months) return problem(422, "OFFER_TERM_OUT_OF_RANGE", `Срок вне диапазона продукта «${product.name}».`);
        const missing = product.required_document_types.filter((t) => !m.app.documents.some((x) => x.document_type === t));
        if (missing.length) return problem(422, "DOCUMENTS_MISSING", "Для этого продукта у клиента нет нужных документов. Выберите «Запросить данные».");
        const partner = d.outcome === "COUNTER" && state.partnerCases.find(c => c.item.link?.application_id === id);
        if (partner) {
          audit(m, "ANALYST_DECISION", "ANALYST", undefined, undefined, `${d.outcome}: ${d.comment}`, me.id);
          startDemoCounteroffer(m, partner, product, o, d.public_reason!);
          return json(200, caseView(m, me));
        }
        b.public_reason = d.public_reason;
        const kind = d.outcome === "APPROVE" && product.id === m.app.product_id ? "OFFER" : "COUNTER_OFFER";
        m.app.offer = offer(kind, product, o.amount, o.term_months, o.rate_bps, d.public_reason ?? "Банк одобрил заявку после проверки специалистом.");
        audit(m, "ANALYST_DECISION", "ANALYST", undefined, undefined, `${d.outcome}: ${d.comment}`, me.id);
        move(m, kind, "Решение аналитика", "ANALYST", me.id);
      } else if (d.outcome === "REQUEST_INFO") {
        b.public_reason = d.public_reason;
        b.infoAssignee = me.id;
        m.app.info_request = { id: uuid(), created_at: new Date().toISOString(), ...d.info_request! };
        audit(m, "ANALYST_DECISION", "ANALYST", undefined, undefined, `REQUEST_INFO: ${d.comment}`, me.id);
        move(m, "NEEDS_INFO", "Аналитик запросил данные", "ANALYST", me.id);
      } else {
        b.public_reason = d.public_reason;
        audit(m, "ANALYST_DECISION", "ANALYST", undefined, undefined, `REJECT: ${d.comment}`, me.id);
        move(m, "REJECTED", "Отказ аналитика", "ANALYST", me.id);
      }
      b.assignee = undefined;
      recordTimeline(m);
      return json(200, caseView(m, me));
    },
  ],
  [
    "GET",
    new RegExp(`^${B}/audit$`),
    (r, [id]) => {
      requireAnalyst(r);
      return json(200, { items: bankCase(id).bank!.audit, next_cursor: null });
    },
  ],
  [
    "POST",
    new RegExp(`^${B}/summary$`),
    (r, [id]) => {
      const c = caseView(bankCase(id), requireAnalyst(r));
      const reasons = c.score?.reasons.map((x) => x.code).join(", ") || "нет";
      const text =
        `${c.company.name} просит ${(c.application.amount.amount_kopecks / 100).toLocaleString("ru-RU")} ₽ на ${c.application.term_months} мес. по продукту «${c.product_name}». ` +
        (c.score ? `Оценка риска: grade ${c.score.grade} (${c.score.score}), основные факторы: ${reasons}. ` : "Скоринг ещё не выполнен. ") +
        (c.triggered_rules?.length ? `Сработали правила: ${c.triggered_rules.join(", ")}.` : "Стоп-факторов не найдено.");
      return json(200, { text, source: "template" });
    },
  ],
];

async function sha256(file: File): Promise<string> {
  if (!crypto.subtle) return "0".repeat(64);
  const digest = await crypto.subtle.digest("SHA-256", await file.arrayBuffer());
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

function submitDossier(c: PartnerDemoCase, agent: CurrentUser) {
  const org = c.authorizedOrganization;
  const product = PRODUCTS.find(p => p.id === c.dossier.draft.product_id && p.version === c.dossier.draft.product_version);
  if (!org || state.companies[org]?.profile.inn !== c.prospect.details.inn || !product) throw new ApiError(422, "Проверьте основание представительства и выбранный продукт.");
  const fields = c.dossier.draft.fields;
  const invalid = submitProblems(product, fields, c.dossier.documents);
  if (invalid) throw new ApiError(422, invalid);
  const m = newApp(state, org, product);
  m.app.form = structuredClone(fields) as ClientApplication["form"];
  m.app.documents = structuredClone(c.dossier.documents);
  linkCase(c, org, m.app.id);
  submitToBank(m, agent);
}

async function agentApplication(c: PartnerDemoCase, agent: CurrentUser, req: Request) {
  const m = state.apps.find(item => item.app.id === c.item.link?.application_id && item.orgId === c.authorizedOrganization);
  if (!m) throw new ApiError(404, "Заявка недоступна.");
  const projection = () => {
    const offer = view(m).offer;
    return { application_id: m.app.id, version: m.app.version, status: clientStatus(m),
      documents_url: demoBase + "/cabinet/applications/" + m.app.id + "#documents",
      ...(offer ? { offer: { ...offer, explanation: "Условия банка" } } : {}) };
  };
  if (req.method === "GET") return projection();
  const body = await req.json() as PartnerComponents["schemas"]["AgentApplicationCommand"];
  return command(c.applicationCommands ??= {}, req, agent.id, body, () => {
    checkVersion(req, m.app.version);
    if (body.action === "SUBMIT" && m.draft) {
      const invalid = submitProblems(productOf(m), m.app.form, m.app.documents);
      if (invalid) throw new ApiError(422, invalid);
      submitToBank(m, agent);
    } else if ((body.action === "ACCEPT_OFFER" || body.action === "DECLINE_OFFER") && clientStatus(m) === "OFFER_AVAILABLE" &&
        m.app.offer && m.app.offer.id === body.offer_id && !m.event) {
      m.event = { type: body.action === "ACCEPT_OFFER" ? "ACCEPT" : "DECLINE", at: later(), agentId: agent.id };
      touch(m);
    } else throw new ApiError(409, "Действие по заявке недоступно.");
    return { result: projection(), version: m.app.version };
  }).result;
}

function partnerContext() {
  return {
    settlement: state.settlement, failDocument: activeScenario?.id === "commission-retry",
    cases: state.partnerCases, prospects: state.prospects, products: PRODUCTS.map(publicProduct),
    members: users.filter(u => u.role === "AGENT").map((u, i) => ({
      agent_id: u.id, display_name: u.full_name, role: i === 0 ? "MANAGER" as const : "MEMBER" as const, active: true,
    })),
    submitDossier, application: agentApplication,
    attach: (id: string, doc: DocumentMetadata) => {
      const m = state.apps.find(v => v.app.id === id);
      if (!m) throw new ApiError(404, "Заявка недоступна.");
      m.app.documents = [...m.app.documents.filter(d => d.document_type !== doc.document_type), doc];
      touch(m);
    },
    draft: (id: string) => state.apps.some(m => m.app.id === id && m.draft),
    counteroffer: async (c: PartnerDemoCase, me: CurrentUser, req: Request, decision: boolean) => {
      const m = state.apps.find(app => app.app.id === c.item.link?.application_id);
      const demo = m?.counteroffer;
      if (!m?.bank || !demo) return problem(404, "NOT_FOUND", "Согласование условий ещё не началось.");
      if (!decision) return json(200, demo.review, { ETag: `"${demo.review.version}"` });
      const body = await req.json() as PartnerComponents["schemas"]["CounterofferDecisionInput"];
      if (c.item.assigned_agent_id !== me.id || c.item.status !== "LINKED") return problem(404, "NOT_FOUND", "Дело недоступно.");
      return json(202, submitDemoDecision(demo, req, body, me.id, m.bank.status, Date.now()));
    },
    funding: (id: string) => {
      const m = state.apps.find(m => m.app.id === id && m.bank?.status === "DISBURSED");
      if (m?.app.offer && m.app.loan_id) return { amount: m.app.offer.amount.amount_kopecks, loan: m.app.loan_id,
        posting: m.postingId ?? m.app.id, at: m.app.updated_at };
    },
  };
}

function statementLines(company: FinancialCompany, asOf: Date, old = false) {
  const end = new Date(Date.UTC(asOf.getUTCFullYear(), asOf.getUTCMonth() - (old ? 2 : 0), 0));
  const first = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth() - 11, 1));
  const revenue = company.revenue_12m.amount_kopecks / 100;
  const profit = company.profit_12m.amount_kopecks / 100;
  const opening = 500000;
  return [company.name + ", ИНН " + company.inn, "Период " + first.toISOString().slice(0, 10) + " — " + end.toISOString().slice(0, 10),
    "Начальный остаток " + opening + " ₽", "Поступления " + revenue + " ₽", "Списания " + (revenue - profit) + " ₽",
    "Конечный остаток " + (opening + profit) + " ₽", "Обязательства " + company.obligations.amount_kopecks / 100 + " ₽"];
}

export function downloadScenarioStatement(scenario: Scenario) {
  const company = state.companies[ORG[scenario.company]].profile;
  if (!hasLegacyFinancials(company)) return;
  const link = document.createElement("a");
  link.download = "demo-statement.pdf";
  link.href = "data:application/pdf;base64," + renderPage("Учебная банковская выписка", statementLines(company, new Date()));
  link.click();
}

async function scenarioDocuments(company: CompanyProfile, product: Product, at: string, files: Record<string, string>) {
  if (!hasLegacyFinancials(company)) throw new Error("Требуются исходные финансовые данные.");
  return Promise.all(product.required_document_types.map(async type => {
    const lines = type === "BANK_STATEMENT" ? ["Учебная банковская выписка", ...statementLines(company, new Date(at), company.inn === "5401010012")]
      : ["Учебный бизнес-план", company.name, "Финансирование закупки материалов. Запрос 7 000 000 ₽ на 12 месяцев.",
        "Выручка за год " + company.revenue_12m.amount_kopecks / 100 + " ₽."];
    const file = new File([lines.join("\n")], type.toLowerCase() + ".txt", { type: "text/plain" });
    const doc = demoDoc(type, file.name, at);
    doc.content_type = file.type;
    doc.size_bytes = file.size;
    doc.sha256 = await sha256(file);
    files[doc.id] = btoa(String.fromCharCode(...new Uint8Array(await file.arrayBuffer())));
    return doc;
  }));
}

async function prepareScenario(scenario: Scenario) {
  state = seed();
  state.apps = [];
  if (scenario.id.startsWith("commission")) state.settlement = { commands: {} };
  state.companies[ORG.bakery] = { version: 1, profile: profile("7707083893", "ООО «Северная пекарня»", "2019-04-15", "10.71", 12000000, 1500000, 1200000) };
  const borrower = users.find(u => u.email === scenarioAccount(scenario, "client"))!;
  const org = borrower.orgId!;
  if (scenario.id === "agent-counteroffer") {
    state.companies[org].profile = profile("6671160003", borrower.organization!.name, "2018-11-05", "25.62", 3_600_000, 400_000, 2_100_000);
  }
  const counter = ["counter", "counter-apply"].includes(scenario.id);
  const product = PRODUCTS[counter ? 1 : 0];
  const fields = { amount: rub(counter ? 7000000 : 1000000), term_months: 12, purpose: "WORKING_CAPITAL" as const };
  if (isPartnerScenario(scenario)) {
    const agent = users.find(u => u.role === "AGENT")!;
    const lead = prospect({ company_name: borrower.organization!.name, inn: borrower.organization!.inn });
    const c = openCase(lead, agent.id);
    state.prospects.push(lead);
    state.partnerCases.push(c);
    c.item.assigned_agent_id = agent.id;
    c.item.status = "IN_PROGRESS";
    c.dossier.draft = { product_id: product.id, product_version: product.version, fields, request_from_client: [] };
    c.authorizedOrganization = org;
    c.dossier.documents = await scenarioDocuments(state.companies[org].profile, product, c.item.created_at, c.files);
    setOptions(c.dossier, product);
    if (["private", "delegated"].includes(scenario.id)) {
      const item = c.dossier.collection_options.find(option => option.item.document_type === "BANK_STATEMENT")!.item;
      if (scenario.id === "private") c.dossier.draft.request_from_client = [item];
      submitDossier(c, agent);
      requestItem(c, item, scenario.id === "delegated");
    }
    state.focusId = c.item.id;
    return;
  }

  const amounts = scenario.id === "multiple" ? [fields.amount, rub(500000)] : [fields.amount];
  for (const amount of amounts) {
    const m = newApp(state, org, product);
    state.focusId ??= m.app.id;
    m.app.form = { ...fields, amount };
    if (scenario.id === "line") m.app.form.credit_request = { financing_mode: "NON_REVOLVING_LINE", securities: [] };
    if (scenario.id !== "correct") {
      m.app.documents = await scenarioDocuments(m.app.company, product, m.app.created_at, m.files = {});
    }
    recordTimeline(m);
  }
}

// Entry links are full navigations so no reads or auth state survive a role switch.
export async function enterScenario(scenario: Scenario, path: string, hash = "") {
  if (activeScenario?.id !== scenario.id) return;
  if (hash === "#documents" && isPartnerScenario(scenario)) {
    const borrower = users.find(user => user.email === scenarioAccount(scenario, "client"));
    if (borrower?.orgId && state.partnerCases.some(c => c.item.link && c.item.link.org_id === borrower.orgId &&
        path === "/cabinet/applications/" + c.item.link.application_id)) {
      state.session = borrower.id;
      save();
    }
  }
  const invitationPath = /^\/cabinet\/partner-invitation(?:\/([^/]+))?\/?$/.exec(path);
  if (invitationPath && (hash || !invitationPath[1])) {
    let token = "";
    try { token = decodeURIComponent(hash.slice(1)); } catch { /* Invalid link. */ }
    const c = state.partnerCases.find(c => c.invitation?.invitation_token === token);
    const inv = c?.invitation?.invitation;
    const borrower = users.find(u => u.role === "CLIENT" && u.can_submit && u.organization?.inn === c?.prospect.details.inn);
    if (!c || !inv || !borrower || (invitationPath[1] && invitationPath[1] !== inv.id) ||
        !["PENDING", "LINKING", "LINKED"].includes(inv.status) ||
        !(Date.parse(inv.expires_at) > Date.now()) || inv.dossier_version !== c.dossier.version) {
      throw new ApiError(404, "Приглашение недействительно, отозвано или устарело. Откройте заявку из кабинета клиента.");
    }
    state.session = borrower.id;
    save();
    return "/cabinet/partner-invitation/" + inv.id + hash;
  }
  const start = path === "/start" || path === "/start/agent";
  const expire = scenario.id === "expired" && path === "/end-of-term";
  const role = expire ? "client" : start ? scenario.start : path.match(/^\/as\/(\w+)$/)?.[1] as Participant | undefined;
  if (!role || !scenario.participants.includes(role)) return;
  if (start) {
    for (const key of Object.keys(sessionStorage)) {
      if (key.startsWith(demoCachePrefix)) sessionStorage.removeItem(key);
    }
  }
  if (start || !state.focusId) await prepareScenario(scenario);
  if (expire) {
    const m = state.apps.find(item => item.app.id === state.focusId);
    if (m?.bank?.status === "OFFER" && m.app.offer) {
      tick(Date.parse(m.app.offer.expires_at) + 1);
    }
  }
  const user = users.find(u => u.email === scenarioAccount(scenario, role))!;
  state.session = user.id;
  save();
  if (isPartnerScenario(scenario)) {
    const c = state.partnerCases.find(c => c.item.id === state.focusId)!;
    if (role === "admin") return state.settlement?.statement ? "/bank/partner-settlements/statements/" + state.settlement.statement.id : "/bank/partner-settlements";
    if (role === "agent" && state.settlement?.statement) return "/agent/wallet/statements/" + state.settlement.statement.id;
    if (role === "analyst") {
      const application = state.apps.find(m => m.app.id === c.item.link?.application_id);
      return application ? (application.draft ? "/bank/intakes/" : "/bank/cases/") + application.app.id : "/bank";
    }
    if (role === "client") {
      if (c.item.link) return "/cabinet/applications/" + c.item.link.application_id;
      if (c.invitation) return "/cabinet/partner-invitation/" + c.invitation.invitation.id;
      return "/cabinet";
    }
    if (role === "colleague" && c.item.assigned_agent_id !== user.id) return "/agent/portfolio";
    return "/agent/portfolio/" + c.item.id;
  }
  if (role === "client" && scenario.id === "multiple") return "/cabinet";
  if (role === "analyst" && state.apps.find(m => m.app.id === state.focusId)?.draft) return "/bank";
  return (role === "client" ? "/cabinet/applications/" : "/bank/cases/") + state.focusId;
}

let state: State = load();

export const assistanceCommands = createAssistanceCommands({
  actor: () => {
    tick();
    const user = users.find(item => item.id === state.session);
    if (!user) throw new ApiError(401, "Войдите в кабинет, чтобы продолжить.");
    return user;
  },
  records: () => state.assistances,
  agents: users.filter(user => user.role === "AGENT"),
  products: PRODUCTS.map(publicProduct),
  application: assistanceApplication,
  createDraft: createAssistedDraft,
  applyPackage: applyAssistancePackage,
  bankCaseExists: id => state.apps.some(item => item.app.id === id && item.bank),
  hash: sha256,
  save,
});

let pendingDemoRequest: Promise<unknown> = Promise.resolve();
export function mockFetch(request: Request): Promise<Response> {
  if (!activeScenario) return handleMockFetch(request);
  // Keep snapshot reads and asynchronous writes together, including across tabs.
  const response = pendingDemoRequest.then(async () =>
    typeof navigator !== "undefined" && navigator.locks
      ? navigator.locks.request(KEY, () => handleMockFetch(request))
      : handleMockFetch(request));
  pendingDemoRequest = response.catch(() => undefined);
  return response;
}

async function handleMockFetch(request: Request): Promise<Response> {
  const path = new URL(request.url).pathname;
  await new Promise((r) => setTimeout(r, 120));
  // Another tab may have changed a dossier or revoked an invitation.
  if (activeScenario) state = load();
  tick();
  if (/^\/api\/(agent\/(partner(?:-products|-cases)?|prospects|wallet)|client\/partner-invitations|backoffice\/partner-(?:intakes|settlements))(?:\/|$)/.test(path) ||
      /^\/api\/(?:client|backoffice)\/applications\/[^/]+\/(?:partner-collection(?:\/|$)|documents\/[^/]+\/content$)/.test(path)) {
    try {
      const file = /^\/api\/(client|backoffice)\/applications\/([^/]+)\/documents\/([^/]+)\/content$/.exec(path);
      if (file && request.method === "GET") {
        const [, role, id, docId] = file;
        const m = state.apps.find(a => a.app.id === id);
        if (m?.files?.[docId]) {
          if (role === "client") ownApp(requireClient(request), id);
          else { requireAnalyst(request); bankCase(id); }
          const doc = m.app.documents.find(d => d.id === docId)!;
          return new Response(Uint8Array.from(atob(m.files[docId]), c => c.charCodeAt(0)), { headers: { "Content-Type": doc.content_type! } });
        }
      }
      const result = await partnerRequest(partnerContext(), principal(request), request);
      if (request.method !== "GET" || path.endsWith("/content")) save();
      return result instanceof Response ? result : json(200, result);
    } catch (err) {
      if (err instanceof Fail) return err.response;
      return problem(err instanceof ApiError ? err.status : 500, err instanceof ApiError ? err.code ?? "PARTNER_DEMO" : "PARTNER_DEMO", err instanceof Error ? err.message : "Ошибка демо.");
    }
  }
  for (const [method, pattern, handler] of routes) {
    const match = pattern.exec(path);
    if (match && method === request.method) {
      try {
        const response = await handler(request, match.slice(1));
        save();
        return response;
      } catch (e) {
        if (e instanceof Fail) return e.response;
        if (e instanceof ApiError) return problem(e.status, e.code ?? "MOCK_ERROR", e.message);
        return problem(500, "MOCK_ERROR", String(e));
      }
    }
  }
  return problem(404, "NOT_FOUND", `Mock: ${request.method} ${path} не описан.`);
}
