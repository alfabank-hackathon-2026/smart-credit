import { Link, useOutletContext } from "react-router-dom";
import { isMock } from "../../api/http";
import { useAssistanceCases } from "../../assistance/useDemo";
import { Layout } from "../../components/Layout";

export function useDemoAgentCases() {
  return useOutletContext<ReturnType<typeof useAssistanceCases>>();
}

function DemoAgentLayout() {
  const assistance = useAssistanceCases();
  return <Layout accountAction={<WalletLink />} outletContext={assistance} />;
}

function WalletLink() {
  return <Link className="btn btn-secondary btn-sm agent-wallet-link" to="/agent/wallet">Кошелёк · ₽</Link>;
}

export function AgentLayout() {
  return isMock ? <DemoAgentLayout /> : <Layout accountAction={<WalletLink />} />;
}
