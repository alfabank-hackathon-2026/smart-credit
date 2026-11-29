import { profileClarification } from "./profileClarification";
import type { DocumentRequestDraft } from "../../assistant/documentReviewRequest";
import { reportingPeriodLabel } from "../../lib/companyDates";
import { AttachmentRegister } from "../../components/AttachmentRegister";
import { AttachmentRow } from "../../components/AttachmentRow";
import { useEffect, useState } from "react";
import { isMock } from "../../api/http";
import type { BankCase } from "../../api/types";
import type { BankAttribution } from "../../assistance/model";
import { demoAssistance } from "../../assistance/useDemo";
import { BankCollection } from "../partner/BankCollection";
import { DownloadDocument } from "../../components/inputs";
import { securityKindLabel } from "../client/CreditTerms";
import { Dl, ErrorNote } from "../../components/ui";
import { date, dateTime, money, months } from "../../lib/format";
import { documentLabel, planReasonLabel, purposeLabel, requiredAtLabel } from "../../lib/labels";
import { productName } from "../../lib/presentation";

const channelLabel: Record<BankAttribution["channel"], string> = {
  DIRECT: "Напрямую",
  AGENT: "С агентом",
};

export function CaseRequest({ kase, onRequestInfo }: { kase: BankCase; onRequestInfo?: (draft: DocumentRequestDraft) => void }) {
  const [attribution, setAttribution] = useState<BankAttribution | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (!isMock) return;
    let current = true;
    setError(null);
    void demoAssistance.bank(kase.id).then((result) => {
      if (current) setAttribution(result);
    }).catch((reason: unknown) => {
      if (!current) return;
      setAttribution(null);
      setError(reason);
    });
    return () => { current = false; };
  }, [kase.id, kase.audit_version, attempt]);

  const { application, company } = kase;
  const plan = kase.requirements_plan;
  const clarification = profileClarification(kase);
  const manual = plan?.route === "MANUAL_REVIEW";
  const openReview = manual && kase.status === "MANUAL_REVIEW";
  const itemsToCheck = plan?.items.filter(item => item.status === "MISSING" || clarification.paths.has(item.field_path ?? "")) ?? [];
  const received = plan?.items.filter(item => !itemsToCheck.includes(item)) ?? [];
  function requirementRows(rows: typeof received) {
    return <ul className="case-requirement-list">{rows.map(item => <li key={item.id} id={`help-target-requirement:${item.id}`}>
      <strong>{item.label}</strong>
      {item.status === "MISSING" && <span className="muted"> · {requiredAtLabel[item.required_at]}</span>}
      {item.period && <div>Период {date(item.period.from)} — {date(item.period.to)}</div>}
      {item.kind === "DOCUMENT" && <><div>{item.reason}</div><div>{item.accepted_document_types.map(type => documentLabel[type]).join(", ")}</div></>}
    </li>)}</ul>;
  }
  const revenue = company.revenue_12m?.amount_kopecks;
  const amountToRevenue = revenue && revenue > 0 ? (application.amount.amount_kopecks / revenue) * 100 : null;
  const source = kase.submission_channel ?? attribution?.channel;
  const channel = source ? channelLabel[source] : isMock && !error ? "Уточняем…" : "Не зафиксирован";
  const items: [string, string][] = [
    ["Продукт", productName(kase.product_name)],
    ["Канал подачи", channel],
    ["Документы", application.document_types.length ? application.document_types.map((type) => documentLabel[type]).join(", ") : "не приложены"],
    ["Сумма к выручке", amountToRevenue === null ? "выручка не указана" : `${amountToRevenue.toLocaleString("ru-RU", { minimumFractionDigits: 1, maximumFractionDigits: 1 })}%`],
  ];
  if (application.credit_request) items.push(["Запрошенный режим", application.credit_request.financing_mode === "SINGLE" ? "Разовый кредит" : "Невозобновляемая кредитная линия"]);
  if (attribution?.agentName) items.push(["Агент", attribution.agentName]);

  return (
    <section className="panel case-request">
      <h2>Запрос</h2>
      <div className="request-line">
        <strong className="amount">{money(application.amount)}</strong>
        <span>на {months(application.term_months)}, {purposeLabel[application.purpose].toLowerCase()}</span>
      </div>
      {application.purpose_description && (
        <blockquote className="purpose-note">
          <strong>На что клиент потратит деньги:</strong> {application.purpose_description}
        </blockquote>
      )}
      <Dl items={items} />
      <details className="assessment-details">
        <summary>Реквизиты дела</summary>
        <Dl items={[["Номер дела", kase.id], ["Обновлено", dateTime(kase.updated_at)]]} />
      </details>
      {kase.submission_channel === "AGENT" && <BankCollection id={kase.id} />}
      {kase.documents.length > 0 && (
        <AttachmentRegister label="Файлы заявки">
          {kase.documents.map(doc => {
            const requirements = kase.requirements_plan?.items.filter(item => item.id === doc.requirement_id || item.document_ids.includes(doc.id));
            const securities = (kase.securities ?? application.credit_request?.securities ?? []).filter(item => item.document_ids.includes(doc.id));
            const detail = <>
              <div className="case-file-meta">
                <span>{documentLabel[doc.document_type]}</span>
                <time dateTime={doc.uploaded_at}>{dateTime(doc.uploaded_at)}</time>
              </div>
              {doc.coverage_period && <div>Период {date(doc.coverage_period.from)} — {date(doc.coverage_period.to)}</div>}
              {requirements?.map(r => <div key={r.id}>Требование банка · {r.label}</div>)}
              {securities.map((item, i) => <div key={i}>{securityKindLabel[item.kind]} · {item.provider_name} · {item.description}</div>)}
            </>;
            return (
              <li key={doc.id} id={`help-target-document:${doc.id}`}>
                {isMock ? <AttachmentRow name={doc.file_name} detail={detail} />
                  : <DownloadDocument audience="bank" applicationId={kase.id} document={doc} detail={detail} />}
              </li>
            );
          })}
        </AttachmentRegister>
      )}
      {plan && <details className="assessment-details" open={openReview}>
        <summary>Требования к заявке</summary>
        <p className="muted">{manual ? "Ручной разбор" : "Стандартная проверка"} · {date(plan.reference_date)}</p>
        {manual && <div className="note note-attention">
          <strong>Что требует проверки</strong>
          <ul>{[...new Set(plan.reason_codes.map(code => planReasonLabel[code] ?? "Требуется дополнительная проверка"))].map(reason => <li key={reason}>{reason}</li>)}</ul>
          {clarification.codes.includes("FINANCIAL_PERIOD_UNSUPPORTED") && <p>{company.financial_period && <>В заявке указан период {date(company.financial_period.from)} — {date(company.financial_period.to)}. </>}Для расчёта нужны выручка и прибыль за {reportingPeriodLabel(plan.reference_date)}.</p>}
          {openReview && !plan.items.some(item => item.kind === "DOCUMENT") && <p>Список документов пока не сформирован. После уточнения сведений банк повторит проверку.</p>}
          {openReview && (onRequestInfo && clarification.draft
            ? <button type="button" className="btn btn-secondary btn-sm" onClick={() => clarification.draft && onRequestInfo(clarification.draft)}>{clarification.label}</button>
            : <p>{kase.allowed_actions.includes("TAKE") ? "Возьмите дело в работу, чтобы запросить уточнение." : onRequestInfo ? "Проверьте сведения в анкете и выберите действие в разделе «Решение»." : "Следующее действие выполняет назначенный аналитик."}</p>)}
          {kase.status === "NEEDS_INFO" && <p>Запрос отправлен. Банк ожидает ответ клиента.</p>}
        </div>}
        {itemsToCheck.length > 0 && <><h3>Что нужно уточнить или получить</h3>{requirementRows(itemsToCheck)}</>}
        {received.length > 0 && <details className="assessment-details"><summary>Предоставлено · {received.length}</summary>{requirementRows(received)}</details>}
      </details>}
      <ErrorNote error={error} onRetry={() => setAttempt((previous) => previous + 1)} />
      {attribution && attribution.history.length > 0 && (
        <details className="assessment-details">
          <summary>История участия агента</summary>
          <ol className="audit">
            {attribution.history.map(({ at, text }) => (
              <li key={`${at}:${text}`}>
                <time dateTime={at}>{dateTime(at)}</time>
                <p>{text}</p>
              </li>
            ))}
          </ol>
        </details>
      )}
    </section>
  );
}
