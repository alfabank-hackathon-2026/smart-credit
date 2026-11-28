# Схема bank_db

Начальная goose-миграция: `00001_bank_init.sql`. Она создаёт только структуру,
без продуктов, пользователей и тестовых заявок. `00002_scoring_attempts.sql`
добавляет попытки scoring и отдельную версию входных данных.
`00003_catalog_publication.sql` хранит версию опубликованного каталога и
запрещает несколько активных версий одного `products.id`.
`00004_contract_policy.sql` добавляет `products.requirements_policy_version`
для контрактных сидов. Прежние продукты имеют `NULL`; продукт политики
`sme-profile-v1` в этой миграции разрешён только неактивным (снято в `00006`).
Откат этой миграции отклоняется при наличии продуктов с заданной политикой,
чтобы не потерять её метаданные. `make bank-demo-seed` применяет миграции перед
загрузкой SQL. Миграция `00004` не переписывается.

`00005_profile_requirements_storage.sql` добавляет закреплённую дату правил у
дела и JSON-набор определений активного запроса. Снимки профиля, заявки и
документов, а также id/версия исходного продукта уже хранятся в `cases`.
Миграция разрешает новые типы документов в каталоге, сохраняя старые значения.
Откат отвергается, если появились данные v2 или продукты с новыми типами.

`00006_profile_v2_activation.sql` снимает запрет на активные продукты с политикой
требований. `00007_assessment.sql` разрешает политику `sme-profile-v2`, добавляет
поля поколения, даты и входных данных оценки в `cases`, версию поколения в попытки scoring и результаты проверок, а также
`assessments` (неизменяемые вход, результат и публичная проекция v2) и
`assessment_commands` (идемпотентные команды оценки). Откат запрещён при
сохранённых оценках, командах или новых входных данных.

`00008_financing_purposes.sql` разрешает цель `OTHER` в `products.purpose_tags`
и `cases.purpose_tag`. Пояснение цели отдельной колонки не имеет и хранится в
снимке заявки `cases.application_snapshot` (`purpose_description`). Откат
отклоняется, пока есть продукты или дела с `OTHER`.

| Группа | Таблицы | Назначение |
|---|---|---|
| Каталог | `products`, `product_rules`, `catalog_publication` | Версии продуктов и правил; состояние публикации полного активного каталога. |
| Дела | `cases`, `enrichment_results`, `scoring_attempts`, `score_results`, `assessments`, `assessment_commands` | Снимок заявки, текущий статус, проверки и оценка v2. |
| Решения | `decisions`, `info_requests`, `offers`, `audit_log` | Ручные и автоматические решения, запросы данных, оферты и аудит. |
| Доставка | `outbox`, `processed_events`, `idempotency_keys` | Атомарная публикация, защита от повтора Kafka и HTTP-команд. |

`cases.current_scoring_attempt_id` указывает на текущую попытку с той же
`scoring_input_revision`. Начало новой попытки сразу скрывает прежний score;
изменение исходных данных должно повышать revision и сбрасывать указатель в
одной транзакции. Завершение старой попытки сохраняется в истории, но не
становится текущим. Только актуальная оценка `ASSESSED` добавляется в
`score_results`; остальные доменные ответы и технические ошибки хранятся в
`scoring_attempts`. Старые demo-строки `score_results` без attempt_id видны
только до первой попытки или смены revision. Видимые изменения scoring
повышают `cases.version`, чтобы ETag карточки менялся.

`cases.id` равен `application_id` из `client.events`. Идентификаторы
организации, клиента и аналитика не имеют внешних ключей: ими владеют другие БД.
Для исходного `cases.product_id` тоже нет FK: событие с неизвестным продуктом
должно остаться доступным для ручного разбора. Оферта, напротив, может ссылаться
только на известную версию продукта.

Денежные поля — целые копейки, ставки — basis points, время — `timestamptz`.
Снимки исходных данных хранятся в `jsonb`, а поля очереди и поиска вынесены в
колонки с индексами. `score_results` проверяет соответствие score и grade
границам из ТЗ. `outbox.payload` содержит полный сериализованный protobuf
`Event`; relay публикует эти байты без реконструкции события.

Приём `client.events` должен менять дело, добавлять запись аудита и
`processed_events` в одной транзакции. Переход банка, публикуемый клиенту,
должен в той же транзакции создавать строку `outbox`. Offset Kafka
подтверждается только после commit.


## Телеметрия, обеспечение и обслуживание кредитов

Диапазон миграций: `00001–00018`.

| Версия | Изменение |
|---|---|
| `00009` | Trace context application outbox. |
| `00010` | Комментарии таблиц. |
| `00011` | Capabilities версии продукта: `financing_modes` (`SINGLE`, `NON_REVOLVING_LINE`) и `security_kinds`. NULL сохраняет поведение прежнего разового продукта. |
| `00012` | `application_securities`, `offers.credit_terms`, кредит и все таблицы обслуживания; связь `cases.loan_id`, loan inbox/idempotency/outbox. |
| `00013` | Комментарии кредитных таблиц. |

`loans` связан с делом через уникальный `application_id`; обратный составной FK `(cases.id,cases.loan_id)` не допускает привязать чужой кредит. `loan_requests` объединяет транши и погашения, `loan_schedule` хранит график. `loan_transactions` и `loan_audit` защищены от UPDATE/DELETE. Deferred triggers проверяют при commit совпадение остатков с проводками и резервами, единственную выдачу SINGLE и лимит запросов. Условия принятой/подписанной оферты нельзя переписать.

События кредита публикуются отдельным `loan_outbox`, команды дедуплицирует `loan_processed_events`. Это отдельные версии агрегата Loan, не версия дела. Миграции не включают runtime flags автоматически: базовые `BANK_LOAN_EVENTS_ENABLED` и `CLIENT_LOAN_EVENTS_ENABLED` по умолчанию false, локальный demo-overlay включает оба.

Подробные связи — [модель данных](../../../docs/DATA_MODEL.md), поведение — [README bank-service](../README.md). Установка: `make bank-db-up`, контроль `make bank-db-status`. Откат схемы обслуживания удаляет её таблицы, поэтому восстановление заполненного стенда требует проверенной резервной копии, а не слепого `bank-db-down`.

`00015_unfunded_signed_replacement.sql` разрешает изменить лимит ещё не выданного
кредита только по подписанной замещающей оферте. Лимит, состояние, резервы и версия
меняются одним UPDATE. Наличие проводок или задолженности сохраняет запрет на
изменение лимита; старые оферты и журнал операций остаются историей.


## Миграции партнёрского канала

`00014` добавляет банковскую сторону расчётов с партнёром; `00015` — замену подписанных условий до фактической выдачи; `00016–00017` — раннее банковское дело и транспорт; `00018` — сохранение согласованного графика замещающей оферты.
`00019_counteroffer_review.sql` adds AGENT_NEGOTIATION, internal-only NEGOTIATION
source offers, one bank review per application, immutable proposal snapshots with
assessment provenance, authorized command results and transactional inbox. Final
ordinary offers have unique negotiation/proposal provenance and agent decision ID.
`00020_counteroffer_offer_immutability.sql` freezes financial fields of source and
final offers while retaining the existing acceptance/signing status transitions.
Neither migration transfers business records or activates the process. Downgrade
19 is refused after review history exists. Apply both before deploying bank code.
