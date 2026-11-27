import { useEffect, useState, type FormEvent } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { clientApi, isMock } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { CompanyProfile, LegalForm, TaxRegime } from "../../api/types";
import { useSession } from "../../auth/session";
import { MoneyInput, BoundedInput } from "../../components/inputs";
import { Select, Choices, ErrorNote, Field, Loading, useAction, useTitle } from "../../components/ui";
import { limitCodePoints } from "../../lib/applicationValidation";
import { COMPANY_DATE_MIN, companyDateErrors, companyProfileFieldErrors } from "../../lib/companyDates";
import { demoCompany, demoProfile } from "../../lib/demoCompanies";
import { rub } from "../../lib/format";
import { registryLinks } from "../../lib/external";
import { financialBasisLabel, legalFormLabel, taxRegimeLabel, taxRegimesFor, vatStatusLabel } from "../../lib/labels";
import { etag, isValidInn, useIntent } from "../../lib/util";
import { CompanyTaxHistory, regimeError, selectedRegimes, taxHistoryError } from "./CompanyTaxHistory";
import { createDraft, prefillFromParams, prefillToParams } from "./products";

type Basis = NonNullable<CompanyProfile["financial_basis"]>;
type Vat = "UNKNOWN" | "EXEMPT" | "PAYER";

type Draft = {
  legal_form: LegalForm | undefined;
  inn: string;
  name: string;
  okved: string;
  registered_at: string;
  tax_periods: NonNullable<CompanyProfile["tax_periods"]>;
  regimes: TaxRegime[];
  regime_since: string;
  vat_status: Vat;
  financial_basis: Basis;
  period_from: string;
  period_to: string;
  obligations_as_of: string;
  revenue: number | null | undefined;
  profit: number | null | undefined;
  obligations: number | null | undefined;
};

type Errors = Partial<Record<keyof Draft, string>>;

const COMPANY_NAME_MAX_LENGTH = 256;
const OKVED_MAX_LENGTH = 16;

const today = () => new Date().toISOString().slice(0, 10);

function lastFullYear(): { from: string; to: string } {
  const now = new Date();
  const end = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 0));
  const start = new Date(Date.UTC(end.getUTCFullYear(), end.getUTCMonth() - 11, 1));
  return { from: start.toISOString().slice(0, 10), to: end.toISOString().slice(0, 10) };
}

export function formForInn(inn: string): LegalForm | undefined {
  return inn.length === 10 ? "LLC" : inn.length === 12 ? "IP" : undefined;
}

function fromProfile(p: CompanyProfile): Draft {
  const period = p.financial_period ?? lastFullYear();
  const tax = p.tax_periods?.[p.tax_periods.length - 1];
  return {
    legal_form: p.legal_form ?? formForInn(p.inn),
    inn: p.inn,
    name: p.name,
    okved: p.okved,
    registered_at: p.registered_at,
    tax_periods: p.tax_periods ?? [],
    regimes: tax?.regimes ?? [],
    regime_since: tax?.from ?? p.registered_at,
    vat_status: (tax?.vat_status as Vat | undefined) ?? "UNKNOWN",
    financial_basis: p.financial_basis ?? "MANAGEMENT",
    period_from: period.from,
    period_to: period.to,
    obligations_as_of: p.obligations_as_of ?? today(),
    revenue: p.revenue_12m?.amount_kopecks,
    profit: p.profit_12m?.amount_kopecks,
    obligations: p.obligations?.amount_kopecks,
  };
}

function validate(d: Draft): Errors {
  const e: Errors = {};
  if (!isValidInn(d.inn)) e.inn = "ИНН не прошёл проверку контрольной суммы.";
  else if (d.legal_form && formForInn(d.inn) !== d.legal_form)
    e.inn = d.legal_form === "IP" ? "У предпринимателя ИНН из 12 цифр." : "У ООО ИНН из 10 цифр.";
  if (!d.legal_form) e.legal_form = "Выберите форму бизнеса.";
  if (!d.name.trim()) e.name = d.legal_form === "IP" ? "Укажите ФИО предпринимателя, как в ЕГРИП." : "Укажите название, как в ЕГРЮЛ.";
  else if ([...d.name.trim()].length > COMPANY_NAME_MAX_LENGTH) e.name = `Не больше ${COMPANY_NAME_MAX_LENGTH} символов.`;
  if (!/^\d{2}(\.\d{1,2}){0,2}$/.test(d.okved.trim())) e.okved = "Код вида деятельности в формате 10.71 или 47.";
  if (!isMock) {
    const currentError = regimeError(d.legal_form, d.regimes);
    if (currentError) e.regimes = currentError;
    const historyError = taxHistoryError(d.tax_periods.slice(0, -1), d.legal_form, d.registered_at, today());
    if (historyError) e.tax_periods = historyError;
    const currentEnd = d.tax_periods.at(-1)?.to;
    if (currentEnd && currentEnd > today()) e.tax_periods = "Окончание последнего налогового периода не может быть в будущем.";
  }
  for (const field of ["revenue", "profit", "obligations"] as const) {
    if (isMock && d[field] == null) e[field] = "Укажите сумму числом.";
    else if (d[field] === null) e[field] = "Введите сумму числом или оставьте поле пустым.";
  }
  return e;
}

function toProfile(d: Draft): CompanyProfile {
  return {
    inn: d.inn,
    name: d.name.trim(),
    okved: d.okved.trim(),
    registered_at: d.registered_at,
    ...(!isMock ? {
      profile_schema_version: 2,
      legal_form: d.legal_form,
      tax_periods: [
        ...d.tax_periods.slice(0, -1),
        { ...d.tax_periods.at(-1), from: d.regime_since, regimes: d.regimes, vat_status: d.vat_status },
      ],
      financial_period: { from: d.period_from, to: d.period_to },
      financial_basis: d.financial_basis,
      obligations_as_of: d.obligations_as_of,
    } : {}),
    ...(d.revenue != null ? { revenue_12m: rub(d.revenue) } : {}),
    ...(d.profit != null ? { profit_12m: rub(d.profit) } : {}),
    ...(d.obligations != null ? { obligations: rub(d.obligations) } : {}),
  };
}

const formCopy: Record<LegalForm, { hint: string; namePlaceholder: string; nameLabel: string; registered: string; note: string }> = {
  IP: {
    hint: "ИНН из 12 цифр",
    namePlaceholder: "ИП Иванов Иван Иванович",
    nameLabel: "ФИО предпринимателя",
    registered: "Дата регистрации ИП",
    note: "Документы для ИП зависят от налогового режима.",
  },
  LLC: {
    hint: "ИНН из 10 цифр",
    namePlaceholder: "ООО «Северная пекарня»",
    nameLabel: "Название компании",
    registered: "Дата регистрации компании",
    note: "Банк проверит компанию, руководителя и владельцев.",
  },
};

export function CompanyPage() {
  const { user } = useSession();
  const [params] = useSearchParams();
  const productId = params.get("product");
  const navigate = useNavigate();
  const [draft, setDraft] = useState<Draft | null>(null);
  const [version, setVersion] = useState<number | null>(null);
  const [errors, setErrors] = useState<Errors>({});
  const [showDateErrors, setShowDateErrors] = useState(false);
  const [loadError, setLoadError] = useState<unknown>(null);
  const [saved, setSaved] = useState(false);
  const save = useAction();
  const draftIntent = useIntent();
  useTitle("Сведения о бизнесе");

  useEffect(() => {
    call(clientApi.GET("/client/company"))
      .then((c) => {
        setDraft(fromProfile(c.profile));
        setVersion(c.version);
      })
      .catch((e) => {
        if (e instanceof ApiError && e.status === 404) {
          const org = user?.organization;
          const period = lastFullYear();
          const inn = org?.inn ?? "";
          setDraft({
            legal_form: formForInn(inn),
            inn,
            name: org?.name ?? "",
            okved: "",
            registered_at: "",
            tax_periods: [],
            regimes: [],
            regime_since: "",
            vat_status: "UNKNOWN",
            financial_basis: "MANAGEMENT",
            period_from: period.from,
            period_to: period.to,
            obligations_as_of: today(),
            revenue: undefined,
            profit: undefined,
            obligations: undefined,
          });
        } else setLoadError(e);
      });
  }, [user]);

  if (loadError) return <ErrorNote error={loadError} />;
  if (!draft) return <Loading />;

  const set = <K extends keyof Draft>(key: K, value: Draft[K]) => {
    setDraft((d) => (d ? { ...d, [key]: value } : d));
    setSaved(false);
    setErrors((previous) => ({
      ...previous,
      [key]: undefined,
      ...(key === "registered_at" && { regime_since: undefined }),
      ...(key === "period_from" && { period_to: undefined }),
    }));
  };

  const latestDate = today();
  const dateErrors = companyDateErrors(draft, latestDate, !isMock);
  const dateError = (field: keyof typeof dateErrors) =>
    errors[field] ?? (draft[field] || showDateErrors ? dateErrors[field] : undefined);

  const scenario = isMock ? undefined : demoCompany(user?.organization?.inn);
  const innLocked = version !== null;
  const innForm = formForInn(draft.inn);
  const form = draft.legal_form;
  const copy = form ? formCopy[form] : null;

  function chooseForm(next: LegalForm) {
    setDraft((d) => (d ? { ...d, legal_form: next, regimes: d.regimes.filter((r) => taxRegimesFor[next].includes(r)) } : d));
    setErrors((e) => ({ ...e, legal_form: undefined }));
  }

  function toggleRegime(regime: TaxRegime) {
    set("regimes", selectedRegimes(draft!.regimes, regime));
  }

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!draft || save.busy) return;
    const form = e.currentTarget;
    const focusInvalid = () => requestAnimationFrame(() => form.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus());
    const found = validate(draft);
    setErrors(found);
    setShowDateErrors(true);
    if (Object.keys(found).length || Object.keys(companyDateErrors(draft, today(), !isMock)).length) {
      focusInvalid();
      return;
    }
    const result = await save.run(async () => {
      try {
        const company = await call(
          clientApi.PUT("/client/company", { params: { header: version ? { "If-Match": etag(version) } : {} }, body: toProfile(draft) }),
        );
        setVersion(company.version);
        if (!productId) return null;
        const product = await call(clientApi.GET("/client/products/{product_id}", { params: { path: { product_id: productId } } })).catch((error: unknown) => {
          if (error instanceof ApiError && error.status === 404) {
            throw new ApiError(404, "Продукт больше недоступен. Выберите другой в каталоге.", "PRODUCT_UNAVAILABLE");
          }
          throw error;
        });
        return await draftIntent.send((key) => createDraft(product, prefillFromParams(params), key));
      } catch (error) {
        if (!(error instanceof ApiError) || error.status !== 422) throw error;
        const fields = companyProfileFieldErrors(error.code, error.message);
        if (fields) {
          setErrors(fields);
          focusInvalid();
          return;
        }
        if (error.code === "INVALID_PROFILE") {
          throw new ApiError(422, "Проверьте сведения о компании и попробуйте сохранить снова.", error.code, error.traceId);
        }
        throw error;
      }
    });
    if (result) navigate(`/cabinet/applications/${result.id}`);
    else if (result === null) setSaved(true);
  }

  return (
    <form className="narrow" onSubmit={submit} noValidate>
      <div className="page-head">
        <h1>Сведения о бизнесе</h1>
      </div>
      <p className="lead">
        Данные из профиля подставляются в новые заявки.
      </p>

      {scenario && version === null && (
        <section className="panel">
          <h2>Данные компании</h2>
          <p>Можно подставить сведения о {scenario.name}. Проверьте их перед сохранением.</p>
          {version === null && (
            <button type="button" className="btn btn-secondary" onClick={() => {
              setDraft(fromProfile(demoProfile(scenario)));
              setErrors({});
              setSaved(false);
            }}>Подставить данные компании</button>
          )}
        </section>
      )}

      <fieldset className="panel">
        <legend>Форма бизнеса</legend>
        <Choices
          name="legal_form"
          className="form-choice"
          value={form}
          onChange={(v) => chooseForm(v)}
          options={(["IP", "LLC"] as LegalForm[]).map((f) => ({
            value: f,
            label: legalFormLabel[f],
            hint: innForm && innForm !== f
              ? innLocked ? "Не подходит к сохранённому ИНН" : "Понадобится ИНН другой формы"
              : formCopy[f].hint,
            disabled: innLocked && !!innForm && innForm !== f,
          }))}
          optionClassName={(v, on) => `form-option${on ? " on" : ""}${innLocked && innForm && innForm !== v ? " form-option-off" : ""}`}
        />
        {errors.legal_form && <p className="field-error">{errors.legal_form}</p>}
        {copy && <p className="field-hint form-note">{copy.note}</p>}
      </fieldset>

      {form && copy && (
        <>
          <fieldset className="panel form-grid">
            <legend>Реквизиты</legend>
            <Field label="ИНН" htmlFor="inn" error={errors.inn} hint={innLocked ? "ИНН сохранённого профиля не меняется" : form === "IP" ? "12 цифр" : "10 цифр"}>
              <BoundedInput
                id="inn"
                inputMode="numeric"
                limit={form === "IP" ? 12 : 10}
                digitsOnly
                value={draft.inn}
                readOnly={innLocked}
                onChange={(e) => set("inn", e.target.value)}
                aria-invalid={!!errors.inn}
              />
            </Field>
            <Field label={copy.nameLabel} htmlFor="name" error={errors.name} hint={`До ${COMPANY_NAME_MAX_LENGTH} символов`}>
              <input id="name" placeholder={copy.namePlaceholder} maxLength={2 * COMPANY_NAME_MAX_LENGTH} value={draft.name} onChange={(e) => set("name", limitCodePoints(e.target.value, COMPANY_NAME_MAX_LENGTH))} aria-invalid={!!errors.name} />
            </Field>
            <Field label="Код деятельности (ОКВЭД)" htmlFor="okved" error={errors.okved} hint="Например, 10.71 — производство хлеба">
              <BoundedInput id="okved" limit={OKVED_MAX_LENGTH} value={draft.okved} onChange={(e) => set("okved", e.target.value)} aria-invalid={!!errors.okved} />
            </Field>
            <Field label={copy.registered} htmlFor="registered_at" error={dateError("registered_at")}>
              <input id="registered_at" type="date" required min={COMPANY_DATE_MIN} max={latestDate} value={draft.registered_at} onChange={(e) => set("registered_at", e.target.value)} aria-invalid={!!dateError("registered_at")} />
            </Field>
            <p className="field-hint registry-links">
              Сверить реквизиты:{" "}
              {registryLinks.map((l, i) => (
                <span key={l.url}>
                  {i > 0 && ", "}
                  <a href={l.url} target="_blank" rel="noreferrer noopener">
                    {l.label}
                  </a>
                </span>
              ))}
            </p>
          </fieldset>

          {!isMock && (
            <fieldset className="panel form-grid">
              <legend>Налоги</legend>
              <Field label="Налоговый режим сейчас" group error={errors.regimes} hint={form === "IP" ? "Можно отметить несколько, например УСН и патент" : undefined}>
                <div className="regimes">
                  {taxRegimesFor[form].map((r) => (
                    <label key={r} className={`check regime${draft.regimes.includes(r as TaxRegime) ? " on" : ""}`}>
                      <input type="checkbox" checked={draft.regimes.includes(r as TaxRegime)} onChange={() => toggleRegime(r as TaxRegime)} aria-invalid={!!errors.regimes} />
                      {taxRegimeLabel[r]}
                    </label>
                  ))}
                </div>
              </Field>
              <Field label="Режим действует с" htmlFor="regime_since" error={dateError("regime_since")}>
                <input id="regime_since" type="date" required min={dateErrors.registered_at ? COMPANY_DATE_MIN : draft.registered_at} max={latestDate} value={draft.regime_since} onChange={(e) => set("regime_since", e.target.value)} aria-invalid={!!dateError("regime_since")} />
              </Field>
              <div className="form-grid form-grid-wide company-tax-period-fields">
                <Field label="НДС" htmlFor="vat" error={errors.vat_status}>
                  <Select id="vat" value={draft.vat_status} onChange={(e) => set("vat_status", e.target.value as Vat)} aria-invalid={!!errors.vat_status}>
                    {Object.entries(vatStatusLabel).map(([k, v]) => (
                      <option key={k} value={k}>
                        {v}
                      </option>
                    ))}
                  </Select>
                </Field>
                <Field label="Окончание последнего периода, если режим больше не действует" htmlFor="tax_period_end">
                  <input id="tax_period_end" type="date" min={draft.regime_since || COMPANY_DATE_MIN} max={latestDate} value={draft.tax_periods.at(-1)?.to ?? ""}
                    onChange={e => set("tax_periods", [...draft.tax_periods.slice(0, -1), {
                      from: draft.regime_since, regimes: draft.regimes, vat_status: draft.vat_status, to: e.target.value || undefined,
                    }])} />
                </Field>
              </div>
              <CompanyTaxHistory periods={draft.tax_periods.slice(0, -1)} form={form} registered={draft.registered_at} today={latestDate}
                error={errors.tax_periods} onChange={periods => set("tax_periods", [...periods,
                  draft.tax_periods.at(-1) ?? { from: draft.regime_since, regimes: draft.regimes, vat_status: draft.vat_status },
                ])} />
            </fieldset>
          )}

          <fieldset className="panel form-grid">
            <legend>Финансы</legend>
            <p className="field-hint form-grid-wide">
              {isMock
                ? "Укажите выручку и прибыль за последние 12 месяцев и текущий остаток долга."
                : "Укажите, если знаете. Пустые значения банк возьмёт из выписки или запросит документ. По этим цифрам кабинет подскажет комфортную сумму."}
            </p>
            {!isMock && (
              <>
                <Field label="Начало периода" htmlFor="period_from" error={dateError("period_from")}>
                  <input id="period_from" type="date" required min={COMPANY_DATE_MIN} max={latestDate} value={draft.period_from} onChange={(e) => set("period_from", e.target.value)} aria-invalid={!!dateError("period_from")} />
                </Field>
                <Field label="Конец периода" htmlFor="period_to" error={dateError("period_to")}>
                  <input id="period_to" type="date" required min={dateErrors.period_from ? COMPANY_DATE_MIN : draft.period_from} max={latestDate} value={draft.period_to} onChange={(e) => set("period_to", e.target.value)} aria-invalid={!!dateError("period_to")} />
                </Field>
                <Field label="Откуда цифры" htmlFor="basis">
                  <Select id="basis" value={draft.financial_basis} onChange={(e) => set("financial_basis", e.target.value as Basis)}>
                    {Object.entries(financialBasisLabel).map(([k, v]) => (
                      <option key={k} value={k}>
                        {v}
                      </option>
                    ))}
                  </Select>
                </Field>
              </>
            )}
            <Field label="Выручка за период" htmlFor="revenue" error={errors.revenue}>
              <MoneyInput id="revenue" value={draft.revenue ?? undefined} onChange={(v) => set("revenue", v)} invalid={!!errors.revenue} />
            </Field>
            <Field label="Чистая прибыль" htmlFor="profit" error={errors.profit} hint="Убыток укажите со знаком минус">
              <MoneyInput id="profit" allowNegative value={draft.profit ?? undefined} onChange={(v) => set("profit", v)} invalid={!!errors.profit} />
            </Field>
            <Field label="Кредиты и займы сейчас" htmlFor="obligations" error={errors.obligations} hint="Остаток долга по всем банкам">
              <MoneyInput id="obligations" value={draft.obligations ?? undefined} onChange={(v) => set("obligations", v)} invalid={!!errors.obligations} />
            </Field>
            {!isMock && (
              <Field label="Долг указан на дату" htmlFor="obligations_as_of" error={dateError("obligations_as_of")}>
                <input id="obligations_as_of" type="date" required min={COMPANY_DATE_MIN} max={latestDate} value={draft.obligations_as_of} onChange={(e) => set("obligations_as_of", e.target.value)} aria-invalid={!!dateError("obligations_as_of")} />
              </Field>
            )}
          </fieldset>
        </>
      )}

      <ErrorNote error={save.error} />
      {save.error instanceof ApiError && (save.error.code === "PRODUCT_UNAVAILABLE" || save.error.code === "PRODUCT_DOES_NOT_FIT") && (
        <Link to={`/cabinet/products?${new URLSearchParams(prefillToParams(prefillFromParams(params)))}`}>Вернуться к подбору кредита</Link>
      )}
      <div className="form-actions">
        <button className="btn btn-primary" disabled={save.busy || !form}>
          {save.busy ? "Сохраняем…" : productId ? "Сохранить и перейти к заявке" : "Сохранить"}
        </button>
        {saved && <span className="saved">Сохранено</span>}
      </div>
    </form>
  );
}
