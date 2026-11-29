import { useRef, useState, type CSSProperties, type FormEvent } from "react";
import { Navigate, useLocation } from "react-router-dom";
import { isMock } from "../api/http";
import { ApiError, errorMessage } from "../api/problem";
import type { CurrentUser } from "../api/types";
import { homeFor, useSession } from "../auth/session";
import { Field, ErrorNote, Loading, useTitle } from "../components/ui";

import { partnerRead, type Schema } from "./partner/api";
import { isUuid } from "../lib/util";
import { localDemoAccounts } from "../lib/runtime";
import type { DemoCompany } from "../demo/applicationData";
import { applicationAttempt, prepareApplication } from "../demo/prepareApplication";
import { demoCompanies } from "../lib/demoCompanies";
import servicingProfiles from "../../../pkg/demodata/servicing.json";

const EMAIL_MAX_LENGTH = 254;
const LOGIN_REQUEST_MAX_BYTES = 64 * 1024;
const showLocalDemo = !isMock && localDemoAccounts;

const agentEmail = "agent@smart-credit.test";
const agentCases = new Map<string, string>();
for (const entry of (import.meta.env.VITE_AGENT_SCENARIO_CASES ?? "").split(",")) {
  const [inn, caseId] = entry.split("=");
  if (caseId && isUuid(caseId)) agentCases.set(inn, caseId);
}
const assessmentScenario = {
  inn: "assessment", email: agentEmail, title: "Результат оценки банка",
  name: "Готовая заявка", description: "Откройте опубликованную оценку в деле назначенного агента.",
} as const;
type LoginScenario = DemoCompany | typeof assessmentScenario;
const hasAgentScenarios = demoCompanies.every(company => agentCases.has(company.inn));

// Existing stands can use a published assessment from the configured demo cases.
async function assessmentCase() {
  let assessed: string | undefined;
  for (const id of new Set(agentCases.values())) {
    try {
      const { assessment_summary: summary } = await partnerRead<Schema["AgentApplicationState"]>(`/agent/partner-cases/${id}/application`);
      if (summary?.freshness !== "CURRENT" || !summary.valid_until || Date.parse(summary.valid_until) <= Date.now()) continue;
      if (summary.options?.some(option => Date.parse(option.valid_until) > Date.now())) return id;
      assessed ??= id;
    } catch (error) {
      if (!(error instanceof ApiError) || ![403, 404].includes(error.status)) throw error;
    }
  }
  if (!assessed) throw new ApiError(404, "В учебных делах пока нет актуальной оценки. Отправьте подготовленную заявку и дождитесь расчёта банка.");
  return assessed;
}

const heroStations = ["Заявка", "Проверка", "Решение", "Деньги"];

const heroPoints = [
  "Подбор кредита под задачу с примерным платежом",
  "Данные из реестров и бюро кредитных историй банк получит сам",
  "Видно, на каком этапе заявка и что сделать дальше",
];

const demoClients = [
  { email: "bakery@demo.local", who: "Северная пекарня", outcome: "Заполнить профиль и подать первую заявку" },
  { email: "warehouse@demo.local", who: "Балтийский склад", outcome: "Заявка на ручном разборе" },
  { email: "service@demo.local", who: "Сибирский сервис", outcome: "После подачи банк запросит уточнение и выписку" },
  { email: "workshop@demo.local", who: "Уральская мастерская", outcome: "Черновик на оборудование сверх лимита к выручке" },
  { email: "closing@demo.local", who: "Закрытие", outcome: "Отказ при проверке статуса компании" },
  { email: "viewer@demo.local", who: "Мария Бухгалтер", outcome: "Сибирский сервис, без права отправки заявки" },
];

const seedStaff = [
  { role: "Агент", email: "agent@smart-credit.test", who: "Кредитный агент", outcome: "Дела агентства и подготовка документов" },
  { role: "Аналитик", email: "analyst@smart-credit.test", who: "Кредитный аналитик", outcome: "Очередь компаний, решения и история" },
  { role: "Администратор", email: "admin@smart-credit.test", who: "Администратор", outcome: "Управление заявками" },
];
const quickAccounts = [{ role: "Клиент", email: "client@smart-credit.test" }, ...seedStaff];
const seedAccounts = [
  ...seedStaff,
  ...demoCompanies.map((c) => ({ email: c.email, who: c.name, outcome: c.title })),
];

const demoStaff = [{ email: "analyst@demo.local", who: "Анна Аналитик", outcome: "очередь дел и ручные решения" }];
const demoAgents = [
  { email: "agent@demo.local", who: "Елена Агент", outcome: "Менеджер агентства: портфель, назначения и рублёвый кошелёк" },
];

export function LoginPage() {
  const { user, loading, login, loginDemo, restoreError } = useSession();
  const from = (useLocation().state as { from?: string } | null)?.from;
  useTitle("Вход");
  const [email, setEmail] = useState("");
  const emailInput = useRef<HTMLInputElement>(null);
  const [emailError, setEmailError] = useState<string | null>(null);
  const [password, setPassword] = useState("");
  const [passwordVisible, setPasswordVisible] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [demoError, setDemoError] = useState<string | null>(null);
  const [asAgent, setAsAgent] = useState(false);
  const [selected, setSelected] = useState<LoginScenario | null>(null);
  const attempt = useRef<ReturnType<typeof applicationAttempt> | null>(null);
  const [target, setTarget] = useState<string | null>(null);

  if (loading) return <Loading label="Проверяем сессию…" />;
  if (user) {
    if (busy) return <Loading label="Подготавливаем заявку…" />;
    if (target) return <Navigate to={target} replace />;
    if (selected) return <main className="page">
      <h1>Подготовка учебной заявки</h1>
      <ErrorNote error={error ? new ApiError(422, error) : null} />
      <button className="btn btn-primary" onClick={() => void retryPreparation(user)}>Повторить подготовку</button>
      <button className="btn btn-secondary" onClick={() => { setSelected(null); attempt.current = null; }}>Перейти в кабинет</button>
    </main>;
    const home = homeFor(user);
    const root = user.role === "AGENT" ? "/agent" : home;
    const path = from?.split(/[?#]/, 1)[0];
    return <Navigate to={path === root || path?.startsWith(`${root}/`) ? from! : home} replace />;
  }

  async function finishLogin(me: CurrentUser, company = selected) {
    if (!company) return;
    if (asAgent) {
      if (me.role !== "AGENT" || me.email !== agentEmail) {
        throw new ApiError(403, "Войдите в учётную запись демоагента.");
      }
      const caseId = company.inn === assessmentScenario.inn ? await assessmentCase() : agentCases.get(company.inn);
      if (!caseId) throw new ApiError(404, "Учебное дело недоступно.");
      setTarget("/agent/portfolio/" + caseId + (company.inn === assessmentScenario.inn ? "#agent-assessment" : ""));
      return;
    }
    if (!("number" in company)) throw new ApiError(403, "Этот сценарий доступен агенту.");
    attempt.current ??= applicationAttempt(company);
    setTarget(await prepareApplication(me, attempt.current));
  }

  async function retryPreparation(me: CurrentUser) {
    if (busy) return;
    setBusy(true);
    setError(null);
    try { await finishLogin(me); }
    catch (err) { setError(errorMessage(err)); }
    finally { setBusy(false); }
  }

  function selectScenario(company: LoginScenario) {
    setSelected(company);
    const address = asAgent ? agentEmail : company.email;
    attempt.current = null;
    if (email !== address) setPassword("");
    setEmail(address);
    setEmailError(null);
    setError(null);
    setDemoError(null);
    if (showLocalDemo) void enterDemo(address, company);
    else document.getElementById("password")?.focus();
  }

  async function signIn(address: string, secret: string) {
    if (busy) return;
    setEmailError(null);
    const normalizedEmail = address.trim();
    const encoder = new TextEncoder();
    if (encoder.encode(normalizedEmail).length > EMAIL_MAX_LENGTH) {
      setEmailError("Адрес электронной почты слишком длинный.");
      emailInput.current?.focus();
      return;
    }
    if (encoder.encode(JSON.stringify({ email: normalizedEmail, password: secret })).length > LOGIN_REQUEST_MAX_BYTES) {
      setError("Пароль слишком длинный для входа.");
      return;
    }
    setBusy(true);
    setError(null);
    setDemoError(null);
    try {
      const me = await login(normalizedEmail, secret);
      await finishLogin(me);
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 ? "Неверная почта или пароль." : errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  async function enterDemo(address: string, company?: LoginScenario) {
    if (busy) return;
    if (!company) { setSelected(null); attempt.current = null; }
    setBusy(true);
    setDemoError(null);
    setError(null);
    setEmailError(null);
    try {
      const me = await loginDemo(address);
      await finishLogin(me, company ?? null);
    } catch (err) {
      const message = err instanceof ApiError && err.status === 401
        ? "Не удалось войти в демо-аккаунт. Проверьте пароль этой учётной записи в настройках стенда."
        : errorMessage(err);
      setDemoError(message);
      if (company) setError(message);
    } finally {
      setBusy(false);
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault();
    if (!email.trim() || emailInput.current?.validity.typeMismatch) {
      setEmailError("Введите адрес электронной почты, например name@company.ru.");
      setError(null);
      emailInput.current?.focus();
      return;
    }
    void signIn(email, password);
  }

  const demo = (list: typeof demoClients, title: string) => (
    <div className="demo-group">
      <h3>{title}</h3>
      <ul>
        {list.map((a) => (
          <li key={a.email}>
            <button
              type="button"
              disabled={busy}
              onClick={() => {
                setEmail(a.email);
                setPassword("demo");
                void signIn(a.email, "demo");
              }}
            >
              <span className="demo-avatar" aria-hidden>
                {a.who[0]}
              </span>
              <span>
                <strong>{a.who}</strong>
                <span>{a.outcome}</span>
              </span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );

  return (
    <main className="login">
      <section className="login-hero">
        <div className="login-brand">
          <img src="/favicon.svg" alt="" width={36} height={36} />
          <span>
            Кредитный кабинет
            <small>для малого бизнеса</small>
          </span>
        </div>
        <h1>Кредит для бизнеса</h1>
        <p className="login-lead">Подберите кредит, отправьте заявку и следите за решением банка.</p>

        <div className="hero-card" aria-hidden="true">
          <div className="hero-card-top">
            <span>Пример заявки</span>
            <span className="hero-pill">
              <span className="pill-before">На рассмотрении</span>
              <span className="pill-after">Деньги выданы</span>
            </span>
          </div>
          <strong className="amount">3 000 000 ₽</strong>
          <span className="hero-card-meta">Кредит на развитие, 24 месяца</span>
          <ol className="hero-track">
            {heroStations.map((label, i) => (
              <li key={label} style={{ "--i": i } as CSSProperties}>
                <span className="hero-dot" />
                {label}
              </li>
            ))}
          </ol>
        </div>

        <ul className="hero-points">
          {heroPoints.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      </section>

      <section className="login-side">
        <form className="login-form" onSubmit={submit} noValidate>
          <h2>Вход в кабинет</h2>
          {selected && <p role="status">Выбран сценарий «{selected.title}». Войдите как {asAgent ? agentEmail : selected.email}.</p>}
          <Field label="Электронная почта" htmlFor="email" error={emailError}>
            <input ref={emailInput} id="email" type="email" autoComplete="username" maxLength={EMAIL_MAX_LENGTH} value={email} onChange={(e) => {
              setEmail(e.target.value); setEmailError(null); setError(null); setSelected(null); attempt.current = null;
            }} required />
          </Field>
          <Field label="Пароль" htmlFor="password">
            <div className="login-password">
              <input id="password" type={passwordVisible ? "text" : "password"} autoComplete="current-password"
                autoCapitalize="none" spellCheck={false} maxLength={LOGIN_REQUEST_MAX_BYTES}
                value={password} onChange={(e) => setPassword(e.target.value)} required />
              <button type="button" aria-label={passwordVisible ? "Скрыть пароль" : "Показать пароль"}
                aria-controls="password" onClick={() => setPasswordVisible(visible => !visible)}>
                <svg aria-hidden="true" width="20" height="20" viewBox="0 0 24 24" fill="none"
                  stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" strokeLinejoin="round">
                  <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z" />
                  <circle cx="12" cy="12" r="3" />
                  {passwordVisible && <path d="m3 3 18 18" />}
                </svg>
              </button>
            </div>
          </Field>
          {(error || restoreError) && (
            <p className="note note-danger" role="alert">
              {error ?? restoreError}
            </p>
          )}
          <button className="btn btn-primary btn-block" disabled={busy || !email || !password}>
            {busy ? "Входим…" : "Войти"}
          </button>
        </form>
        {!isMock && <section className="demo-accounts" aria-labelledby="scenario-title">
          <h2 id="scenario-title">Попробовать сценарий</h2>
          {hasAgentScenarios && <div className="demo-role-buttons" role="group" aria-label="Роль в сценарии">
            {["Клиент", "Агент"].map(role => {
              const agent = role === "Агент";
              return <button type="button" key={role} disabled={busy} aria-pressed={agent === asAgent}
                className={"btn btn-sm " + (agent === asAgent ? "btn-primary" : "btn-secondary")}
                onClick={() => {
                  if (asAgent === agent) return;
                  setAsAgent(agent); setSelected(null); attempt.current = null;
                  setEmail(""); setPassword(""); setError(null); setEmailError(null); setDemoError(null);
                }}>{role}</button>;
            })}
          </div>}
          {asAgent ? <p>Выберите компанию и войдите как агент. Откроется её учебное дело с подготовленной заявкой.</p> : <p>Выберите условия заявки. После входа в учётную запись учебной компании откроется заполненный черновик с документами. Отправьте его в банк, чтобы пройти сценарий.</p>}
          <div className="demo-group"><ul>{(asAgent ? [...demoCompanies, assessmentScenario] : demoCompanies).map(company => <li key={company.inn}>
            <button type="button" disabled={busy} aria-pressed={selected?.inn === company.inn} onClick={() => selectScenario(company)}>
              <span><strong>{company.title}</strong><span>{company.name}. {company.description}</span></span>
            </button>
          </li>)}</ul></div>
        </section>}
        {showLocalDemo && (
          <section className="demo-accounts" aria-labelledby="local-demo-title">
            <h3 id="local-demo-title">Демо-аккаунты</h3>
            <div className="demo-role-buttons">
              {quickAccounts.map(({ role, email: address }) => (
                <button type="button" key={address} className="btn btn-secondary btn-sm" disabled={busy} onClick={() => void enterDemo(address)}>{role}</button>
              ))}
            </div>
            <details className="archive">
              <summary>Выбрать компанию</summary>
              <div className="demo-group">
                <ul>{demoCompanies.map(company => (
                  <li key={company.email}>
                    <button type="button" disabled={busy} onClick={() => void enterDemo(company.email)}><span><strong>{company.title}</strong><span>{company.name}. {company.description}</span></span></button>
                  </li>
                ))}</ul>
              </div>
            </details>
            <details className="archive">
              <summary>Выдача и погашение кредитов</summary>
              <div className="demo-group">
                <ul>
                  {servicingProfiles.map(profile => (
                    <li key={profile.id}>
                      <button type="button" disabled={busy} onClick={() => void enterDemo(profile.email)}>
                        <span>
                          <strong>{profile.number}. {profile.title}</strong>
                          <span>{profile.name}. {profile.description}</span>
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            </details>
            {demoError && <p className="note note-danger" role="alert">{demoError}</p>}
          </section>
        )}
        {!isMock && !showLocalDemo && import.meta.env.VITE_SHOW_DEMO_ACCOUNTS === "true" && (
          <div className="demo-accounts">
            <p>
              Выберите учётную запись и введите пароль.
            </p>
            <div className="demo-group">
              <ul>
                {seedAccounts.map((a) => (
                  <li key={a.email}>
                    <button
                      type="button"
                      onClick={() => {
                        setSelected(null); attempt.current = null;
                        setEmail(a.email);
                        document.getElementById("password")?.focus();
                      }}
                    >
                      <span className="demo-avatar" aria-hidden>
                        {a.who[0]}
                      </span>
                      <span>
                        <strong>{a.who}</strong>
                        <span>{a.outcome} · {a.email}</span>
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        )}
        {isMock && (
          <div className="demo-accounts">
            <p>
              Демо-аккаунты
            </p>
            {demo(demoClients, "Компании")}
            {demo(demoStaff, "Банк")}
            {demo(demoAgents, "Агент")}
          </div>
        )}
      </section>
    </main>
  );
}
