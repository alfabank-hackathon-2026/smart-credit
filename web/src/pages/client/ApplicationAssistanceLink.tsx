import { lazy, Suspense } from "react";
import { Link } from "react-router-dom";
import { isMock } from "../../api/http";
import { ErrorNote } from "../../components/ui";
import { useClientAssistances } from "./useClientAssistances";
import { assistanceHref } from "./clientAssistanceState";

const DemoLink = isMock ? lazy(() => import("./ClientAssistanceDemo").then(({ DemoAssistanceLink }) => ({ default: DemoAssistanceLink }))) : null;

export function ApplicationAssistanceLink({ applicationId }: { applicationId: string }) {
  if (DemoLink) return <Suspense fallback={null}><DemoLink applicationId={applicationId} /></Suspense>;
  return <LiveAssistanceLink key={applicationId} applicationId={applicationId} />;
}

function LiveAssistanceLink({ applicationId }: { applicationId: string }) {
  const { page, failure, load } = useClientAssistances(applicationId);
  if (failure) return <section className="panel next"><h2>Помощь агента</h2><ErrorNote error={failure.error} onRetry={() => void load()} /></section>;
  const match = page?.items[0];
  if (!match) return null;
  return (
    <section className="panel next">
      <h2>Помощь агента</h2>
      <Link className="btn btn-secondary" to={assistanceHref({ id: match.assistance_id })}>{match.lifecycle === "CLOSED" ? "История сопровождения" : "Открыть сопровождение"}</Link>
    </section>
  );
}
