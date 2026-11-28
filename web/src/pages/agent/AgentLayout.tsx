import { Link } from "react-router-dom";
import { Layout } from "../../components/Layout";

export function AgentLayout() {
  return <Layout accountAction={
    <Link className="btn btn-secondary btn-sm agent-wallet-link" to="/agent/wallet">Кошелёк · ₽</Link>
  } />;
}
