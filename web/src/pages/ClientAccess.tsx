import { Navigate } from "react-router-dom";
import { useSession } from "../auth/session";
import { ApiError } from "../api/problem";
import { ErrorNote, Loading } from "../components/ui";

export function ClientAccessPage() {
  const { loading, restoreError, retryRestore, clientAccessTarget } = useSession();
  if (clientAccessTarget) return <Navigate to={clientAccessTarget} replace />;
  return <main className="page"><h1>Документы по заявке</h1>
    {loading ? <Loading label="Открываем кабинет клиента…" /> :
      <ErrorNote error={new ApiError(restoreError ? 401 : 400, restoreError ?? "Откройте полную ссылку, полученную от агента.")} onRetry={retryRestore} />}
  </main>;
}
