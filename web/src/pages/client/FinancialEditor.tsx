import { useRef, useState, type FormEvent } from "react";
import { ApiError } from "../../api/problem";
import type { LegalForm } from "../../api/types";
import { ErrorNote, Select, useAction } from "../../components/ui";
import { rublesInput } from "../../lib/format";
import { balanceFields, historyPeriods, monthlyFields, readFinancialForm, type Financials } from "./financialInput";

type Props = {
  id: string;
  legalForm?: LegalForm;
  value?: Financials | null;
  onSave: (value: Financials, previous?: Financials) => Promise<void>;
  onDirty: (dirty: boolean) => void;
  onReload: () => void;
};

const monthFormat = new Intl.DateTimeFormat("ru-RU", { month: "long", year: "numeric", timeZone: "UTC" });

function Amount({ name, label, value }: { name: string; label: string; value?: number | null }) {
  return <label className="field"><span>{label}, ₽</span>
    <input name={name} inputMode="decimal" defaultValue={rublesInput(value ?? undefined)} />
  </label>;
}

export function FinancialEditor(props: Props) {
  const [editing, setEditing] = useState(false);
  const [saved, setSaved] = useState(false);
  return <section className="draft-step">
    <h3>Финансовые сведения для оценки</h3>
    {editing ? <FinancialForm {...props} close={() => { setEditing(false); props.onDirty(false); }} done={() => { setEditing(false); setSaved(true); props.onDirty(false); }} /> : <>
      <p className="field-hint">Поступления и расходы за 12 полных месяцев, денежный резерв и график платежей по действующим долгам.</p>
      <button type="button" className="btn btn-secondary btn-sm" onClick={() => { setEditing(true); setSaved(false); }}>
        {props.value ? "Изменить финансовые сведения" : "Заполнить финансовые сведения"}
      </button>
      {saved && <p className="field-hint" role="status">Финансовые сведения сохранены в заявке.</p>}
    </>}
  </section>;
}

function FinancialForm({ id, legalForm, value, onDirty, onSave, onReload, close, done }: Props & { close: () => void; done: () => void }) {
  const [initial] = useState(value ?? undefined);
  const [periods] = useState(() => historyPeriods(new Date()));
  const [payments, setPayments] = useState<{ key: number; item: { obligation_id: string; period: string; amount_kopecks: number | null } }[]>(() => (initial?.debt_payments ?? []).map((item, key) => ({ key, item })));
  const sequence = useRef(payments.length);
  const [dirty, setDirty] = useState(false);
  const changed = () => { setDirty(true); onDirty(true); };
  const [balance, setBalance] = useState(!!initial?.balance_sheet);
  const action = useAction();
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    void action.run(async () => {
      let financials: Financials;
      try { financials = readFinancialForm(data, initial, id, new Date(), periods); }
      catch (error) { throw new ApiError(422, error instanceof Error ? error.message : "Проверьте введённые значения."); }
      await onSave(financials, initial);
      done();
    });
  }
  return <form onSubmit={submit} onChange={changed}>
    <fieldset disabled={action.busy}>
      <legend>Показатели бизнеса</legend>
      <div className="form-grid">
        <Amount name="cash" label="Доступный денежный резерв" value={initial?.initial_cash_kopecks} />
        <label className="field">Доля поступлений от крупнейшего клиента, %
          <input name="share" inputMode="decimal" defaultValue={initial?.largest_customer_share_bps == null ? "" : initial.largest_customer_share_bps / 100} />
        </label>
      </div>
      <p className="field-hint">Впишите фактические суммы в рублях. Если показатель равен нулю, укажите 0. Пустое поле означает, что значение неизвестно.</p>
      <details className="draft-disclosure">
        <summary>Поступления и расходы по месяцам</summary>
        <p className="field-hint">В поступления включите оплату от клиентов. Исключите займы, вклады в капитал и переводы между своими счетами.</p>
        {periods.map(period => {
          const month = initial?.months?.find(row => row.period === period);
          return <fieldset className="form-grid" key={period}><legend>{monthFormat.format(new Date(period + "-01T00:00:00Z"))}</legend>
            {(Object.keys(monthlyFields) as (keyof typeof monthlyFields)[]).map(key =>
              <Amount key={key} name={period + key} label={monthlyFields[key]} value={month?.[key]} />)}
          </fieldset>;
        })}
      </details>
      <details className="draft-disclosure"><summary>Действующие долги</summary>
        <div className="form-grid">
          <label className="field">График платежей по действующим долгам
            <Select name="known" defaultValue={initial?.debt_schedule_known == null ? "" : initial.debt_schedule_known ? "yes" : "no"}>
              <option value="">Выберите</option><option value="yes">Известен, включая отсутствие долгов</option><option value="no">Неизвестен</option>
            </Select>
          </label>
          <label className="field">По какой месяц известен график<input type="month" name="through" defaultValue={initial?.debt_schedule_through} /></label>
        </div>
        <p className="field-hint">Укажите платежи за будущие месяцы, включая последний платёж по каждому долгу. Если долгов нет, оставьте список пустым.</p>
        {payments.map(({ key, item }) => <div className="form-grid" key={key}>
          <input type="hidden" name="payment-row" value={key} />
          <label className="field">Название или номер обязательства<input name={"debt-" + key} defaultValue={item.obligation_id} /></label>
          <label className="field">Месяц платежа<input name={"period-" + key} type="month" defaultValue={item.period} /></label>
          <Amount name={"amount-" + key} label="Платёж по обязательству" value={item.amount_kopecks} />
          <button type="button" className="btn btn-quiet btn-sm" onClick={() => { setPayments(rows => rows.filter(row => row.key !== key)); changed(); }}>Убрать платёж</button>
        </div>)}
        <button type="button" className="btn btn-secondary btn-sm" disabled={payments.length >= 1200} onClick={() => {
          const key = sequence.current++;
          setPayments(rows => [...rows, { key, item: { obligation_id: "", period: "", amount_kopecks: null } }]);
          changed();
        }}>Добавить платёж</button>
      </details>
      {(legalForm === "LLC" || initial?.balance_sheet) && <details className="draft-disclosure"><summary>Бухгалтерский баланс</summary>
        <label className="check"><input type="checkbox" name="include-balance" checked={balance} onChange={e => setBalance(e.target.checked)} />Включить баланс в сведения</label>
        {balance && <div className="form-grid"><label className="field">Дата баланса<input name="balance-date" type="date" defaultValue={initial?.balance_sheet?.as_of} /></label>
          {(Object.keys(balanceFields) as (keyof typeof balanceFields)[]).map(key => <Amount key={key} name={key} label={balanceFields[key]} value={initial?.balance_sheet?.[key]} />)}
        </div>}
      </details>}
      <ErrorNote error={action.error} />
      {action.error instanceof ApiError && action.error.status === 409 && <button type="button" className="btn btn-secondary" onClick={() => { close(); onReload(); }}>Загрузить сохранённые данные</button>}
      <div className="form-actions">
        <button className="btn btn-primary" type="submit" disabled={!dirty}>{action.busy ? "Сохраняем…" : "Сохранить финансовые сведения"}</button>
        <button type="button" className="btn btn-quiet" onClick={close}>Отменить изменения</button>
      </div>
    </fieldset>
  </form>;
}
