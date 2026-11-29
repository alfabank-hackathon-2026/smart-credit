import { useState } from "react";
import { ErrorNote, useAction } from "../../components/ui";
import { itemName, type Schema, usePartnerRead, usePartnerWrite } from "./api";

function Answer({ base, task, reload, borrower }: {
  base: string; task: Schema["AgentCollectionTask"] | Schema["CollectionTask"]; reload: () => Promise<void>; borrower: boolean;
}) {
  const [file, setFile] = useState<File>();
  const [text, setText] = useState("");
  const write = usePartnerWrite();
  const action = useAction();
  const path = base + "/" + encodeURIComponent(task.item.requirement_id);
  const open = task.status === "OPEN";
  const document = task.item.kind === "DOCUMENT";
  const delegated = "recipient" in task && task.recipient === "ASSIGNED_AGENT";
  async function answer() {
    let body: FormData | { value: string };
    if (document) {
      if (!file) return;
      body = new FormData();
      body.set("file", file);
    } else { body = { value: text.trim() }; }
    await write(path + "/answer", body, task.version);
    await reload();
  }
  return <article>
    <h3>{itemName(task.item)}</h3>
    <p>{open ? "Требуется ответ" : "Ответ получен"}{borrower && (delegated ? " · Назначенный агент" : " · Директор")}</p>
    {open && <form onSubmit={e => { e.preventDefault(); void action.run(answer); }}>
      {document ? <label>Файл PDF <input type="file" required accept="application/pdf" onChange={e => setFile(e.target.files?.[0])} /></label>
        : <label>Ответ банку <textarea required value={text} onChange={e => setText(e.target.value)} /></label>}
      <button className="btn btn-primary" disabled={action.busy || !(document ? file : text.trim())}>Отправить банку</button>
    </form>}
    {borrower && (delegated || ("can_delegate" in task && task.can_delegate)) && <button className="btn btn-quiet" disabled={action.busy} onClick={() => void action.run(async () => {
      await write(path + "/access", { recipient: delegated ? "BORROWER_DIRECT" : "ASSIGNED_AGENT" }, task.version, "PUT"); await reload();
    })}>{delegated ? "Отозвать разрешение" : "Разрешить помощь агента"}</button>}
    <ErrorNote error={action.error} />
  </article>;
}

export function BorrowerCollection({ id, onAnswered }: {id: string; onAnswered: () => Promise<void>}) {
  const base = "/client/applications/" + id + "/partner-collection";
  const result = usePartnerRead<Schema["CollectionTaskList"]>(base, true, true);
  if (result.missing) return null;
  if (!result.data) return <ErrorNote error={result.error} onRetry={result.reload} />;
  return <section className="panel"><h2>Запросы по папке</h2>
    {result.data.items.length === 0 && <p>Открытых запросов пока нет.</p>}
    {result.data.items.map(task => <Answer key={task.item.requirement_id + task.version} base={base} task={task} reload={async () => { await result.reload(); await onAnswered(); }} borrower />)}
  </section>;
}

export function AgentCollection({ id, path }: {id: string; path?: string}) {
  const base = path ?? "/agent/partner-cases/" + id + "/collection";
  const result = usePartnerRead<Schema["AgentCollection"]>(base, false, true);
  return <section className="panel"><h2>Ответы банку</h2><ErrorNote error={result.error} />
    {result.data && <><p role="status">{result.data.bank_status === "COMPLETE" ? "Сбор завершён" : "Ожидаем ответы"}</p>
      {result.data.tasks.map(task => <Answer key={task.item.requirement_id + task.version} base={base} task={task} reload={result.reload} borrower={false} />)}
    </>}
  </section>;
}
