import { useState } from "react";
import type { PurposeTag } from "../../api/types";
import { Select, Badge, Dl, useTitle } from "../../components/ui";
import { money, months, rub } from "../../lib/format";
import { purposeLabel } from "../../lib/labels";
import "./agent.css";

type Stage = "work" | "client" | "bank";
type Case = {
  id: string;
  company: string;
  purpose: PurposeTag;
  amount: number;
  term: number;
  stage: Stage;
  kind: string;
  nextAction: string;
  history: string[];
};

const stages = {
  work: { label: "В работе", tone: "attention" },
  client: { label: "Ждёт клиента", tone: "progress" },
  bank: { label: "На рассмотрении", tone: "neutral" },
} as const;

const incoming: Case = {
  id: "incoming",
  company: "ООО «Северная пекарня»",
  purpose: "WORKING_CAPITAL",
  amount: 2_000_000,
  term: 12,
  stage: "work",
  kind: "Подбор кредита",
  nextAction: "Сравнить продукты для закупки сырья и подготовить рекомендацию.",
  history: ["Клиент запросил помощь", "Агент принял назначение"],
};

const assigned: Case[] = [
  {
    id: "warehouse",
    company: "ООО «Балтийский склад»",
    purpose: "EQUIPMENT",
    amount: 4_500_000,
    term: 24,
    stage: "work",
    kind: "Ответ на запрос банка",
    nextAction: "Приложить управленческий отчёт и отправить клиенту на подтверждение.",
    history: ["Клиент подтвердил пакет и отправил заявку", "Банк запросил управленческий отчёт"],
  },
  {
    id: "workshop",
    company: "ООО «Уральская мастерская»",
    purpose: "EQUIPMENT",
    amount: 3_200_000,
    term: 24,
    stage: "client",
    kind: "Подбор кредита",
    nextAction: "Дождаться, когда клиент подтвердит продукт. Затем появится черновик.",
    history: ["Клиент запросил помощь с подбором", "Рекомендация передана клиенту"],
  },
  {
    id: "warehouse-expansion",
    company: "ООО «Балтийский склад»",
    purpose: "EXPANSION",
    amount: 1_800_000,
    term: 18,
    stage: "bank",
    kind: "Заявка на кредит",
    nextAction: "Дождаться решения или запроса банка.",
    history: ["Клиент подтвердил пакет и отправил заявку", "Банк начал рассмотрение"],
  },
];

const companies = [...new Set([incoming.company, ...assigned.map((item) => item.company)])];
const decisionKey = "smart-credit:demo-agent-assignment";
type Decision = "accepted" | "declined";

function savedDecision(): Decision | null {
  try {
    const value = localStorage.getItem(decisionKey);
    return value === "accepted" || value === "declined" ? value : null;
  } catch {
    return null;
  }
}

const amountFor = (item: Case) => money(rub(item.amount * 100));

export function AgentPage() {
  useTitle("Кабинет агента");
  const [decision, setDecision] = useState(savedDecision);
  const [stage, setStage] = useState("");
  const [company, setCompany] = useState("");

  function decide(next: Decision) {
    setDecision(next);
    if (next === "accepted") {
      setStage("");
      setCompany("");
    }
    try {
      localStorage.setItem(decisionKey, next);
    } catch {
      // The interaction still works when browser storage is unavailable.
    }
  }

  const cases = decision === "accepted" ? [incoming, ...assigned] : assigned;
  const visible = cases.filter((item) => (!stage || item.stage === stage) && (!company || item.company === company));

  return (
    <div className="agent-page">
      <header className="page-head agent-head">
        <div>
          <h1>Кабинет агента</h1>
          <p className="muted">Демо-данные</p>
        </div>
        <div className="agent-capacity">
          <strong className="amount">{cases.length} из 5</strong>
          <span>активных сопровождений</span>
        </div>
      </header>

      <section className="panel agent-incoming" aria-labelledby="agent-incoming">
        <h2 id="agent-incoming">Входящее назначение</h2>
        {decision ? (
          <p className="muted" role="status">{decision === "accepted" ? "Назначение принято. Компания добавлена в список сопровождений." : "Назначение отклонено."}</p>
        ) : (
          <div className="agent-incoming-body">
            <div>
              <h3>{incoming.company}</h3>
              <p>{incoming.kind} · {amountFor(incoming)} · {months(incoming.term)}</p>
              <p className="muted">{purposeLabel[incoming.purpose]}</p>
            </div>
            <div className="agent-buttons">
              <button type="button" className="btn btn-primary" onClick={() => decide("accepted")}>Принять назначение</button>
              <button type="button" className="btn btn-secondary" onClick={() => decide("declined")}>Отклонить</button>
            </div>
          </div>
        )}
      </section>

      <section aria-labelledby="agent-cases">
        <h2 id="agent-cases">Мои сопровождения</h2>
        <div className="filters">
          <label>
            Статус
            <Select value={stage} onChange={(event) => setStage(event.target.value)}>
              <option value="">Все статусы</option>
              {Object.entries(stages).map(([key, status]) => <option key={key} value={key}>{status.label}</option>)}
            </Select>
          </label>
          <label>
            Компания
            <Select value={company} onChange={(event) => setCompany(event.target.value)}>
              <option value="">Все компании</option>
              {companies.filter((name) => cases.some((item) => item.company === name)).map((name) => <option key={name}>{name}</option>)}
            </Select>
          </label>
        </div>
        {visible.length === 0 && <p className="panel empty">Под эти фильтры сопровождений нет.</p>}
        <div className="agent-cases">
          {companies.map((name) => {
            const rows = visible.filter((item) => item.company === name);
            if (!rows.length) return null;
            return (
              <section key={name} className="panel agent-company">
                <h3>{name}</h3>
                {rows.map((item) => (
                  <details key={item.id} className="agent-case">
                    <summary>
                      <span className="agent-case-heading">
                        <span className="agent-case-title">
                          <strong>{item.kind}</strong>
                          <small>{amountFor(item)} · {months(item.term)}</small>
                        </span>
                        <Badge tone={stages[item.stage].tone}>{stages[item.stage].label}</Badge>
                      </span>
                    </summary>
                    <div className="agent-case-body">
                      <Dl items={[["Цель", purposeLabel[item.purpose]], ["Следующий шаг", item.nextAction]]} />
                      <h4>История</h4>
                      <ol>{item.history.map((event) => <li key={event}>{event}</li>)}</ol>
                    </div>
                  </details>
                ))}
              </section>
            );
          })}
        </div>
      </section>
    </div>
  );
}
