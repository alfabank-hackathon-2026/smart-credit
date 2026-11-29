import { useEffect, useState, type FormEvent } from "react";
import type { ProductMatch, AssistanceCase, Recommendation } from "../../assistance/model";
import type { PurposeTag } from "../../api/types";
import { demoAssistance } from "../../assistance/useDemo";
import { Badge, Dl, ErrorNote, Field, Loading, Select, useAction } from "../../components/ui";
import { ActiveFilters } from "../../components/ActiveFilters";
import { isBoundedText, limitCodePoints } from "../../lib/applicationValidation";
import { money, months, rate } from "../../lib/format";
import { documentLabel, purposeLabel, purposeOrder } from "../../lib/labels";
import { productName } from "../../lib/presentation";
import { MAX_COMPARISON, missingNeedFields, toggleCompared } from "./agentWorkflow";

const MAX_REASON = 1_000;

function ProductTerms({ item }: { item: ProductMatch }) {
  const { product, limitation } = item;
  return (
    <Dl items={[
      ["Сумма", money(product.min_amount) + " — " + money(product.max_amount)],
      ["Срок", product.min_term_months + "–" + months(product.max_term_months)],
      ["Ставка из каталога", product.indicative_rate_bps === undefined ? "Не указана" : rate(product.indicative_rate_bps) + " годовых"],
      ["Документы", product.required_document_types.map((doc) => documentLabel[doc]).join(", ") || "Банк уточнит список"],
      ["По запросу клиента", limitation || "Подходит по условиям каталога"],
    ]} />
  );
}

function PublishedRecommendation({ recommendation }: { recommendation: Recommendation }) {
  const accepted = recommendation.status === "ACCEPTED";
  return (
    <section className="panel agent-section">
      <div className="agent-case-heading">
        <h2>{recommendation.kind === "NO_MATCH" ? "Подходящих кредитов нет" : "Рекомендация"}</h2>
        <Badge tone={accepted ? "success" : "progress"}>{accepted ? "Клиент подтвердил" : "Передано клиенту"}</Badge>
      </div>
      <p className="agent-user-text">{recommendation.reason}</p>
      {recommendation.options.length > 0 && (
        <details className="agent-disclosure">
          <summary>Предложенные кредиты</summary>
          <div className="agent-grid">
            {recommendation.options.map((item) => (
              <article className="agent-product" key={item.product.id}>
                <h3>{productName(item.product.name)}</h3>
                {item.product.id === recommendation.selectedProductId && <Badge tone="progress">Рекомендация агента</Badge>}
                <ProductTerms item={item} />
              </article>
            ))}
          </div>
        </details>
      )}
    </section>
  );
}

export function RecommendationEditor({ item, refresh }: { item: AssistanceCase; refresh: () => void }) {
  const recommendation = item.recommendation;
  const locked = recommendation?.status === "AWAITING_CLIENT" || recommendation?.status === "ACCEPTED";
  const [catalog, setCatalog] = useState<ProductMatch[] | undefined>();
  const [catalogError, setCatalogError] = useState<unknown>(null);
  const [catalogAttempt, setCatalogAttempt] = useState(0);
  const [purpose, setPurpose] = useState<PurposeTag | "">("");
  const [matchFilter, setMatchFilter] = useState("");
  const [compared, setCompared] = useState<string[]>([]);
  const [selected, setSelected] = useState("");
  const [reason, setReason] = useState("");
  const send = useAction();
  const gaps = missingNeedFields(item.need);

  useEffect(() => {
    if (locked) return;
    let active = true;
    setCatalog(undefined);
    setCatalogError(null);
    demoAssistance.catalog(item.id).then((products) => {
      if (active) setCatalog(products);
    }).catch((error: unknown) => {
      if (active) setCatalogError(error);
    });
    return () => { active = false; };
  }, [item.id, locked, catalogAttempt]);

  if (locked && recommendation) return <PublishedRecommendation recommendation={recommendation} />;

  const rows = catalog?.filter((entry) =>
    (!purpose || entry.product.purpose_tags.includes(purpose)) &&
    (matchFilter === "fit" ? !entry.limitation : matchFilter === "unfit" ? Boolean(entry.limitation) : true),
  ) ?? [];
  const comparedRows = catalog?.filter((entry) => compared.includes(entry.product.id)) ?? [];
  const fitCompared = comparedRows.filter((entry) => !entry.limitation);
  const pick = fitCompared.find((entry) => entry.product.id === selected) ?? fitCompared[0];
  const noMatch = catalog !== undefined && gaps.length === 0 && catalog.every((entry) => Boolean(entry.limitation));
  const canSend = gaps.length === 0 && reason.trim() !== "" && isBoundedText(reason, MAX_REASON) && (noMatch || pick !== undefined);

  async function publish(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canSend) return;
    const options = noMatch ? [] : fitCompared;
    await send.run(async () => {
      try {
        await demoAssistance.recommend(item.id, {
          kind: noMatch ? "NO_MATCH" : "PRODUCTS",
          needVersion: item.needVersion,
          productIds: options.map((entry) => entry.product.id),
          productVersions: Object.fromEntries(options.map((entry) => [entry.product.id, entry.product.version])),
          selectedProductId: pick?.product.id,
          reason: reason.trim(),
        });
      } finally {
        await refresh();
      }
    });
  }

  return (
    <section className="panel agent-section">
      <h2>Сравнить кредиты</h2>
      {recommendation?.status === "STALE" && (
        <p className="note" role="status">Условия изменились. Проверьте каталог и подготовьте новую рекомендацию.</p>
      )}
      {recommendation?.status === "REJECTED" && (
        <p className="note agent-user-text" role="status">
          Клиент вернул рекомендацию.{recommendation.comment ? " " + recommendation.comment : " Подготовьте новую версию."}
        </p>
      )}
      {gaps.length > 0 && <p className="note">Нужно уточнить у клиента: {gaps.join(", ")}.</p>}
      {catalogError ? <ErrorNote error={catalogError} onRetry={() => setCatalogAttempt((attempt) => attempt + 1)} /> : null}
      {!catalog && !catalogError && <Loading label="Загружаем каталог…" />}
      {catalog && (
        <>
          <div className="filters">
            <label>
              Цель кредита
              <Select id="catalog-purpose-filter" value={purpose} onChange={(event) => setPurpose(event.target.value as PurposeTag | "")}>
                <option value="">Все цели</option>
                {purposeOrder.map((code) => <option key={code} value={code}>{purposeLabel[code]}</option>)}
              </Select>
            </label>
            {gaps.length === 0 && (
              <label>
                Соответствие запросу
                <Select id="catalog-match-filter" value={matchFilter} onChange={(event) => setMatchFilter(event.target.value)}>
                  <option value="">Все кредиты</option>
                  <option value="fit">Подходят по цели, сумме и сроку</option>
                  <option value="unfit">Есть ограничения</option>
                </Select>
              </label>
            )}
          </div>
          <ActiveFilters
            filters={[
              { key: "purpose", label: "Цель кредита", value: purpose && purposeLabel[purpose], controlId: "catalog-purpose-filter", onRemove: () => setPurpose("") },
              { key: "match", label: "Соответствие запросу", value: !gaps.length && matchFilter && (matchFilter === "fit" ? "Подходят по цели, сумме и сроку" : "Есть ограничения"), controlId: "catalog-match-filter", onRemove: () => setMatchFilter("") },
            ]}
            onReset={() => { setPurpose(""); setMatchFilter(""); }} resetControlId="catalog-purpose-filter"
          />
          {rows.length === 0 && <p className="muted">По этим условиям кредитов в каталоге нет.</p>}
          {rows.length > 0 && (
            <fieldset className="agent-catalog">
              <legend>Выберите до трёх кредитов для сравнения · {comparedRows.length} из {MAX_COMPARISON}</legend>
              {rows.map((entry) => {
                const checked = compared.includes(entry.product.id);
                return (
                  <label key={entry.product.id} className="agent-catalog-option">
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={send.busy || (!checked && comparedRows.length >= MAX_COMPARISON)}
                      onChange={() => setCompared((previous) => toggleCompared(previous, entry.product.id))}
                    />
                    <span><strong>{productName(entry.product.name)}</strong><small>{entry.limitation || (gaps.length ? "Нужно уточнить запрос" : "Подходит")}</small></span>
                  </label>
                );
              })}
            </fieldset>
          )}
          {comparedRows.length > 0 && (
            <div className="agent-grid" aria-label="Сравнение кредитов">
              {comparedRows.map((entry) => (
                <article key={entry.product.id} className="agent-product">
                  <div className="agent-case-heading">
                    <h3>{productName(entry.product.name)}</h3>
                    <button type="button" className="btn btn-quiet btn-sm" disabled={send.busy} onClick={() => setCompared((previous) => toggleCompared(previous, entry.product.id))}>
                      Убрать из сравнения
                    </button>
                  </div>
                  <ProductTerms item={{ ...entry, limitation: entry.limitation || (gaps.length ? "Нужно уточнить запрос" : undefined) }} />
                </article>
              ))}
            </div>
          )}
          {gaps.length === 0 && (noMatch || pick) && (
            <form className="agent-section" onSubmit={(event) => void publish(event)}>
              {pick && (
                <Field label="Какой кредит рекомендуете?" htmlFor="agent-product-choice">
                  <Select id="agent-product-choice" value={pick.product.id} disabled={send.busy} onChange={(event) => setSelected(event.target.value)}>
                    {fitCompared.map((entry) => <option key={entry.product.id} value={entry.product.id}>{productName(entry.product.name)}</option>)}
                  </Select>
                </Field>
              )}
              {pick && <p className="muted">Остальные подходящие кредиты из сравнения клиент увидит как альтернативы. Ставку и условия банк определит после проверки заявки.</p>}
              <Field label={noMatch ? "Почему ничего не подошло и что можно изменить?" : "Почему подходит этот кредит?"} htmlFor="agent-rec-reason">
                <textarea
                  id="agent-rec-reason"
                  rows={3}
                  maxLength={2 * MAX_REASON}
                  value={reason}
                  disabled={send.busy}
                  onChange={(event) => setReason(limitCodePoints(event.target.value, MAX_REASON))}
                />
              </Field>
              {send.error ? <ErrorNote error={send.error} /> : null}
              <div className="form-actions">
                <button type="submit" className="btn btn-primary" disabled={!canSend || send.busy}>
                  {send.busy ? "Передаём…" : noMatch ? "Сообщить, что вариантов нет" : "Передать рекомендацию клиенту"}
                </button>
              </div>
            </form>
          )}
        </>
      )}
    </section>
  );
}
