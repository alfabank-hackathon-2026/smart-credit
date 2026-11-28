import { useEffect, useRef, useState } from "react";
import { ErrorNote, useAction } from "./ui";

export function DocumentViewer({ name, load, disabled = false }: { name: string; load: (download: boolean) => Promise<Blob>; disabled?: boolean }) {
  const action = useAction();
  const [url, setURL] = useState<string>();
  const dialog = useRef<HTMLDialogElement>(null);
  const mounted = useRef(true);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => () => { if (url) URL.revokeObjectURL(url); }, [url]);
  useEffect(() => { if (url) dialog.current?.showModal(); }, [url]);
  async function open(download: boolean) {
    const blob = await load(download);
    if (!mounted.current) return;
    const next = URL.createObjectURL(blob);
    if (download || blob.type !== "application/pdf") {
      const link = document.createElement("a"); link.href = next; link.download = name; link.click();
      window.setTimeout(() => URL.revokeObjectURL(next), 1000);
    } else setURL(next);
  }
  return <span className="document-viewer">
    <button type="button" className="btn btn-quiet btn-sm document-viewer-name" disabled={disabled || action.busy} onClick={() => void action.run(() => open(false))}>{name}</button>
    <button type="button" className="btn btn-quiet btn-sm document-viewer-download" aria-label={`Скачать ${name}`} disabled={disabled || action.busy} onClick={() => void action.run(() => open(true))}>Скачать</button>
    <ErrorNote error={action.error} />
    {url && <dialog ref={dialog} className="pdf-preview" aria-label={`Просмотр ${name}`} onCancel={() => setURL(undefined)}>
      <div><strong>{name}</strong><button type="button" className="btn btn-quiet" onClick={() => setURL(undefined)}>Закрыть просмотр</button></div>
      <iframe title={`PDF: ${name}`} src={url} />
    </dialog>}
  </span>;
}
