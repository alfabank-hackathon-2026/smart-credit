import { useRef, useState, type FormEvent } from "react";
import { ApiError } from "../../api/problem";
import type { LegalForm } from "../../api/types";
import { ErrorNote, Select, useAction } from "../../components/ui";
import { rublesInput } from "../../lib/format";
import { balanceFields, historyPeriods, monthlyFields, readFinancialForm, type Financials } from "./financialInput";

type Props = {
  id: string;
  questions?: string[];
  legalForm?: LegalForm;
  value?: Financials | null;
  onSave: (value: Financials, previous?: Financials) => Promise<void>;
  onDirty: (dirty: boolean) => void;
  onPreview?: (preview: Financials | string) => void;
  onReload: () => void;
};

const monthFormat = new Intl.DateTimeFormat("ru-RU", { month: "long", year: "numeric", timeZone: "UTC" });

function Amount({ name, label, value, path }: { name: string; label: string; value?: number | null; path?: string }) {
  return <label className="field"><span>{label}, ₽</span>
    <input id={path && `financial-field:${path}`} name={name} inputMode="decimal" defaultValue={rublesInput(value ?? undefined)} />
  </label>;
}

export function FinancialEditor(props: Props) {
  const [editing, setEditing] = useState(false);
  const [saved, setSaved] = useState(false);
  return <section className="draft-step">
    <h3>Финансовые сведения для оценки</h3>
    {editing ? <FinancialForm {...props} close={() => { setEditing(false); props.onDirty(false); }} done={() => { setEditing(false); setSaved(true); props.onDirty(false); }} /> : <>
      <p className="field-hint">{props.questions ? "Заполните сведения, которые запросил банк." : "Поступления и расходы за 12 полных месяцев, денежный резерв и график платежей по действующим долгам."}</p>
      <button type="button" id="financial-open" className="btn btn-secondary btn-sm" onClick={() => { setEditing(true); setSaved(false); }}>
        {props.value ? "Изменить финансовые сведения" : "Заполнить финансовые сведения"}
      </button>
      {saved && <p className="field-hint" role="status">Финансовые сведения сохранены в заявке.</p>}
    </>}
  </section>;
}

function FinancialForm({ id, questions, legalForm, value, onDirty, onSave, onReload, onPreview, close, done }: Props & { close: () => void; done: () => void }) {
  const [initial] = useState(value ?? undefined);
  const [periods] = useState(() => questions
    ? [...new Set(questions.filter(path => path.startsWith("months.")).map(path => path.split(".")[1]))].sort()
    : historyPeriods(new Date()));
  const ask = (path: string) => !questions || questions.includes(path);
  const debtThrough = questions?.find(path => path.startsWith("debt_schedule."))?.split(".")[1];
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
      try { financials = readFinancialForm(data, initial, id, new Date(), periods, !!questions); }
      catch (error) { throw new ApiError(422, error instanceof Error ? error.message : "Проверьте введённые значения."); }
      await onSave(financials, initial);
      done();
    });
  }
  return <form onSubmit={submit} onChange={event => {
    changed();
    if (!onPreview || !questions) return;
    try {
      onPreview(readFinancialForm(new FormData(event.currentTarget), initial, id, new Date(), periods, true));
    } catch (error) {
      onPreview(error instanceof Error ? error.message : "Проверьте введённые финансовые сведения.");
    }
  }}>
    <fieldset disabled={action.busy}>
      <legend>Показатели бизнеса</legend>
      <div className="form-grid">
        {ask("initial_cash_kopecks") && <Amount name="cash" path="initial_cash_kopecks" label="Доступный денежный резерв" value={initial?.initial_cash_kopecks} />}
        {ask("largest_customer_share_bps") && <label className="field">Доля поступлений от крупнейшего клиента, %
          <input id="financial-field:largest_customer_share_bps" name="share" inputMode="decimal" defaultValue={initial?.largest_customer_share_bps == null ? "" : initial.largest_customer_share_bps / 100} />
        </label>}
      </div>
      <p className="field-hint">Впишите фактические суммы в рублях. Если показатель равен нулю, укажите 0. Пустое поле означает, что значение неизвестно.</p>
      {periods.length > 0 && <details className="draft-disclosure" open={questions ? true : undefined}>
        <summary>Поступления и расходы по месяцам</summary>
        <p className="field-hint">В поступления включите оплату от клиентов. Исключите займы, вклады в капитал и переводы между своими счетами.</p>
        {periods.map(period => {
          const month = initial?.months?.find(row => row.period === period);
          return <fieldset className="form-grid" key={period}><legend>{monthFormat.format(new Date(period + "-01T00:00:00Z"))}</legend>
            {(Object.keys(monthlyFields) as (keyof typeof monthlyFields)[]).filter(key => ask(`months.${period}.${key}`)).map(key =>
              <Amount key={key} name={period + key} path={`months.${period}.${key}`} label={monthlyFields[key]} value={month?.[key]} />)}
          </fieldset>;
        })}
      </details>}
      {(ask("debt_schedule_known") || debtThrough) && <details className="draft-disclosure" open={questions ? true : undefined}><summary>Действующие долги</summary>
        <div className="form-grid">
          {ask("debt_schedule_known") && <label className="field">График платежей по действующим долгам
            <Select id="financial-field:debt_schedule_known" name="known" defaultValue={initial?.debt_schedule_known == null ? "" : initial.debt_schedule_known ? "yes" : "no"}>
              <option value="">Выберите</option><option value="yes">Известен, включая отсутствие долгов</option><option value="no">Неизвестен</option>
            </Select>
          </label>}
          {(!questions || debtThrough) && <label className="field">По какой месяц известен график<input id={debtThrough && `financial-field:debt_schedule.${debtThrough}`} type="month" name="through" min={debtThrough} defaultValue={initial?.debt_schedule_through} /></label>}
        </div>
        {debtThrough && <p className="field-hint">Банку нужен график по {debtThrough} включительно.</p>}
        {(!questions || debtThrough) && <>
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
        </>}
      </details>}
      {!questions && (legalForm === "LLC" || initial?.balance_sheet) && <details className="draft-disclosure"><summary>Бухгалтерский баланс</summary>
        <label className="check"><input type="checkbox" name="include-balance" checked={balance} onChange={e => setBalance(e.target.checked)} />Включить баланс в сведения</label>
        {balance && <div className="form-grid"><label className="field">Дата баланса<input name="balance-date" type="date" defaultValue={initial?.balance_sheet?.as_of} /></label>
          {(Object.keys(balanceFields) as (keyof typeof balanceFields)[]).map(key => <Amount key={key} name={key} label={balanceFields[key]} value={initial?.balance_sheet?.[key]} />)}
        </div>}
      </details>}
      <ErrorNote error={action.error} />
      {action.error instanceof ApiError && action.error.status === 409 && <button type="button" className="btn btn-secondary" onClick={() => { close(); onReload(); }}>Загрузить сохранённые данные</button>}
      <div className="form-actions">
        <button className="btn btn-primary" id="financial-save" type="submit" disabled={!dirty}>{action.busy ? "Сохраняем…" : "Сохранить финансовые сведения"}</button>
        <button type="button" className="btn btn-quiet" onClick={close}>Отменить изменения</button>
      </div>
    </fieldset>
  </form>;
}
