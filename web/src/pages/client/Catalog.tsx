import { useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { useSession } from "../../auth/session";
import { demoCompany } from "../../lib/demoCompanies";
import { clientApi, isMock } from "../../api/http";
import { ApiError, call } from "../../api/problem";
import type { Product } from "../../api/types";
import catalogCards from "../../assets/catalog/catalog-cards.webp";
import { ActiveFilters } from "../../components/ActiveFilters";
import { MoneyInput, TermInput } from "../../components/inputs";
import { ErrorNote, Field, Loading, Select, useAction, useTitle } from "../../components/ui";
import { money, moneyInputIssueMessage, months, rub, type MoneyInputIssue } from "../../lib/format";
import { purposeHint, purposeLabel, purposeOrder } from "../../lib/labels";
import { useIntents } from "../../lib/util";
import { CatalogProduct } from "./CatalogProduct";
import { CATALOG_MAX_TERM_MONTHS, createDraft, misfit, parseCatalogTerm, prefillFromParams, prefillToParams, type Prefill } from "./products";

export function CatalogPage() {
  const [params, setParams] = useSearchParams();
  const location = useLocation();
  const initial = prefillFromParams(params);
  const { user } = useSession();
  const scenario = isMock ? undefined : demoCompany(user?.organization?.inn);
  const purpose = initial.purpose ?? null;
  const [amount, setAmount] = useState<number | null | undefined>(initial.amount);
  const [amountIssue, setAmountIssue] = useState<MoneyInputIssue>();
  const [termText, setTermText] = useState(initial.term ? String(initial.term) : "");
  const [inputRevision, setInputRevision] = useState(0);
  const editedSearch = useRef<string | null>(null);
  const [products, setProducts] = useState<Product[] | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [catalogAttempt, setCatalogAttempt] = useState(0);
  const create = useAction();
  const intentFor = useIntents();
  const navigate = useNavigate();
  useTitle("Подбор кредита");

  const term = parseCatalogTerm(termText.trim());
  const limits = products?.length ? {
    minAmount: Math.min(...products.map((product) => product.min_amount.amount_kopecks)),
    maxAmount: Math.max(...products.map((product) => product.max_amount.amount_kopecks)),
    minTerm: Math.min(...products.map((product) => product.min_term_months)),
    maxTerm: Math.max(...products.map((product) => product.max_term_months)),
  } : null;
  const amountError = amountIssue
    ? amountIssue === "tooLarge" && limits
      ? `Максимальная сумма в каталоге — ${money(rub(limits.maxAmount), true)}.`
      : moneyInputIssueMessage(amountIssue)
    : amount === 0
    ? "Укажите положительную сумму, например 1 500 000."
    : limits && typeof amount === "number" && (amount < limits.minAmount || amount > limits.maxAmount)
      ? `В каталоге — от ${money(rub(limits.minAmount), true)} до ${money(rub(limits.maxAmount), true)}.`
      : null;
  const termError = termText.trim() && term === undefined
    ? "Укажите целый положительный срок в месяцах."
    : limits && term !== undefined && (term < limits.minTerm || term > limits.maxTerm)
      ? `В каталоге — от ${limits.minTerm} до ${limits.maxTerm} мес.`
      : null;
  const paramsInvalid = Boolean(amountError || termError);
  const prefill: Prefill = { amount: amount && amount > 0 ? amount : undefined, term, purpose: purpose ?? undefined };

  useEffect(() => {
    let active = true;
    setProducts(null);
    setError(null);
    call(clientApi.GET("/client/products", { params: { query: purpose ? { purpose } : {} } }))
      .then((r) => {
        if (active) setProducts(r.items);
      })
      .catch((error: unknown) => {
        if (active) setError(error);
      });
    return () => { active = false; };
  }, [purpose, catalogAttempt]);

  // Keep invalid text in the inputs, but restore the fields on navigation from outside the editor.
  useEffect(() => {
    const search = new URLSearchParams(location.search);
    const editorNavigation = editedSearch.current === search.toString();
    editedSearch.current = null;
    if (editorNavigation) return;
    const previous = prefillFromParams(search);
    setAmount(previous.amount);
    setAmountIssue(undefined);
    setTermText(previous.term === undefined ? "" : String(previous.term));
    setInputRevision((revision) => revision + 1);
  }, [location.key, location.search]);

  function syncPrefill(next: Prefill, replace = true) {
    const search = new URLSearchParams(params);
    for (const key of ["purpose", "amount", "term"]) search.delete(key);
    for (const [key, value] of Object.entries(prefillToParams(next))) search.set(key, value);
    if (search.toString() === params.toString()) return;
    editedSearch.current = search.toString();
    setParams(search, { replace });
  }

  function clearFilters(field?: keyof Prefill) {
    if (!field || field === "amount") {
      setAmount(undefined);
      setAmountIssue(undefined);
      setInputRevision(revision => revision + 1);
    }
    if (!field || field === "term") setTermText("");
    syncPrefill(field ? { ...prefill, [field]: undefined } : {});
  }

  async function apply(product: Product) {
    if (paramsInvalid || misfit(product, prefill.amount, prefill.term, prefill.purpose)) return;
    const created = await create.run(async () => {
      try {
        await call(clientApi.GET("/client/company"));
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) {
          navigate(`/cabinet/company?${new URLSearchParams({ product: product.id, ...prefillToParams(prefill) })}`);
          return null;
        }
        throw e;
      }
      return intentFor(product.id).send((key) => createDraft(product, prefill, key));
    });
    if (created) navigate(`/cabinet/applications/${created.id}`);
  }

  const ranked = products
    ?.map((p) => ({ p, why: misfit(p, amountError ? undefined : prefill.amount, termError ? undefined : term, prefill.purpose) }))
    .sort((a, b) => Number(!!a.why) - Number(!!b.why));
  const fitting = ranked?.filter((r) => !r.why).length ?? 0;

  return (
    <>
      <header className="catalog-banner">
        <div className="catalog-banner-content">
          <h1>Подобрать кредит</h1>
          {scenario && (
            <button type="button" className="btn btn-secondary" onClick={() => {
              const suggestedTerm = parseCatalogTerm(String(scenario.suggested_term_months));
              setAmount(scenario.suggested_amount_kopecks);
              setAmountIssue(undefined);
              setTermText(suggestedTerm?.toString() ?? "");
              syncPrefill({ amount: scenario.suggested_amount_kopecks, term: suggestedTerm, purpose: "WORKING_CAPITAL" }, false);
            }}>Подставить параметры</button>
          )}
        </div>
        <img className="catalog-banner-art" src={catalogCards} alt="" width="840" height="420" />
      </header>
      <section className="calc panel" aria-label="Параметры кредита">
        <div className="form-grid">
          <Field label="Цель кредита" htmlFor="calc-purpose" hint={purpose ? purposeHint[purpose] : undefined}>
            <Select id="calc-purpose" value={purpose ?? ""} onChange={(event) => syncPrefill({ ...prefill, purpose: purposeOrder.find((value) => value === event.target.value) })}>
              <option value="">Любая цель</option>
              {purposeOrder.map((value) => <option key={value} value={value}>{purposeLabel[value]}</option>)}
            </Select>
          </Field>
          <Field label="Сумма" htmlFor="calc-amount" error={amountError}>
            <MoneyInput key={inputRevision} id="calc-amount" value={amount ?? undefined} invalid={!!amountError} onChange={(value, issue) => {
              setAmount(value);
              setAmountIssue(issue);
              syncPrefill({ ...prefill, amount: value ?? undefined });
            }} />
          </Field>
          <Field label="Срок, месяцев" htmlFor="calc-term" error={termError}>
            <TermInput id="calc-term" maxMonths={CATALOG_MAX_TERM_MONTHS} enforceMax value={termText} aria-invalid={!!termError} onChange={(event) => {
              const text = event.target.value;
              setTermText(text);
              syncPrefill({ ...prefill, term: parseCatalogTerm(text.trim()) });
            }} />
          </Field>
          {(amountError || termError || ranked) && <p className="calc-result" aria-live="polite">
            {amountError || termError
              ? "Проверьте параметры запроса"
              : prefill.amount || term || purpose
              ? fitting
                ? `Подходит ${fitting === 1 ? "один продукт" : fitting < 5 ? `${fitting} продукта` : `${fitting} продуктов`}`
                : purpose
                  ? "Под эту цель и условия продуктов нет — измените цель, сумму или срок"
                  : "Под эти условия продуктов нет — измените сумму или срок"
              : "Укажите сумму и срок, чтобы сравнить платежи"}
          </p>}
        </div>
        <ActiveFilters
          filters={[
            { key: "purpose", label: "Цель кредита", value: purpose && purposeLabel[purpose], controlId: "calc-purpose", onRemove: () => clearFilters("purpose") },
            { key: "amount", label: "Сумма", value: !amountError && prefill.amount !== undefined && money(rub(prefill.amount)), controlId: "calc-amount", onRemove: () => clearFilters("amount") },
            { key: "term", label: "Срок", value: !termError && term !== undefined && months(term), controlId: "calc-term", onRemove: () => clearFilters("term") },
          ]}
          onReset={() => clearFilters()} resetControlId="calc-purpose"
        />
        <Link className="catalog-help" to="/cabinet/assistance?new=1" state={{ assistanceNeed: {
          purpose: prefill.purpose,
          requested_amount_kopecks: prefill.amount,
          requested_term_months: prefill.term,
        } }}>
          Помогите подобрать кредит
        </Link>
      </section>

      <ErrorNote error={error} onRetry={() => setCatalogAttempt((attempt) => attempt + 1)} />
      <ErrorNote error={create.error} />
      {!products && !error && <Loading label="Подбираем продукты…" />}
      {products && products.length === 0 && (
        <div className="empty panel">
          <p>Банк сейчас не публикует продукты. Загляните чуть позже.</p>
        </div>
      )}
      {Boolean(ranked?.length) && <p className="catalog-note">Ставка предварительная. График и максимальный платёж банк рассчитает после проверки.</p>}
      <div className="products">
        {ranked?.map(({ p, why }) => {
          const estimate = null;
          return (
            <CatalogProduct
              key={p.id}
              product={p}
              mismatch={why}
              estimate={estimate}
              disabled={create.busy || paramsInvalid}
              onApply={() => void apply(p)}
            />
          );
        })}
      </div>
    </>
  );
}
