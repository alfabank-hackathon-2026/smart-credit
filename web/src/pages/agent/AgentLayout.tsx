import { useOutletContext } from "react-router-dom";
import { isMock } from "../../api/http";
import { useAssistanceCases } from "../../assistance/useDemo";
import { Layout } from "../../components/Layout";
import { AgentCoinLedger, DemoAgentCoinLedger } from "./AgentCoinLedger";

export function useDemoAgentCases() {
  return useOutletContext<ReturnType<typeof useAssistanceCases>>();
}

function DemoAgentLayout() {
  const assistance = useAssistanceCases();
  return <Layout accountAction={<DemoAgentCoinLedger {...assistance} />} outletContext={assistance} />;
}

export function AgentLayout() {
  return isMock ? <DemoAgentLayout /> : <Layout accountAction={<AgentCoinLedger />} />;
}
