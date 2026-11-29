import "./activeFilters.css";

type ActiveFilter = {
  key: string;
  label: string;
  value: string | null | undefined | false;
  controlId: string;
  onRemove: () => void;
};

type Props = {
  filters: ActiveFilter[];
  onReset: () => void;
  resetControlId: string;
  disabled?: boolean;
};

export function ActiveFilters({ filters, onReset, resetControlId, disabled }: Props) {
  const active = filters.filter(filter => filter.value);
  if (!active.length) return null;

  function clear(action: () => void, controlId: string) {
    action();
    requestAnimationFrame(() => {
      const control = document.getElementById(controlId);
      const target = control && !control.matches(":disabled") ? control : document.getElementById(resetControlId);
      target?.focus();
    });
  }

  return <div className="active-filters" role="group" aria-label="Выбранные фильтры">
    {active.map(filter => (
      <button key={filter.key} type="button" className="btn btn-secondary btn-sm active-filter" disabled={disabled}
        aria-label={`Снять фильтр «${filter.label} — ${filter.value}»`} onClick={() => clear(filter.onRemove, filter.controlId)}>
        <span>{filter.label} · {filter.value}</span><span aria-hidden="true" className="active-filter-cross">×</span>
      </button>
    ))}
    <button type="button" className="btn btn-quiet btn-sm" disabled={disabled} onClick={() => clear(onReset, resetControlId)}>
      Сбросить фильтры
    </button>
  </div>;
}
