import { lazy, type ReactNode } from "react";
import { Navigate, Route, Routes, useLocation, useMatch } from "react-router-dom";
import { getSessionEpoch } from "./api/http";
import { CabinetQuestionProvider } from "./assistant/cabinetQuestion";
import { ApiError } from "./api/problem";
import type { CurrentUser } from "./api/types";
import { clientHandoffTarget } from "./auth/clientHandoff";
import { homeFor, useSession } from "./auth/session";
import { PublicAssistant } from "./components/AssistantDock";
import { Layout } from "./components/Layout";
import { ErrorBoundary, ErrorNote, Loading, useAction } from "./components/ui";
import { AgentLayout } from "./pages/agent/AgentLayout";
import { LoginPage } from "./pages/Login";
import { ClientAccessPage } from "./pages/ClientAccess";

const Portfolio = lazy(() => import("./pages/partner/Portfolio").then(m => ({ default: m.Portfolio })));
const PartnerCasePage = lazy(() => import("./pages/partner/Portfolio").then(m => ({ default: m.PartnerCasePage })));
const Invitation = lazy(() => import("./pages/partner/Invitation").then(m => ({ default: m.Invitation })));
const IntakePage = lazy(() => import("./pages/bank/Case").then(m => ({ default: m.IntakePage })));
const QueuePage = lazy(() => import("./pages/bank/Queue").then((m) => ({ default: m.QueuePage })));
const CasePage = lazy(() => import("./pages/bank/Case").then((m) => ({ default: m.CasePage })));
const ApplicationsPage = lazy(() => import("./pages/client/Applications").then((m) => ({ default: m.ApplicationsPage })));
const ApplicationPage = lazy(() => import("./pages/client/Application").then((m) => ({ default: m.ApplicationPage })));
const CatalogPage = lazy(() => import("./pages/client/Catalog").then((m) => ({ default: m.CatalogPage })));
const LoansPage = lazy(() => import("./pages/client/Loans").then((m) => ({ default: m.LoansPage })));
const LoanPage = lazy(() => import("./pages/client/Loans").then((m) => ({ default: m.LoanPage })));
const CompanyPage = lazy(() => import("./pages/client/Company").then((m) => ({ default: m.CompanyPage })));
const PartnerWallet = lazy(() => import("./pages/agent/PartnerWallet").then((m) => ({ default: m.PartnerWalletPage })));
const CaseCommission = lazy(() => import("./pages/agent/PartnerWallet").then((m) => ({ default: m.CaseCommissionPage })));
const PartnerStatement = lazy(() => import("./pages/settlements/StatementPage").then((m) => ({ default: m.PartnerStatementPage })));
const BankPartnerSettlements = lazy(() => import("./pages/bank/PartnerSettlements").then((m) => ({ default: m.BankPartnerSettlementsPage })));

function ClientSigningLogin() {
  const { logout } = useSession();
  const action = useAction();
  return <main className="page"><section className="panel">
    <h1>Документы на подписание</h1>
    <p>Для просмотра договора войдите в кабинет заёмщика.</p>
    <button className="btn btn-primary" disabled={action.busy} onClick={() => void action.run(async () => {
      if (!await logout()) throw new Error("Не удалось выйти из кабинета. Попробуйте ещё раз.");
    })}>Войти как клиент</button>
    <ErrorNote error={action.error} />
  </section></main>;
}

function RequireRole({ roles, children }: { roles: CurrentUser["role"][]; children: ReactNode }) {
  const { user, loading } = useSession();
  const location = useLocation();
  if (loading) return <Loading label="Проверяем сессию…" />;
  if (!user) return <Navigate to="/login" replace state={{ from: location.pathname + location.search + location.hash }} />;
  if (!roles.includes(user.role) && clientHandoffTarget(location.pathname + location.hash)) return <ClientSigningLogin />;
  if (!roles.includes(user.role)) return <Navigate to={homeFor(user)} replace />;
  return (
    <ErrorBoundary key={location.pathname}>{children}</ErrorBoundary>
  );
}

function Home() {
  const { user, loading } = useSession();
  if (loading) return <Loading label="Проверяем сессию…" />;
  return <Navigate to={user ? homeFor(user) : "/login"} replace />;
}

export function App() {
  const { user, restoreError, retryRestore } = useSession();
  const onLoginPage = useMatch("/login");
  const onClientAccessPage = useMatch("/client-access");
  // Keep preparation state while authentication changes the cabinet context key.
  if (onLoginPage) return <LoginPage />;
  if (onClientAccessPage) return <ClientAccessPage />;
  if (restoreError && !onLoginPage) return (
    <PublicAssistant page="recovery"><main className="page">
      <h1>Вход в кабинет</h1>
      <ErrorNote error={new ApiError(503, restoreError)} onRetry={retryRestore} />
    </main></PublicAssistant>
  );
  return (
    <CabinetQuestionProvider key={JSON.stringify([getSessionEpoch(), user?.id, user?.organization?.id, user?.role])}><Routes>
      <Route path="/" element={<Home />} />
      <Route
        element={
          <RequireRole roles={["CLIENT"]}>
            <Layout />
          </RequireRole>
        }
      >
        <Route path="/cabinet/partner-invitation/:id?" element={<Invitation />} />
        <Route path="/cabinet" element={<ApplicationsPage />} />
        <Route path="/cabinet/assistance" element={<Navigate to="/cabinet" replace />} />
        <Route path="/cabinet/loans" element={<LoansPage />} />
        <Route path="/cabinet/loans/:id" element={<LoanPage />} />
        <Route path="/cabinet/products" element={<CatalogPage />} />
        <Route path="/cabinet/company" element={<CompanyPage />} />
        <Route path="/cabinet/applications/:id" element={<ApplicationPage />} />
      </Route>
      <Route
        element={
          <RequireRole roles={["ANALYST", "ADMIN"]}>
            <Layout />
          </RequireRole>
        }
      >
        <Route path="/bank/intakes/:id" element={<IntakePage />} />
        <Route path="/bank" element={<QueuePage />} />
        <Route path="/bank/loans" element={<LoansPage bank />} />
        <Route path="/bank/loans/:id" element={<LoanPage bank />} />
        <Route path="/bank/cases/:id" element={<CasePage />} />
      </Route>
      <Route element={<RequireRole roles={["AGENT"]}><AgentLayout /></RequireRole>}>
        <Route path="/agent/wallet" element={<PartnerWallet />} />
        <Route path="/agent/wallet/cases/:id" element={<CaseCommission />} />
        <Route path="/agent/wallet/statements/:id" element={<PartnerStatement />} />
        <Route path="/agent/portfolio" element={<Portfolio />} />
        <Route path="/agent/portfolio/:id" element={<PartnerCasePage />} />
        <Route path="/agent/*" element={<Navigate to="/agent/portfolio" replace />} />
      </Route>
      <Route element={<RequireRole roles={["ADMIN"]}><Layout /></RequireRole>}>
        <Route path="/bank/partner-settlements" element={<BankPartnerSettlements />} />
        <Route path="/bank/partner-settlements/statements/:id" element={<PartnerStatement bank />} />
      </Route>
      <Route path="*" element={<Home />} />
    </Routes></CabinetQuestionProvider>
  );
}
