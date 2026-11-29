import { useEffect, useRef, useState, type ReactNode } from "react";
import { AttachmentRow } from "./AttachmentRow";
import { ErrorNote, useAction } from "./ui";

type Props = {
  name: string;
  contentType?: string;
  detail?: ReactNode;
  load: (download: boolean) => Promise<Blob>;
  disabled?: boolean;
};

function isPDF(contentType: string) {
  return contentType.split(";", 1)[0].trim().toLowerCase() === "application/pdf";
}

export function DocumentViewer({ name, contentType, detail, load, disabled = false }: Props) {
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
    if (download || !isPDF(blob.type)) {
      const link = document.createElement("a"); link.href = next; link.download = name; link.click();
      window.setTimeout(() => URL.revokeObjectURL(next), 1000);
    } else setURL(next);
  }
  const canPreview = !contentType || isPDF(contentType);
  return <>
    <AttachmentRow name={name} detail={detail}>
      {canPreview && <button type="button" className="btn btn-secondary btn-sm" aria-label={`Открыть ${name}`} disabled={disabled || action.busy} onClick={() => void action.run(() => open(false))}>Открыть</button>}
      <button type="button" className="btn btn-quiet btn-sm attachment-download" aria-label={`Скачать ${name}`} title={`Скачать ${name}`} disabled={disabled || action.busy} onClick={() => void action.run(() => open(true))}>
        <svg aria-hidden="true" focusable="false" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
          <path d="M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4" />
        </svg>
        <span>Скачать</span>
      </button>
    </AttachmentRow>
    <ErrorNote error={action.error} />
    {url && <dialog ref={dialog} className="pdf-preview" aria-label={`Просмотр ${name}`} onClose={() => setURL(undefined)}>
      <div><strong>{name}</strong><button type="button" className="btn btn-quiet" onClick={() => dialog.current?.close()}>Закрыть просмотр</button></div>
      <iframe title={`PDF: ${name}`} src={url} />
    </dialog>}
  </>;
}
