import { useState, type ReactElement } from "react";

export function AttachmentRegister({ label = "Документы", children }: { label?: string; children: ReactElement[] }) {
  const count = children.length;
  const [expanded, setExpanded] = useState<boolean>();
  if (!count) return null;

  return (
    <details className="summary-documents" open={expanded ?? count <= 2}
      onToggle={event => setExpanded(event.currentTarget.open)}>
      <summary>{label} <span className="summary-document-count">{count}</span></summary>
      <ul className="attachment-list summary-documents-list" role="list" aria-label={label} tabIndex={count > 2 ? 0 : undefined}>
        {children}
      </ul>
    </details>
  );
}
