import type { ReactNode } from "react";
import "./attachmentRow.css";

type Props = { name: string; detail?: ReactNode; children?: ReactNode };

export function AttachmentRow({ name, detail, children }: Props) {
  return (
    <div className="attachment-row">
      <div className="attachment-file">
        <svg aria-hidden="true" focusable="false" width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
          <path d="M13 3H6a1 1 0 0 0-1 1v16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1V9z M13 3v6h6 M9 13h6 M9 17h5" />
        </svg>
        <div>
          <strong className="attachment-name">{name}</strong>
          {detail && <div className="attachment-detail">{detail}</div>}
        </div>
      </div>
      {children && <div className="attachment-actions">{children}</div>}
    </div>
  );
}
