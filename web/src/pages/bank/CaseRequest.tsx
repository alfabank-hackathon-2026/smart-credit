import { useEffect, useState } from "react";
import { isMock } from "../../api/http";
import type { BankCase } from "../../api/types";
import type { BankAttribution } from "../../assistance/model";
import { demoAssistance } from "../../assistance/useDemo";
import { Dl, ErrorNote } from "../../components/ui";
import { dateTime, money, months } from "../../lib/format";
import { documentLabel, purposeLabel } from "../../lib/labels";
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
  const channel = attribution
    ? channelLabel[attribution.channel]
    : isMock && !error ? "Уточняем…" : "Пока не указан";
  const items: [string, string][] = [
    ["Продукт", productName(kase.product_name)],
    ["Канал подачи", channel],
    ["Документы", application.document_types.length ? application.document_types.map((type) => documentLabel[type]).join(", ") : "не приложены"],
    ["Сумма к выручке", amountToRevenue === null ? "выручка не указана" : `${amountToRevenue.toFixed(1)}%`],
  ];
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
