import { useState } from "react";
import { Link, useParams } from "react-router-dom";
import type { AssistanceCase, CoinEntry, HistoryEntry, NeedFields } from "../../assistance/model";
import { AGENT_CAPACITY } from "../../assistance/model";
import { demoAssistance, useAssistanceCases } from "../../assistance/useDemo";
import { Badge, Dl, ErrorNote, Loading, Select, useAction, useNow, useTitle } from "../../components/ui";
import { caseNumber, dateTime, money, months, rub } from "../../lib/format";
import { clientStatusLabel, clientStatusTone, documentLabel, purposeLabel, type Tone } from "../../lib/labels";
import { agentStatus, awaitingPackage, offerExpired, remainingAssignmentTime, reservedPlaces } from "./agentWorkflow";
import { PackageEditor } from "./PackageEditor";
import { RecommendationEditor } from "./RecommendationEditor";
import "./agent.css";

type AgentStatus = ReturnType<typeof agentStatus>;

const statuses: Record<AgentStatus, { label: string; tone: Tone }> = {
  QUEUED: { label: "В очереди", tone: "neutral" },
  OFFERED: { label: "Ждёт ответа", tone: "attention" },
  PENDING_ACTIVATION: { label: "Ждёт доступа", tone: "progress" },
  ACTIVE: { label: "В работе", tone: "attention" },
  WAITING_CLIENT: { label: "Ждёт клиента", tone: "progress" },
  WAITING_BANK: { label: "В банке", tone: "neutral" },
  DECLINED: { label: "Отклонено", tone: "muted" },
  EXPIRED: { label: "Срок истёк", tone: "muted" },
  CLOSED: { label: "Завершено", tone: "muted" },
};

function CaseBadge({ status }: { status: AgentStatus }) {
  return <Badge tone={statuses[status].tone}>{statuses[status].label}</Badge>;
}

function assignmentName(item: AssistanceCase) {
  if (item.stage === "CLOSED") return "Завершённое сопровождение";
  if (item.stage !== "ACTIVE") return "Назначение";
  if (item.application?.status === "NEEDS_INFO") return "Ответ на запрос банка";
  return item.application?.productName || "Подбор кредита";
}

function companyName(item: AssistanceCase) {
  return item.company || "Компания";
}

function moneyValue(value: number | undefined, fallback = "Не указано") {
  return value === undefined ? fallback : money(rub(value));
}

function nextAction(item: AssistanceCase, now: number): string {
  switch (agentStatus(item, now)) {
    case "QUEUED": return "Запрос ещё ждёт назначения.";
    case "OFFERED": return "Примите назначение или отклоните его.";
    case "PENDING_ACTIVATION": return "Ждём, когда откроется доступ к данным клиента.";
    case "DECLINED": return "Вы отклонили назначение. Больше действий нет.";
    case "EXPIRED": return "Время на ответ закончилось. Новое назначение появится во входящих.";
    case "CLOSED":
      if (item.closeReason === "DRAFT_DELETED") return "Клиент удалил черновик. Доступ закрыт.";
      if (item.closeReason === "CLIENT_CANCELLED") return "Клиент прекратил помощь. Доступ закрыт.";
      return "Сопровождение завершено. Можно посмотреть историю.";
    case "WAITING_CLIENT":
      if (item.recommendation?.status === "AWAITING_CLIENT") {
        return item.recommendation.kind === "NO_MATCH"
          ? "Клиент может уточнить запрос или завершить помощь."
          : "Клиент проверяет варианты и выбирает кредит.";
      }
      if (awaitingPackage(item)) return "Клиент проверяет изменения и файлы.";
      if (item.application?.status === "FORMALIZING") return "Клиент сам оформляет кредит.";
      return "Клиент сам решает, принимать ли предложение банка.";
    case "WAITING_BANK":
      return item.application?.status === "NEEDS_INFO" ? "Ответ отправлен. Дождитесь решения банка." : "Дождитесь решения или запроса банка.";
    case "ACTIVE":
      if (item.application?.status === "NEEDS_INFO") return "Подготовьте ответ на запрос банка.";
      if (item.application) return "Подготовьте данные и документы для заявки.";
      return "Сравните кредиты и предложите вариант клиенту.";
  }
}

function OfferControls({ item, now, refresh }: { item: AssistanceCase; now: number; refresh: () => void }) {
  const action = useAction();

  if (item.stage !== "OFFERED" || offerExpired(item.expiresAt, now)) return null;

  async function decide(answer: "accept" | "decline") {
    await action.run(async () => {
      try {
        await demoAssistance.decide(item.id, answer);
      } finally {
        await refresh();
      }
    });
  }

  return (
    <>
      {item.expiresAt && <p className="muted">Ответить за <strong>{remainingAssignmentTime(item.expiresAt, now)}</strong></p>}
      <div className="agent-buttons">
        <button type="button" className="btn btn-primary" disabled={action.busy} onClick={() => void decide("accept")}>
          Принять назначение
        </button>
        <button type="button" className="btn btn-secondary" disabled={action.busy} onClick={() => void decide("decline")}>
          Отклонить
        </button>
      </div>
      {action.error ? <ErrorNote error={action.error} /> : null}
    </>
  );
}

function CoinLedger({ entries }: { entries: CoinEntry[] }) {
  const balance = entries.reduce((total, entry) => total + entry.amount, 0);
  return (
    <details className="panel agent-disclosure">
      <summary>Условные монеты · {balance}</summary>
      <p className="muted">Условные единицы за сопровождения.</p>
      {entries.length > 0 ? (
        <ul className="agent-ledger">
          {[...entries].sort((a, b) => b.at.localeCompare(a.at)).map((entry, index) => (
            <li key={entry.at + "-" + index}>
              <div>
                <strong>{entry.text}</strong>
                {entry.applicationId && entry.assistanceId && <small>Заявка №{caseNumber(entry.applicationId)} · сопровождение №{caseNumber(entry.assistanceId)}</small>}
                <small>{dateTime(entry.at)}</small>
              </div>
              <span>{entry.amount > 0 ? "+" : ""}{entry.amount}</span>
            </li>
          ))}
        </ul>
      ) : <p>Начислений пока нет.</p>}
    </details>
  );
}

export function AgentPage() {
  useTitle("Кабинет агента");
  const { cases, loading, error, refresh } = useAssistanceCases();
  const [status, setStatus] = useState("");
  const [orgId, setOrgId] = useState("");
  const now = useNow(1_000);
  const offered = cases.filter((item) => agentStatus(item, now) === "OFFERED");
  const assigned = cases.filter((item) => agentStatus(item, now) !== "OFFERED" && item.stage !== "QUEUED");
  const companies = new Map(assigned.filter((item) => item.stage === "ACTIVE").map((item) => [item.orgId, companyName(item)]));
  const selectedCompany = companies.has(orgId) ? orgId : "";
  const visible = assigned.filter((item) =>
    (!selectedCompany || (item.stage === "ACTIVE" && item.orgId === selectedCompany)) && (!status || agentStatus(item, now) === status),
  );
  const groups = new Map<string, { heading: string; rows: AssistanceCase[] }>();
  for (const item of visible) {
    const active = item.stage === "ACTIVE";
    const key = active ? item.orgId : "other-assignments";
    const group = groups.get(key);
    if (group) group.rows.push(item);
    else groups.set(key, { heading: active ? companyName(item) : "Другие назначения", rows: [item] });
  }

  return (
    <div className="agent-page">
      <header className="page-head agent-head">
        <div><h1>Кабинет агента</h1><p className="muted">Деморежим</p></div>
        <div className="agent-capacity">
          <strong className="amount">{reservedPlaces(cases, now)} из {AGENT_CAPACITY}</strong>
          <span>занятых мест</span>
        </div>
      </header>

      {error ? <ErrorNote error={error} onRetry={refresh} /> : null}
      {loading && cases.length === 0 ? <Loading label="Загружаем сопровождения…" /> : (
        <>
          <section className="panel agent-incoming" aria-labelledby="agent-incoming">
            <h2 id="agent-incoming">Входящие назначения</h2>
            {offered.length === 0 && <p className="muted">Новых назначений нет.</p>}
            {offered.map((item) => (
              <div key={item.id} className="agent-offer">
                <Link to={"/agent/" + item.id}><strong>{companyName(item)}</strong></Link>
                <OfferControls item={item} now={now} refresh={refresh} />
              </div>
            ))}
          </section>

          <section aria-labelledby="agent-cases">
            <h2 id="agent-cases">Мои сопровождения</h2>
            {assigned.length > 0 && (
              <div className="filters">
                <label>
                  Статус
                  <Select value={status} onChange={(event) => setStatus(event.target.value)}>
                    <option value="">Все статусы</option>
                    {(["ACTIVE", "WAITING_CLIENT", "WAITING_BANK", "PENDING_ACTIVATION", "DECLINED", "EXPIRED", "CLOSED"] as const).map((key) => (
                      <option key={key} value={key}>{statuses[key].label}</option>
                    ))}
                  </Select>
                </label>
                {companies.size > 0 && (
                  <label>
                    Компания
                    <Select value={selectedCompany} onChange={(event) => setOrgId(event.target.value)}>
                      <option value="">Все компании</option>
                      {[...companies].map(([id, label]) => <option key={id} value={id}>{label}</option>)}
                    </Select>
                  </label>
                )}
              </div>
            )}
            {visible.length === 0 && <p className="panel empty">{assigned.length ? "По этим фильтрам ничего нет." : "Сопровождений пока нет."}</p>}
            <div className="agent-cases">
              {[...groups].map(([id, group]) => (
                <section key={id} className="panel agent-company">
                  <h3>{group.heading}</h3>
                  {group.rows.map((item) => (
                    <div key={item.id} className="agent-case">
                      <div className="agent-case-heading">
                        <Link to={"/agent/" + item.id}>{assignmentName(item)}</Link>
                        <CaseBadge status={agentStatus(item, now)} />
                      </div>
                      <small>{nextAction(item, now)}</small>
                    </div>
                  ))}
                </section>
              ))}
            </div>
          </section>

          <CoinLedger entries={cases.flatMap((item) => item.coins)} />
        </>
      )}
    </div>
  );
}

function NeedFacts({ need }: { need: NeedFields }) {
  return (
    <section className="panel">
      <h2>Что нужно клиенту</h2>
      <Dl items={[
        ["Цель", need.purpose ? purposeLabel[need.purpose] : "Не указана"],
        ["Сумма", moneyValue(need.requested_amount_kopecks)],
        ["Срок", need.requested_term_months === undefined ? "Не указан" : months(need.requested_term_months)],
        ...(need.max_payment_kopecks === undefined ? [] : [["Платёж в месяц", moneyValue(need.max_payment_kopecks)] as [string, string]]),
        ...(need.minimum_useful_amount_kopecks === undefined ? [] : [["Минимальная сумма", moneyValue(need.minimum_useful_amount_kopecks)] as [string, string]]),
      ]} />
      {need.purpose_description && <p className="agent-user-text">{need.purpose_description}</p>}
    </section>
  );
}

function History({ entries }: { entries: HistoryEntry[] }) {
  return (
    <details className="panel agent-disclosure">
      <summary>История</summary>
      {entries.length > 0 ? (
        <ol className="agent-ledger">
          {[...entries].reverse().map((entry, index) => (
            <li key={entry.at + "-" + index}>
              <div>{entry.text}<small>{dateTime(entry.at)}</small></div>
            </li>
          ))}
        </ol>
      ) : <p>Событий пока нет.</p>}
    </details>
  );
}

export function AgentCasePage() {
  const { id = "" } = useParams();
  const { cases, loading, error, refresh } = useAssistanceCases();
  const now = useNow(1_000);
  const item = cases.find((row) => row.id === id && row.stage !== "QUEUED");
  useTitle(item ? companyName(item) : "Сопровождение");
  const app = item?.application;
  const active = item?.stage === "ACTIVE";
  const canRecommend = active && (!app || app.status === "DRAFT");
  const canPrepare = active && app && (
    (app.status === "DRAFT" && item.recommendation?.status !== "AWAITING_CLIENT") ||
    (app.status === "NEEDS_INFO" && Boolean(app.infoRequest))
  );
  const showSafeHistory = active || item?.stage === "CLOSED";

  return (
    <div className="agent-page">
      <Link to="/agent" className="back">Сопровождения</Link>
      {error ? <ErrorNote error={error} onRetry={refresh} /> : null}
      {loading && !item ? <Loading label="Загружаем сопровождение…" /> : !item ? (
        <section className="panel empty">
          <h1>Сопровождение недоступно</h1>
          <p>Откройте одно из назначений в списке.</p>
        </section>
      ) : (
        <>
          <header className="page-head agent-head">
            <div><h1>{companyName(item)}</h1><p className="muted">{assignmentName(item)}</p></div>
            <CaseBadge status={agentStatus(item, now)} />
          </header>
          <section className="panel agent-current">
            <h2>Следующий шаг</h2>
            <p>{nextAction(item, now)}</p>
            <OfferControls item={item} now={now} refresh={refresh} />
            {item.stage === "PENDING_ACTIVATION" && (
              <button type="button" className="btn btn-secondary btn-sm" onClick={refresh}>Проверить доступ</button>
            )}
          </section>
          {active && (
            <>
              <NeedFacts need={item.need} />
              {app && (
                <section className="panel">
                  <div className="agent-case-heading">
                    <h2>Заявка</h2>
                    <Badge tone={clientStatusTone[app.status]}>{clientStatusLabel[app.status]}</Badge>
                  </div>
                  <Dl items={[
                    ["Кредит", app.productName],
                    ["Сумма", moneyValue(app.form?.amount?.amount_kopecks)],
                    ["Срок", app.form?.term_months === undefined ? "Не указан" : months(app.form.term_months)],
                  ]} />
                  {app.documents.length > 0 && (
                    <details className="agent-disclosure">
                      <summary>Файлы в заявке · {app.documents.length}</summary>
                      <ul className="agent-list">
                        {app.documents.map((doc) => <li key={doc.id}>{documentLabel[doc.document_type]} · {doc.file_name}</li>)}
                      </ul>
                    </details>
                  )}
                </section>
              )}
              {canRecommend && (
                <RecommendationEditor key={item.id + ":" + item.needVersion} item={item} refresh={refresh} />
              )}
              {canPrepare && (
                <PackageEditor key={app.id + ":" + app.version + ":" + (app.infoRequest?.id ?? "")} item={item} application={app} refresh={refresh} />
              )}
            </>
          )}
          {showSafeHistory && <History entries={item.history} />}
          {showSafeHistory && item.coins.length > 0 && <CoinLedger entries={item.coins} />}
        </>
      )}
    </div>
  );
}
