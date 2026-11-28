import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { uuid } from "../lib/util";
import type { CabinetAnswer } from "./cabinetHelp";

export type CabinetQuestion = { label: string; question: string; answers: CabinetAnswer[] };
type Transfer = CabinetQuestion & { id: string; path: string; from: string };
const Context = createContext<{
  pending?: CabinetQuestion;
  open: (path: string, question: CabinetQuestion) => void;
  consumed: () => void;
} | null>(null);

// Keep the prompt in the current account's memory. Only the single-use handle enters browser history.
export function CabinetQuestionProvider({ children }: { children: ReactNode }) {
  const location = useLocation();
  const navigate = useNavigate();
  const [transfer, setTransfer] = useState<Transfer>();
  const matches = transfer && location.pathname === transfer.path && location.state?.assistantTurn === transfer.id;
  useEffect(() => {
    if (transfer && !matches && location.key !== transfer.from) setTransfer(undefined);
  }, [transfer, matches, location.key]);
  function open(path: string, question: CabinetQuestion) {
    const id = uuid();
    setTransfer({ ...question, id, path, from: location.key });
    void navigate(path, { state: { assistantTurn: id } });
  }
  return <Context.Provider value={{ pending: matches ? transfer : undefined, open, consumed: () => setTransfer(undefined) }}>
    {children}
  </Context.Provider>;
}

export const useCabinetQuestion = () => useContext(Context);
