import { Suspense, useEffect, useRef, useState, type ReactNode } from "react";
import { matchPath, NavLink, Outlet, useLocation, useNavigationType } from "react-router-dom";
import { useSession } from "../auth/session";
import { getSessionEpoch } from "../api/http";
import { AssistantDock } from "./AssistantDock";
import { Loading } from "./ui";

import { activeScenario, demoBase, participantNames, pendingScenarioActions } from "../demo/scenarios";

const clientNav = [
  { to: "/cabinet", label: "Мои заявки", end: true },
  { to: "/cabinet/loans", label: "Мои кредиты" },
  { to: "/cabinet/products", label: "Подобрать кредит" },
  { to: "/cabinet/assistance", label: "Помощь агента" },
  { to: "/cabinet/company", label: "Компания" },
];

const bankNav = [
  { to: "/bank", label: "Очередь дел", end: true },
  { to: "/bank/loans", label: "Кредиты" },
];
const agentNav = [
  { to: "/agent/portfolio", label: "Дела агентства", end: false },
  { to: "/agent/assignments", label: "Сопровождения", end: false },
];

const workspaces = {
  CLIENT: { className: "app-client", nav: clientNav, subtitle: "для бизнеса" },
  ANALYST: { className: "app-bank", nav: bankNav, subtitle: "рабочее место аналитика", roleLabel: "Кредитный аналитик" },
  ADMIN: { className: "app-bank", nav: [...bankNav, { to: "/bank/partner-settlements", label: "Расчёты с партнёрами" }], subtitle: "рабочее место аналитика", roleLabel: "Администратор" },
  AGENT: { className: "app-bank app-agent", nav: agentNav, subtitle: "кабинет агента", roleLabel: "Агент" },
};

export function Layout({ accountAction }: { accountAction?: ReactNode }) {
  const { user, logout } = useSession();
  const [logoutFailed, setLogoutFailed] = useState(false);
  const main = useRef<HTMLElement>(null);
  const lastPath = useRef<string>(undefined);
  const { pathname, hash } = useLocation();
  const navigationType = useNavigationType();
  useEffect(() => {
    if (lastPath.current === pathname) return;
    lastPath.current = pathname;
    if (navigationType !== "POP" && !hash) {
      main.current?.focus({ preventScroll: true });
      window.scrollTo({ top: 0 });
    }
  }, [pathname, hash, navigationType]);
  if (!user) return null;
  const workspace = workspaces[user.role];
  const scenario = activeScenario;
  const roleLabel = "roleLabel" in workspace ? workspace.roleLabel : user.organization?.name;
  return (
    <div className={`app ${workspace.className}`}>
      <a className="skip" href="#main">
        К содержимому
      </a>
      <header className="topbar">
        <div className="topbar-inner">
          <NavLink to="/" className="brand" aria-label="На главную">
            <img src="/favicon.svg" alt="" width={28} height={28} />
            <span>
              Кредитный кабинет
              <small>{workspace.subtitle}</small>
            </span>
          </NavLink>
          <nav className="nav" aria-label="Разделы">
            {workspace.nav.map((item) => (
              <NavLink key={item.to} to={item.to} end={item.end}>
                {item.label}
              </NavLink>
            ))}
          </nav>
          <div className="whoami">
            {accountAction}
            <span className="whoami-name">
              {user.full_name}
              <small>{roleLabel}</small>
            </span>
            <button type="button" className="btn btn-quiet btn-sm" onClick={() => void logout().then((ok) => setLogoutFailed(!ok))}>
              Выйти
            </button>
            {logoutFailed && (
              <span className="logout-error" role="alert">
                Не удалось выйти: нет связи с сервером
              </span>
            )}
          </div>
        </div>
      </header>
      <AssistantDock key={JSON.stringify([getSessionEpoch(), user.id, user.organization?.id, user.role, pathname])} navigation={workspace.nav}
        expectsPageHelp={!!matchPath("/bank/cases/:id", pathname) || !!matchPath("/cabinet/applications/:id", pathname)}>
        <main ref={main} className="page" id="main" tabIndex={-1}>
          <Suspense fallback={<Loading />}>
            <Outlet />
          </Suspense>
        </main>
      </AssistantDock>
      {scenario && (
        <footer className="scenario-footer">
          <nav aria-label="Участники сценария" onClick={event => {
            const link = event.target instanceof Element && event.target.closest("a");
            if (!link || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
            const pending = pendingScenarioActions();
            if (pending) {
              event.preventDefault();
              void pending.then(() => window.location.assign(link.href));
            }
          }}>
            {["private", "delegated", "info", "correct", "agent-info"].includes(scenario.id) &&
              <button type="button" className="btn btn-quiet btn-sm" onClick={() => void import("../mock/server").then(m => m.downloadScenarioStatement(scenario))}>Скачать учебную выписку (PDF)</button>}
            {scenario.participants.map(role =>
              <a className="btn btn-quiet btn-sm" key={role} href={demoBase + "/as/" + role}>{participantNames[role]}</a>)}
            {scenario.id === "expired" && <a className="btn btn-quiet btn-sm" href={demoBase + "/end-of-term"}>Перейти к окончанию срока оферты</a>}
            <a className="btn btn-quiet btn-sm" href={demoBase + "/start"}>Начать заново</a>
            <a className="btn btn-quiet btn-sm" href="/login">К выбору сценария</a>
          </nav>
        </footer>
      )}
    </div>
  );
}
