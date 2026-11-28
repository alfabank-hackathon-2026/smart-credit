import { Link } from "react-router-dom";
import { isMock } from "../../api/http";
import { useTitle } from "../../components/ui";
import { useAssistanceCases } from "../../assistance/useDemo";
import { AgentCoinLedger, DemoAgentCoinLedger } from "./AgentCoinLedger";

function DemoHistory() {
  return <DemoAgentCoinLedger {...useAssistanceCases()} />;
}

export function HistoricalCoinsPage() {
  useTitle("Исторические монеты");
  return <section className="panel">
    <Link to="/agent/wallet">К рублёвому кошельку</Link>
    <h1>Монеты прежней программы</h1>
    <p>Это исторические условные начисления. Они не переводятся в рубли и не входят в рублёвый кошелёк или банковскую выплату.</p>
    {isMock ? <DemoHistory /> : <AgentCoinLedger />}
  </section>;
}
