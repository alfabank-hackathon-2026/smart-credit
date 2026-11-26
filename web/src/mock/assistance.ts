import { ApiError } from "../api/problem";
import type { CurrentUser, DocumentMetadata, DocumentType, Product } from "../api/types";
import { PURPOSE_DESCRIPTION_MAX, isBoundedText, validatePurposeDescription } from "../lib/applicationValidation";
import { uuid } from "../lib/util";
import {
  AGENT_CAPACITY, ASSIGNMENT_WINDOW_MS, type AssistanceApplication, type AssistanceCase,
  type BankAttribution, type ChangeSet, type CloseReason, type NeedFields, type PackagePatch,
  type PackageReview, type ProductChoice, type ProductMatch, type RecommendationInput,
} from "../assistance/model";
import { assignmentStage, changeSetStatus, needFromForm, occupiesAgentSlot } from "../assistance/rules";
import { documentFileName, documentUploadError } from "../assistance/documentUpload";
import { misfit } from "../lib/productFit";
import { MAX_NEED_TERM_MONTHS } from "../pages/client/clientAssistanceState";

export type StoredAssistance = Omit<AssistanceCase, "application" | "agentName"> & {
  applicationId?: string;
  agentId?: string;
  preparedApplicationId?: string;
  attempted: string[];
  priorAttempts?: { agentId: string; stage: "DECLINED" | "EXPIRED"; expiresAt?: string }[];
  activatesAt?: number;
  recommendationSourceVersion?: number;
  recommendationNeedVersion?: number;
  confirmed?: BankAttribution;
  revisions?: { recommendations: NonNullable<AssistanceCase["recommendation"]>[]; packages: ChangeSet[] };
};

type Agent = Pick<CurrentUser, "id" | "full_name">;

type DemoData = {
  actor: () => CurrentUser;
  records: () => StoredAssistance[];
  agents: Agent[];
  products: Product[];
  application: (org: string, id: string) => AssistanceApplication | undefined;
  createDraft: (org: string, product: Product, need: NeedFields) => string;
  applyPackage: (current: AssistanceApplication, changes: ChangeSet, action: PackageReview, user: CurrentUser) => void;
  bankCaseExists: (id: string) => boolean;
  hash: (file: File) => Promise<string>;
  save: () => void;
};

const nowISO = () => new Date().toISOString();
const conflict = (message: string) => new ApiError(409, message);
const invalid = (message: string) => new ApiError(422, message);
const missing = () => new ApiError(404, "Сопровождение не найдено или недоступно.");
const forbidden = () => new ApiError(403, "У вашей учётной записи нет доступа к этому действию.");
const terminal = new Set(["DISBURSED", "REJECTED", "CLOSED"]);

function addHistory(record: StoredAssistance, text: string) {
  record.history.push({ at: nowISO(), text });
}

export function makeAssistance(orgId: string, company: string, need: NeedFields, applicationId?: string): StoredAssistance {
  return {
    id: uuid(), orgId, company, need, needVersion: 1, stage: "QUEUED", applicationId,
    attempted: [], history: [{ at: nowISO(), text: "Клиент запросил помощь" }], coins: [],
  };
}

function close(record: StoredAssistance, reason: CloseReason, text: string) {
  record.stage = "CLOSED";
  record.closeReason = reason;
  if (record.recommendation?.status === "AWAITING_CLIENT" || record.recommendation?.status === "STALE") record.recommendation.status = "CANCELLED";
  if (record.changeSet && ["DRAFT", "AWAITING_CLIENT", "STALE"].includes(record.changeSet.status)) record.changeSet.status = "CANCELLED";
  addHistory(record, text);
}

function finishAttempt(record: StoredAssistance, stage: "DECLINED" | "EXPIRED") {
  if (!record.agentId) return;
  record.priorAttempts ??= [];
  record.priorAttempts.push({ agentId: record.agentId, stage, expiresAt: record.expiresAt });
}

function validateNeed(need: NeedFields) {
  const numeric = [need.requested_amount_kopecks, need.requested_term_months, need.max_payment_kopecks, need.minimum_useful_amount_kopecks];
  if (numeric.some(value => value !== undefined && (!Number.isSafeInteger(value) || value <= 0))) {
    throw invalid("Сумма, срок и платёж должны быть положительными.");
  }
  if ((need.requested_term_months ?? 0) > MAX_NEED_TERM_MONTHS) {
    throw invalid(`Укажите срок от 1 до ${MAX_NEED_TERM_MONTHS} месяцев.`);
  }
  if ((need.minimum_useful_amount_kopecks ?? 0) > (need.requested_amount_kopecks ?? Infinity)) {
    throw invalid("Минимальная сумма не может быть больше запрошенной.");
  }
  if (!isBoundedText(need.purpose_description ?? "", PURPOSE_DESCRIPTION_MAX)) {
    throw invalid("Пояснение цели должно содержать не больше 1000 символов.");
  }
}

function validateText(value: string, label: string) {
  if (!isBoundedText(value, 1000) || !value.trim()) throw invalid(label + " должно содержать от 1 до 1000 символов.");
  return value.trim();
}

function applicationFields(application: AssistanceApplication): PackagePatch {
  return {
    amountKopecks: application.form?.amount?.amount_kopecks,
    termMonths: application.form?.term_months,
    purpose: application.form?.purpose,
    purposeDescription: application.form?.purpose_description,
    ...application.profile,
  };
}

export function createAssistanceCommands(data: DemoData) {
  function findApplication(record: StoredAssistance) {
    return record.applicationId ? data.application(record.orgId, record.applicationId) : undefined;
  }

  function award(record: StoredAssistance, stage: "SUBMISSION" | "TERMINAL", text: string) {
    const applicationId = record.applicationId;
    if (!applicationId || !record.agentId || record.stage !== "ACTIVE") return;
    const ownsStage = (row: StoredAssistance, expected: typeof stage) => row.coins.some(entry =>
      (entry.applicationId ?? row.applicationId) === applicationId &&
      (entry.stage ?? (entry.amount === 60 ? "SUBMISSION" : "TERMINAL")) === expected);
    const records = data.records();
    if (records.some(row => ownsStage(row, stage))) return;
    if (stage === "TERMINAL" && !ownsStage(record, "SUBMISSION")) return;
    record.coins.push({ amount: stage === "SUBMISSION" ? 60 : 40, stage, applicationId, assistanceId: record.id, at: nowISO(), text });
  }

  function sync() {
    let changed = false;
    const records = data.records();
    const now = Date.now();
    for (const record of records) {
      if (record.stage === "CLOSED") continue;
      const application = findApplication(record);
      if (record.applicationId && !application) {
        close(record, "DRAFT_DELETED", "Клиент удалил черновик и доступ закрыт");
        changed = true;
        continue;
      }
      if (application && terminal.has(application.status)) {
        if (application.status === "DISBURSED") award(record, "TERMINAL", "Кредит выдан");
        if (application.status === "REJECTED" && application.publicReason?.trim()) {
          award(record, "TERMINAL", "Банк отказал по заявке");
        }
        close(record, "APPLICATION_TERMINAL", "Рассмотрение заявки завершено");
        changed = true;
        continue;
      }
      const stage = assignmentStage(record, now);
      if (stage !== record.stage) {
        record.stage = stage;
        if (stage === "EXPIRED") finishAttempt(record, stage);
        addHistory(record, stage === "EXPIRED" ? "Истёк срок ответа на назначение" : "Агент получил доступ к сопровождению");
        changed = true;
      }
      if (record.changeSet && application) {
        const status = changeSetStatus(record.changeSet, application.version, application.infoRequest?.id);
        if (status !== record.changeSet.status) {
          record.changeSet.status = status;
          addHistory(record, "Данные заявки изменились, пакет нужно обновить");
          changed = true;
        }
      }
      const recommendation = record.recommendation;
      if (recommendation?.status === "AWAITING_CLIENT" &&
          (record.recommendationNeedVersion !== record.needVersion ||
           record.recommendationSourceVersion !== application?.version ||
           recommendation.options.some(option => !data.products.some(product => product.id === option.product.id && product.version === option.product.version)))) {
        recommendation.status = "STALE";
        addHistory(record, "Исходные данные изменились, рекомендацию нужно обновить");
        changed = true;
      }
    }

    for (const record of records) {
      if (!["QUEUED", "DECLINED", "EXPIRED"].includes(record.stage)) continue;
      const available = data.agents
        .filter(agent => !record.attempted.includes(agent.id))
        .map(agent => ({
          agent,
          slots: records.filter(item => item.agentId === agent.id && occupiesAgentSlot(item.stage)).length,
          lastOffer: Math.max(0, ...records.filter(item => item.agentId === agent.id).map(item => Date.parse(item.expiresAt ?? "") || 0)),
        }))
        .filter(({ slots }) => slots < AGENT_CAPACITY)
        .sort((a, b) => a.slots - b.slots || a.lastOffer - b.lastOffer || a.agent.id.localeCompare(b.agent.id))[0];
      if (!available) continue;
      record.stage = "OFFERED";
      record.agentId = available.agent.id;
      record.attempted.push(available.agent.id);
      record.expiresAt = new Date(now + ASSIGNMENT_WINDOW_MS).toISOString();
      addHistory(record, "Агенту отправлено назначение");
      changed = true;
    }
    if (changed) data.save();
  }

  function project(record: StoredAssistance, role: CurrentUser["role"]): AssistanceCase {
    const working = role === "CLIENT" || record.stage === "ACTIVE";
    return structuredClone({
      id: record.id,
      orgId: record.orgId,
      company: working ? record.company : "Запрос на сопровождение",
      agentName: working && ["ACTIVE", "CLOSED"].includes(record.stage) ? data.agents.find(agent => agent.id === record.agentId)?.full_name : undefined,
      stage: record.stage,
      expiresAt: record.expiresAt,
      closeReason: record.closeReason,
      need: working ? record.need : {},
      needVersion: record.needVersion,
      application: working ? findApplication(record) : undefined,
      recommendation: working ? record.recommendation : undefined,
      changeSet: working && (role === "AGENT" || record.changeSet?.status !== "DRAFT") ? record.changeSet : undefined,
      history: working || record.stage === "CLOSED" ? record.history : [],
      coins: role === "AGENT" ? record.coins : [],
    });
  }

  function get(id: string, role: "AGENT" | "CLIENT") {
    const user = data.actor();
    if (user.role !== role) throw forbidden();
    sync();
    const record = data.records().find(candidate => candidate.id === id &&
      (role === "AGENT" ? candidate.agentId === user.id : candidate.orgId === user.organization?.id));
    if (!record) throw missing();
    return { record, user };
  }

  function active(id: string, role: "AGENT" | "CLIENT") {
    const { record, user } = get(id, role);
    if (record.stage === "CLOSED") throw new ApiError(410, "Сопровождение завершено. Доступ закрыт.");
    if (record.stage !== "ACTIVE") throw conflict("Доступ ещё не открыт. Обновите сопровождение.");
    return { record, user };
  }

  function result(record: StoredAssistance, role: "CLIENT" | "AGENT") {
    data.save();
    return project(record, role);
  }

  function matches(record: StoredAssistance): ProductMatch[] {
    const need = record.need;
    return data.products.map(product => ({
      product,
      limitation: misfit(product, need.requested_amount_kopecks, need.requested_term_months, need.purpose) ?? undefined,
    }));
  }

  function preparePackage(id: string, applicationVersion: number, version?: number) {
    const { record } = active(id, "AGENT");
    const application = findApplication(record);
    if (!application || (application.status !== "DRAFT" && !application.infoRequest)) {
      throw conflict("Заявка пока не доступна для подготовки пакета.");
    }
    if (applicationVersion !== application.version) throw conflict("Заявка изменилась. Откройте её заново.");
    const old = record.changeSet;
    if (old?.status === "AWAITING_CLIENT") throw conflict("Клиент ещё не проверил пакет.");
    if (version !== undefined && version !== old?.version) throw conflict("Пакет изменился. Обновите страницу.");
    if (version === undefined && old?.status === "DRAFT") throw conflict("Уже есть черновик пакета. Обновите страницу.");
    const reusable = old?.status === "DRAFT";
    const next: ChangeSet = {
      status: "DRAFT",
      context: application.status === "NEEDS_INFO" ? "INFO_RESPONSE" : "SUBMISSION",
      applicationVersion,
      requestId: application.infoRequest?.id,
      version: (old?.version ?? 0) + 1,
      before: reusable ? old.before : applicationFields(application),
      patch: reusable ? old.patch : {},
      documents: reusable ? old.documents : [],
    };
    return { record, application, next };
  }

  function storePackage(record: StoredAssistance, next: ChangeSet) {
    if (record.changeSet && record.changeSet.status !== "DRAFT") {
      record.revisions ??= { packages: [], recommendations: [] };
      record.revisions.packages.push(record.changeSet);
    }
    record.changeSet = next;
    return result(record, "AGENT");
  }

  return {
    sync,
    list(): AssistanceCase[] {
      const user = data.actor();
      if (user.role !== "CLIENT" && user.role !== "AGENT") throw forbidden();
      sync();
      if (user.role === "CLIENT") return data.records().filter(item => item.orgId === user.organization?.id).map(item => project(item, "CLIENT"));
      return data.records().flatMap(item => {
        if (item.agentId === user.id) return [project(item, "AGENT")];
        const previous = item.priorAttempts?.slice().reverse().find(attempt => attempt.agentId === user.id);
        return previous ? [project({ ...item, ...previous, closeReason: undefined, coins: [] }, "AGENT")] : [];
      });
    },
    request(need: NeedFields, applicationId?: string): AssistanceCase {
      const user = data.actor();
      if (user.role !== "CLIENT" || !user.organization) throw forbidden();
      sync();
      const application = applicationId ? data.application(user.organization.id, applicationId) : undefined;
      if (applicationId && application?.status !== "DRAFT") throw conflict("Запросите помощь из доступного черновика.");
      const existing = applicationId && data.records().find(item =>
        item.orgId === user.organization?.id && item.applicationId === applicationId && item.stage !== "CLOSED");
      if (existing) return project(existing, "CLIENT");
      const fields = { ...needFromForm(application?.form), ...application?.preferences, ...need };
      const record = makeAssistance(user.organization.id, user.organization.name, fields, applicationId);
      validateNeed(record.need);
      data.records().push(record);
      sync();
      return result(record, "CLIENT");
    },
    decide(id: string, action: "accept" | "decline") {
      const { record } = get(id, "AGENT");
      if (record.stage !== "OFFERED") throw conflict("Назначение больше недоступно. Обновите список.");
      if (action === "accept") {
        record.stage = "PENDING_ACTIVATION";
        record.activatesAt = Date.now() + 1400;
        addHistory(record, "Агент принял назначение. Ожидается открытие доступа");
      } else {
        record.stage = "DECLINED";
        finishAttempt(record, record.stage);
        addHistory(record, "Агент отказался от назначения");
      }
      return result(record, "AGENT");
    },
    cancel(id: string) {
      const { record } = get(id, "CLIENT");
      if (record.stage !== "CLOSED") close(record, "CLIENT_CANCELLED", "Клиент прекратил сопровождение");
      return result(record, "CLIENT");
    },
    retry(id: string) {
      const { record } = get(id, "CLIENT");
      if (record.stage === "DECLINED" || record.stage === "EXPIRED") {
        record.attempted = record.agentId ? [record.agentId] : [];
        record.stage = "QUEUED";
        record.expiresAt = undefined;
        addHistory(record, "Клиент повторил поиск агента");
        sync();
      }
      return result(record, "CLIENT");
    },
    updateNeed(id: string, version: number, need: NeedFields) {
      const { record } = get(id, "CLIENT");
      const application = findApplication(record);
      if (record.stage === "CLOSED" || record.needVersion !== version || (application && application.status !== "DRAFT")) {
        throw conflict("Запрос изменился или закрыт. Обновите страницу.");
      }
      validateNeed(need);
      record.need = need;
      record.needVersion++;
      addHistory(record, "Клиент уточнил потребность");
      sync();
      return result(record, "CLIENT");
    },
    catalog(id: string) {
      return structuredClone(matches(active(id, "AGENT").record));
    },
    recommend(id: string, input: RecommendationInput) {
      const { record } = active(id, "AGENT");
      const application = findApplication(record);
      if (record.needVersion !== input.needVersion || (application && application.status !== "DRAFT")) throw conflict("Потребность или заявка уже изменились.");
      if (record.recommendation?.status === "AWAITING_CLIENT") throw conflict("Клиент ещё не проверил рекомендацию.");
      const need = record.need;
      if (!need.purpose || !need.requested_amount_kopecks || !need.requested_term_months) throw invalid("Сначала уточните цель, сумму и срок.");
      const invalidPurpose = validatePurposeDescription(need.purpose, need.purpose_description);
      if (invalidPurpose) throw invalid(invalidPurpose);
      const rows = matches(record);
      const options = rows.filter(item => input.productIds.includes(item.product.id));
      if (input.productVersions && options.some(({ product }) => input.productVersions?.[product.id] !== product.version)) {
        throw conflict("Каталог изменился. Сравните актуальные варианты.");
      }
      const selected = options.find(item => item.product.id === input.selectedProductId);
      if (input.kind === "PRODUCTS" && (options.length < 1 || options.length > 3 || options.length !== input.productIds.length || !selected || selected.limitation)) {
        throw invalid("Выберите подходящий продукт и добавьте не более двух вариантов для сравнения.");
      }
      if (input.kind === "NO_MATCH" && rows.some(item => !item.limitation)) throw invalid("В каталоге есть продукты, подходящие под запрос.");
      const reason = validateText(input.reason, "Обоснование");
      const previous = record.recommendation;
      if (previous) {
        record.revisions ??= { packages: [], recommendations: [] };
        record.revisions.recommendations.push(previous);
      }
      record.recommendation = {
        version: (previous?.version ?? 0) + 1, status: "AWAITING_CLIENT", reason, kind: input.kind,
        options: input.kind === "PRODUCTS" ? options : [], selectedProductId: input.kind === "PRODUCTS" ? input.selectedProductId : undefined,
      };
      record.recommendationNeedVersion = record.needVersion;
      record.recommendationSourceVersion = application?.version;
      addHistory(record, input.kind === "NO_MATCH" ? "Агент сообщил, что подходящих продуктов нет" : "Агент отправил рекомендацию");
      return result(record, "AGENT");
    },
    reviewRecommendation(id: string, version: number, choice: ProductChoice) {
      const { record } = active(id, "CLIENT");
      const rec = record.recommendation;
      if (!rec || rec.version !== version) throw conflict("Рекомендация изменилась. Откройте её заново.");
      const application = findApplication(record);
      if (rec.status === "ACCEPTED" && "productId" in choice && application?.productId === choice.productId) return project(record, "CLIENT");
      if (rec.status !== "AWAITING_CLIENT") throw conflict("Рекомендация больше не действует. Попросите агента обновить её.");
      if ("comment" in choice) {
        rec.comment = validateText(choice.comment, "Пояснение");
        rec.status = "REJECTED";
        addHistory(record, "Клиент вернул рекомендацию агенту");
        return result(record, "CLIENT");
      }
      const option = rec.options.find(item => item.product.id === choice.productId && !item.limitation);
      if (!option || (application && application.status !== "DRAFT")) throw conflict("Этот вариант больше недоступен.");
      if (application && application.productId !== choice.productId && !choice.move) {
        throw conflict("Подтвердите перенос сопровождения на новый черновик.");
      }
      if (!application || application.productId !== choice.productId) {
        const nextId = data.createDraft(record.orgId, option.product, record.need);
        record.applicationId = nextId;
        if (application) addHistory(record, "Сопровождение перенесено на новый черновик. Исходный сохранён");
      }
      rec.status = "ACCEPTED";
      record.preparedApplicationId = record.applicationId;
      addHistory(record, "Клиент подтвердил выбор продукта");
      return result(record, "CLIENT");
    },
    savePackage(id: string, applicationVersion: number, patch: PackagePatch, publish: boolean, version?: number) {
      const { record, next } = preparePackage(id, applicationVersion, version);
      if (patch.purposeDescription !== undefined || (publish && patch.purpose !== undefined)) {
        const purpose = publish ? patch.purpose ?? next.before.purpose : undefined;
        const error = validatePurposeDescription(purpose, patch.purposeDescription ?? next.before.purposeDescription);
        if (error) throw invalid(error);
      }
      next.patch = patch;
      if (publish) {
        if (next.context === "SUBMISSION" &&
            !Object.entries(patch).some(([key, value]) => value !== undefined && value !== next.before[key as keyof PackagePatch]) && !next.documents.length) {
          throw invalid("Предложите изменение или приложите документ.");
        }
        next.status = "AWAITING_CLIENT";
        addHistory(record, next.context === "INFO_RESPONSE" ? "Агент подготовил ответ банку" : "Агент передал пакет клиенту");
      }
      return storePackage(record, next);
    },
    async uploadPackageDocument(id: string, applicationVersion: number, type: DocumentType, file: File, version?: number) {
      const current = preparePackage(id, applicationVersion, version);
      if (!current.application.documentTypes.includes(type)) throw invalid("Этот вид документа сейчас не требуется.");
      const error = await documentUploadError(file);
      if (error) throw invalid(error);
      const hash = await data.hash(file);
      // Access and versions may have changed while the file was read.
      const { record, application, next } = preparePackage(id, applicationVersion, version);
      if (!application.documentTypes.includes(type)) throw invalid("Этот вид документа сейчас не требуется.");
      const document: DocumentMetadata = { id: uuid(), document_type: type, file_name: documentFileName(file.name), uploaded_at: nowISO(), sha256: hash, is_mock: true };
      next.documents = [...next.documents.filter(item => item.document_type !== type), document];
      return storePackage(record, next);
    },
    removePackageDocument(id: string, version: number, documentId: string) {
      const { record } = active(id, "AGENT");
      const previous = record.changeSet;
      if (!previous || previous.status !== "DRAFT" || version !== previous.version) throw conflict("Пакет изменился. Откройте его заново.");
      const { next } = preparePackage(id, previous.applicationVersion, version);
      next.documents = next.documents.filter(document => document.id !== documentId);
      return storePackage(record, next);
    },
    reviewPackage(id: string, version: number, action: PackageReview, comment?: string) {
      const { record, user } = active(id, "CLIENT");
      const changeSet = record.changeSet;
      if (!changeSet || changeSet.version !== version) throw conflict("Пакет изменился. Откройте его заново.");
      if (changeSet.status === "APPLIED" && changeSet.appliedAction === action) return project(record, "CLIENT");
      const application = findApplication(record);
      if (changeSet.status !== "AWAITING_CLIENT" || !application) throw conflict("Пакет устарел. Попросите агента обновить его.");
      if (action === "return") {
        changeSet.comment = validateText(comment ?? "", "Пояснение");
        changeSet.status = "REJECTED";
        addHistory(record, "Клиент вернул пакет агенту");
        return result(record, "CLIENT");
      }
      if (action === "submit" && !user.can_submit) throw new ApiError(403, "У вас нет права отправлять заявки.", "SUBMIT_NOT_ALLOWED");
      if ((action === "answer") !== (changeSet.context === "INFO_RESPONSE")) throw conflict("Выберите действие для этого пакета.");
      data.applyPackage(application, changeSet, action, user);
      changeSet.status = "APPLIED";
      changeSet.appliedAction = action;
      if (changeSet.context === "SUBMISSION") record.preparedApplicationId = application.id;
      const text = action === "submit" ? "Клиент подтвердил пакет и отправил заявку" :
        action === "answer" ? "Клиент подтвердил и отправил ответ банку" : "Клиент подтвердил пакет";
      addHistory(record, text);
      if (action !== "apply") {
        confirmForBank(record, action === "submit" ? "AGENT" : record.confirmed?.channel ?? "DIRECT", text);
        if (action === "submit") award(record, "SUBMISSION", "Подготовленная заявка отправлена в банк");
      }
      return result(record, "CLIENT");
    },
    recordSubmission(applicationId: string) {
      const record = data.records().find(item => item.applicationId === applicationId && item.stage === "ACTIVE");
      if (!record || record.confirmed?.channel === "AGENT") return;
      const prepared = record.preparedApplicationId !== undefined
        ? record.preparedApplicationId === applicationId
        : record.recommendation?.status === "ACCEPTED" || record.history.some(item => item.text === "Клиент подтвердил пакет");
      if (!prepared) return;
      const text = "Клиент отправил заявку после подтверждённой помощи агента";
      addHistory(record, text);
      confirmForBank(record, "AGENT", text);
      award(record, "SUBMISSION", "Подготовленная заявка отправлена в банк");
    },
    bank(id: string): BankAttribution {
      const user = data.actor();
      if (user.role !== "ANALYST" && user.role !== "ADMIN") throw forbidden();
      if (!data.bankCaseExists(id)) throw new ApiError(404, "Дело не найдено.");
      const confirmed = data.records().find(item => item.applicationId === id && item.confirmed)?.confirmed;
      return structuredClone(confirmed ?? { channel: "DIRECT", history: [] });
    },
  };

  function confirmForBank(record: StoredAssistance, channel: BankAttribution["channel"], text: string) {
    const agentName = data.agents.find(agent => agent.id === record.agentId)?.full_name;
    record.confirmed = { channel, agentName, history: [...(record.confirmed?.history ?? []), { at: nowISO(), text }] };
  }
}
