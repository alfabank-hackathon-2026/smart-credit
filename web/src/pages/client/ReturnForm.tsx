import { useState } from "react";
import { Field } from "../../components/ui";
import { isBoundedText, limitCodePoints } from "../../lib/applicationValidation";

export function ReturnForm({ id, busy, submit, cancel, required = true }: { required?: boolean; id: string; busy: boolean; submit: (comment: string) => void; cancel: () => void }) {
  const [comment, setComment] = useState("");
  const commentMax = 1000;
  const valid = (!required || !!comment.trim()) && isBoundedText(comment, commentMax);
  return (
    <form className="assistance-confirm" onSubmit={(event) => { event.preventDefault(); if (valid && !busy) submit(comment.trim()); }}>
      <Field htmlFor={id} label={required ? "Что нужно поправить" : "Что нужно поправить (необязательно)"} error={comment && !isBoundedText(comment, commentMax) ? "Проверьте комментарий, в нём должно быть до 1000 символов." : undefined}>
        <textarea autoFocus id={id} rows={2} maxLength={commentMax * 2} required={required} disabled={busy} value={comment}
          onChange={(e) => setComment(limitCodePoints(e.target.value, commentMax))} />
      </Field>
      <div className="form-actions">
        <button type="submit" className="btn btn-secondary" disabled={busy || !valid}>Отправить на доработку</button>
        <button type="button" className="btn btn-quiet" disabled={busy} onClick={cancel}>Отмена</button>
      </div>
    </form>
  );
}
