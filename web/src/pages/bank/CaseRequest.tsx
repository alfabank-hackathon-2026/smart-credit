import { DocumentAnalysisCard } from "../../assistant/DocumentAnalysisCard";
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

export function CaseRequest({ kase }: { kase: BankCase }) {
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
  const revenue = company.revenue_12m?.amount_kopecks;
  const amountToRevenue = revenue && revenue > 0 ? (application.amount.amount_kopecks / revenue) * 100 : null;
  const source = kase.submission_channel ?? attribution?.channel;
  const channel = source ? channelLabel[source] : isMock && !error ? "Уточняем…" : "Не зафиксирован";
  const items: [string, string][] = [
    ["Продукт", productName(kase.product_name)],
    ["Канал подачи", channel],
    ["Документы", application.document_types.length ? application.document_types.map((type) => documentLabel[type]).join(", ") : "не приложены"],
    ["Сумма к выручке", amountToRevenue === null ? "выручка не указана" : `${amountToRevenue.toFixed(1)}%`],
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
      {!isMock && kase.documents.length > 0 && <DocumentAnalysisCard record={kase} audience="analyst" />}
      {!isMock && kase.submission_channel === "AGENT" && <BankCollection id={kase.id} />}
      {kase.documents.length > 0 && (
        <details className="case-files">
          <summary>Файлы заявки <span className="case-files-count">({kase.documents.length})</span></summary>
          <ul className="case-files-list" role="list">
            {kase.documents.map(doc => {
              const requirements = kase.requirements_plan?.items.filter(item => item.id === doc.requirement_id || item.document_ids.includes(doc.id));
              const securities = (kase.securities ?? application.credit_request?.securities ?? []).filter(item => item.document_ids.includes(doc.id));
              return (
                <li key={doc.id} className="case-file" id={`help-target-document:${doc.id}`}>
                  <span className="case-file-icon" aria-hidden="true" />
                  <div className="case-file-content">
                    {isMock ? <strong>{doc.file_name}</strong> : <DownloadDocument audience="bank" applicationId={kase.id} document={doc} />}
                    <p className="case-file-meta">
                      <span>{documentLabel[doc.document_type]}</span>
                      <time dateTime={doc.uploaded_at}>{dateTime(doc.uploaded_at)}</time>
                    </p>
                    {doc.coverage_period && <p>Период {date(doc.coverage_period.from)} — {date(doc.coverage_period.to)}</p>}
                    {requirements?.map(r => <p key={r.id}>Требование банка · {r.label}</p>)}
                    {securities.map((item, i) => <p key={i}>{securityKindLabel[item.kind]} · {item.provider_name} · {item.description}</p>)}
                  </div>
                </li>
              );
            })}
          </ul>
        </details>
      )}
      {kase.requirements_plan && <details className="assessment-details">
        <summary>Требования к заявке</summary>
        <p>На {date(kase.requirements_plan.reference_date)} · {kase.requirements_plan.route === "MANUAL_REVIEW" ? "Ручной разбор" : "Стандартная проверка"}</p>
        {[...new Set(kase.requirements_plan.reason_codes.map(code => planReasonLabel[code] ?? "Требуется дополнительная проверка"))].map(reason => <p key={reason}>{reason}</p>)}
        <ul>{kase.requirements_plan.items.map(item => <li key={item.id} id={`help-target-requirement:${item.id}`}>
          <strong>{item.label}</strong> · {item.status === "PROVIDED" ? "Предоставлено" : "Отсутствует"}
          <p>{requiredAtLabel[item.required_at]} · {item.reason}</p>
          {item.period && <p>Период {date(item.period.from)} — {date(item.period.to)}</p>}
          {!!item.accepted_document_types.length && <p>{item.accepted_document_types.map(d => documentLabel[d]).join(", ")}</p>}
        </li>)}</ul>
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
