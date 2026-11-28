import { useEffect, useState } from "react";
import type { AssessmentInputEnvelope, AssessmentPreferences } from "../../api/types";
import { ErrorNote, Loading, useAction } from "../../components/ui";
import { PreferencesSection } from "./DraftExtras";
import { useAssessmentInput, writeAssessmentInput } from "./assessmentInput";

export function PreferencesEditor({ id, amount, onSaved, onDirty }: {
  id: string; amount?: number; onSaved: () => Promise<void>; onDirty: (dirty: boolean) => void;
}) {
  const input = useAssessmentInput(id, true);
  return <section className="panel" id="info-preferences" data-help-fields>
    <h3>Потребность бизнеса и ограничения</h3>
    <ErrorNote error={input.error} onRetry={input.retry} />
    {input.envelope ? <LoadedPreferences key={input.envelope.version} id={id} amount={amount} envelope={input.envelope} onDirty={onDirty}
      onSaved={async saved => { input.setEnvelope(saved); await onSaved(); }} onReload={input.retry} /> : !input.error && <Loading label="Загружаем потребность бизнеса…" />}
  </section>;
}

function LoadedPreferences({ id, amount, envelope, onSaved, onDirty, onReload }: {
  id: string; amount?: number; envelope: AssessmentInputEnvelope; onSaved: (saved: AssessmentInputEnvelope) => Promise<void>;
  onDirty: (dirty: boolean) => void; onReload: () => void;
}) {
  const [prefs, setPrefs] = useState<AssessmentPreferences>(envelope.assessment_input.preferences ?? {});
  const [invalid, setInvalid] = useState(false);
  const act = useAction();
  const dirty = JSON.stringify(prefs) !== JSON.stringify(envelope.assessment_input.preferences ?? {});
  useEffect(() => { onDirty(dirty || invalid || act.busy); }, [dirty, invalid, act.busy, onDirty]);
  useEffect(() => () => onDirty(false), [onDirty]);
  async function save() {
    if (!dirty || invalid || act.busy) return;
    const saved = await act.run(() => writeAssessmentInput(id, envelope.version, { ...envelope.assessment_input, schema_version: 1, preferences: prefs }));
    if (saved) await onSaved(saved);
  }
  return <>
    <PreferencesSection prefs={prefs} onChange={setPrefs} amountKopecks={amount} onValidityChange={setInvalid} />
    <ErrorNote error={act.error} onRetry={onReload} />
    <button type="button" className="btn btn-secondary" disabled={!dirty || invalid || act.busy} onClick={() => void save()}>{act.busy ? "Сохраняем…" : "Сохранить потребность"}</button>
    {dirty && <p role="status" className="field-hint">Сохраните потребность перед отправкой ответа банку.</p>}
  </>;
}
