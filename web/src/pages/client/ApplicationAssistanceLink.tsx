import { lazy, Suspense } from "react";
import { Link } from "react-router-dom";
import { isMock } from "../../api/http";
import { useSession } from "../../auth/session";
import { assistanceHref, readAssistanceRefs } from "./clientAssistanceState";

const DemoLink = isMock ? lazy(() => import("./ClientAssistanceDemo").then(({ DemoAssistanceLink }) => ({ default: DemoAssistanceLink }))) : null;

export function ApplicationAssistanceLink({ applicationId }: { applicationId: string }) {
  const { user } = useSession();
  if (DemoLink) return <Suspense fallback={null}><DemoLink applicationId={applicationId} /></Suspense>;
  const org = user?.organization;
  const match = org && readAssistanceRefs(org.id).find((row) => row.applicationId === applicationId);
  if (!match) return null;
  return (
    <section className="panel next">
      <h2>Помощь агента</h2>
      <p className="next-action"><Link to={assistanceHref({ id: match.id })}>Открыть запрос о помощи</Link></p>
    </section>
  );
}
