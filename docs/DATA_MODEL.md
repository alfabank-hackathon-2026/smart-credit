# Модель данных

Партнёрские таблицы приведены отдельным разделом ниже. Схемы построены по goose-миграциям: auth `00001–00003`, client-service `00001–00033`, bank-service `00001–00021`, agent-service `00001–00011`. Показаны ключи, статусы, версии, деньги и связи; полный список колонок и `CHECK` — в миграциях.

Общие правила:

* четыре БД в одном PostgreSQL 16, у каждой свой владелец (`auth_user`, `client_user`, `bank_user`, `agent_user`, см. `deploy/postgres/init-dbs.sh`);
* межбазовых внешних ключей нет; ID пользователей, организаций и заявок совпадают по значению, но целостность между БД обеспечивают события;
* деньги — `bigint` в копейках (`*_kopecks`), ставки — `integer` в базисных пунктах (`*_bps`);
* оптимистическая блокировка — колонка `version`; порядок событий — `aggregate_version`, `client_event_version`, `bank_event_version`;
* цели финансирования (`purpose_tag`, `purpose_tags`) — `WORKING_CAPITAL`, `EQUIPMENT`, `EXPANSION`, `OTHER` (client 00005, bank 00008);
* типы массивов на схемах записаны как `text_array`.

## auth_db

Владелец — `auth`. Только учётные записи и сессии; финансовых данных нет. Пароли хранятся как Argon2id PHC, refresh-токены — только SHA-256. Роль `CLIENT` обязана иметь `org_id`, `AGENT`/`ANALYST`/`ADMIN` — нет. У AGENT `can_submit=false`; ID агента совпадает с auth subject, но не связан межбазовым FK.

```mermaid
erDiagram
    organizations |o--o{ users : "org_id"
    users ||--o{ refresh_tokens : "user_id"

    organizations {
        uuid id PK
        text inn UK "10 или 12 цифр"
        text name
    }
    users {
        uuid id PK
        text email UK "lower(email)"
        text password_hash "argon2id"
        text role "CLIENT, AGENT, ANALYST, ADMIN"
        uuid org_id FK "только CLIENT"
        boolean can_submit
        boolean is_active
    }
    refresh_tokens {
        bytea token_hash PK "sha256"
        uuid user_id FK
        timestamptz expires_at "не более 7 дней"
        timestamptz revoked_at
    }
```

## client_db

Владелец — `client-service`. Источник истины для профиля компании, черновика, загруженных файлов и действий клиента. Таблицы `products`, `info_requests`, `offers` и `applications.status` — проекции из `bank.events`; клиентская часть не видит скоринг, бюро и комментарии аналитика. Содержимое файлов лежит в приватном S3 bucket, в БД — `storage_bucket`, `storage_key`, MIME, размер и SHA-256. Legacy volume оставлен для явной миграции, runtime fallback на него нет. Удаление черновика (`DELETE /client/applications/{id}`, только `DRAFT`) стирает строку заявки, её документы и ленту и оставляет запись в `deleted_drafts`; worker использует tombstone и `document_objects` для надёжной очистки S3. Реестр не имеет FK на заявку: удаление метаданных не должно терять задачу уборки. До создания заявки документ может принадлежать сопровождению.

```mermaid
erDiagram
    companies ||--o{ applications : "org_id"
    applications ||--o{ application_documents : "application_id"
    applications ||--o{ info_requests : "application_id"
    applications ||--o{ offers : "application_id"
    applications ||--o{ timeline_entries : "application_id"
    offers |o--o{ timeline_entries : "offer_id подписи"
    applications |o--o{ outbox : "generated application_id"
    applications |o--o{ idempotency_keys : "application_id"

    companies {
        uuid org_id PK "из auth_db, без FK"
        text inn
        bigint revenue_12m_kopecks "nullable с v2"
        bigint profit_12m_kopecks
        bigint obligations_kopecks
        integer profile_schema_version "2 или NULL"
        text legal_form "IP, LLC"
        jsonb tax_periods
        jsonb financial_period
        text financial_basis
        bigint version
    }
    products {
        uuid id PK "проекция каталога банка"
        bigint version
        text code UK
        text_array purpose_tags "жёсткое ограничение целей"
        bigint min_amount_kopecks
        bigint max_amount_kopecks
        integer indicative_rate_bps
        text_array required_document_types
        text requirements_policy_version
        text_array financing_modes "SINGLE, NON_REVOLVING_LINE"
        text_array security_kinds "GUARANTEE, COLLATERAL"
    }
    applications {
        uuid id PK "= cases.id в bank_db"
        uuid org_id FK
        uuid client_user_id
        uuid product_id "без FK"
        bigint product_version
        jsonb product_snapshot
        jsonb company_snapshot
        bigint requested_amount_kopecks
        integer requested_term_months
        text purpose_tag "WORKING_CAPITAL ... OTHER"
        text purpose_description "до 1000 символов, обязателен для OTHER"
        text status "DRAFT ... CLOSED"
        text pending_action "INFO_SENT, ACCEPT_PENDING, ..."
        date requirements_reference_date
        jsonb bank_requirements_plan
        jsonb assessment_input "Submission v1, в т.ч. минимальная сумма"
        jsonb public_assessment "PublicResult"
        jsonb credit_request
        jsonb securities
        uuid loan_id "ссылка на банковский кредит"
        uuid source_application_id "история повторной заявки"
        bigint version
        bigint client_event_version
        bigint bank_event_version
    }
    deleted_drafts {
        uuid application_id PK "без FK, заявка удалена"
        uuid org_id
        timestamptz deleted_at
        timestamptz documents_cleaned_at "очистка файлов worker'ом"
    }
    application_documents {
        uuid id PK
        uuid application_id FK
        text document_type
        text storage_key UK "не отдаётся наружу"
        text storage_bucket
        text content_type
        bigint size_bytes "до 5 MiB"
        text sha256
        boolean is_mock "всегда true"
        text requirement_id
        date coverage_from
        date coverage_to
    }
    info_requests {
        uuid id PK "id запроса банка"
        uuid application_id FK
        text_array required_fields
        text_array required_document_types
        jsonb requirements "v2"
        boolean is_active "один активный"
    }
    offers {
        uuid id PK "id оферты банка"
        uuid application_id FK
        text kind "OFFER, COUNTER_OFFER"
        bigint amount_kopecks
        integer term_months
        integer rate_bps
        timestamptz expires_at
        boolean is_active "одна активная"
        jsonb credit_terms
    }
    timeline_entries {
        uuid id PK
        uuid application_id FK
        text status
        text actor_type "SYSTEM, CLIENT"
        uuid offer_id FK "nullable, подписанная оферта"
        uuid event_id
    }
    outbox {
        uuid event_id PK
        text topic "client.events"
        uuid aggregate_id "APPLICATION или Loan"
        text aggregate_type
        bigint aggregate_version UK
        text event_type
        bytea payload "protobuf Event"
        timestamptz published_at
    }
    processed_events {
        uuid event_id PK
        text topic "bank.events"
        text aggregate_id "id заявки или catalog"
        bigint aggregate_version UK
    }
    idempotency_keys {
        uuid actor_id PK
        text route PK
        uuid idempotency_key PK
        bytea request_hash
        jsonb response_body
        uuid application_id FK
        timestamptz expires_at
    }
```

## bank_db

Владелец — `bank-service`. Источник истины для продуктов и правил, дела (`cases.id` равен ID клиентской заявки), обогащения, скоринга, оценки v2, решений, оферт и аудита. Клиентские данные попадают сюда только как снимки (`company_snapshot`, `application_snapshot`, `documents_snapshot`) из событий `client.events`. `cases.product_id` намеренно без FK, чтобы дело с неизвестным продуктом попадало на ручной разбор.

```mermaid
erDiagram
    products ||--|| product_rules : "id, version"
    cases ||--o{ enrichment_results : "case_id"
    cases ||--o{ scoring_attempts : "case_id"
    cases |o--o| scoring_attempts : "current_scoring_attempt_id"
    scoring_attempts |o--o| score_results : "attempt_id"
    cases ||--o{ score_results : "case_id"
    cases ||--o{ assessments : "case_id"
    cases ||--o{ assessment_commands : "case_id"
    cases ||--o{ decisions : "case_id"
    score_results |o--o{ decisions : "score_result_id"
    decisions ||--o{ offers : "decision_id"
    decisions |o--o{ info_requests : "decision_id"
    cases ||--o{ offers : "case_id"
    cases ||--o{ info_requests : "case_id"
    cases ||--o{ audit_log : "case_id"
    cases |o--o{ idempotency_keys : "case_id"

    products {
        uuid id PK
        bigint version PK
        text code
        text_array purpose_tags
        bigint min_amount_kopecks
        bigint max_amount_kopecks
        integer indicative_rate_bps
        text_array required_document_types
        text requirements_policy_version "NULL, sme-profile-v1, sme-profile-v2"
        boolean is_active "одна активная версия"
        text_array financing_modes
        text_array security_kinds
    }
    product_rules {
        uuid product_id PK, FK
        bigint product_version PK, FK
        integer max_amount_to_revenue_bps
        integer max_overdue_days
        integer rate_grade_a_bps
        integer rate_grade_b_bps
        integer offer_ttl_hours
    }
    cases {
        uuid id PK "= applications.id"
        uuid org_id
        uuid client_user_id
        uuid product_id "без FK"
        bigint product_version
        text company_inn
        jsonb company_snapshot
        jsonb application_snapshot "в т.ч. purpose_description"
        jsonb documents_snapshot
        bigint requested_amount_kopecks
        integer requested_term_months
        text purpose_tag
        text status "VALIDATION ... EXPIRED"
        text recommendation
        uuid assignee_id "из auth_db"
        text_array triggered_rules
        timestamptz next_run_at
        timestamptz lease_until
        bigint version
        bigint audit_version
        bigint client_event_version
        bigint scoring_input_revision
        uuid current_scoring_attempt_id FK
        bigint assessment_generation
        jsonb assessment_input
        jsonb assessment_sources
        uuid loan_id FK "пара id, loan_id"
    }
    enrichment_results {
        bigint id PK
        uuid case_id FK
        text source "COMPANY, CREDIT_HISTORY"
        text outcome "SUCCESS, ERROR"
        bigint assessment_generation
    }
    scoring_attempts {
        uuid id PK
        uuid case_id FK
        bigint input_revision
        text status "PENDING, ASSESSED, ..."
        jsonb request
        jsonb response
        bigint assessment_generation
    }
    score_results {
        bigint id PK
        uuid case_id FK
        uuid attempt_id FK, UK
        integer score "0..1000"
        text grade "A..E"
        text model_version
    }
    assessments {
        text id PK
        uuid case_id FK
        bigint input_revision
        bigint assessment_generation UK
        jsonb result "полный, для банка"
        jsonb public_result "allowlist для клиента"
        timestamptz valid_until
    }
    assessment_commands {
        uuid case_id PK, FK
        uuid idempotency_key PK
        uuid actor_id
        bigint expected_version
        bigint generation
    }
    decisions {
        uuid id PK
        uuid case_id FK
        text actor_type "SYSTEM, ANALYST"
        uuid actor_id
        text outcome "APPROVE, COUNTER, REQUEST_INFO, MANUAL_REVIEW, REJECT"
        bigint score_result_id FK
        text internal_comment "обязателен у ANALYST"
    }
    info_requests {
        uuid id PK
        uuid case_id FK
        uuid decision_id FK
        text status "OPEN, FULFILLED, CANCELLED"
        jsonb requirements
    }
    offers {
        uuid id PK
        uuid case_id FK
        uuid decision_id FK
        text kind "OFFER, COUNTER_OFFER"
        bigint amount_kopecks
        integer term_months
        integer rate_bps
        text status "AVAILABLE, ACCEPTED, DECLINED, EXPIRED, SIGNED"
        jsonb credit_terms
        timestamptz expires_at
    }
    audit_log {
        uuid id PK
        uuid case_id FK
        bigint case_version
        text action "в т.ч. CLIENT_EVENT_SKIPPED"
        text actor_type "SYSTEM, ANALYST, CLIENT"
        jsonb details
    }
    outbox {
        uuid event_id PK
        text topic "bank.events"
        text aggregate_id "id дела или catalog"
        bigint aggregate_version UK
        text event_type "ApplicationPublicStatePublished, ProductCatalogPublished"
        bytea payload
        timestamptz published_at
    }
    processed_events {
        uuid event_id PK
        text topic "client.events"
        uuid aggregate_id
        bigint aggregate_version UK
    }
    idempotency_keys {
        uuid actor_id PK
        text route PK
        uuid idempotency_key PK
        uuid case_id FK
    }
    catalog_publication {
        boolean singleton PK
        bigint version
        bytea content_hash
    }
```

Частичные уникальные индексы закрепляют инварианты: одна активная версия продукта (`products_one_active_code_idx`, `products_one_active_id_idx`), один открытый запрос данных (`info_requests_one_open_idx`), одна доступная оферта (`offers_one_available_idx`) на дело; в client_db — один активный запрос и одна активная оферта на заявку.


## Сопровождения в client_db

![Потребности, права доступа и рабочие материалы](diagrams/assistance-db.svg)

Client-service владеет областью доступа и всеми финансовыми материалами. Отдельная БД агента получает только сведения о назначениях и подтверждённых этапах. Необозначенные ниже связи по `application_id`, `grant_id` и ID ресурса — логические, а не подразумеваемые FK.

```mermaid
erDiagram
    credit_needs ||--o{ client_assistances : "org_id, need_id"
    credit_needs ||--o{ client_assistance_grants : "org_id, need_id"
    client_assistances ||--o{ client_assistance_grants : assistance_id
    client_assistances ||--o{ client_assignment_states : assistance_id
    client_assistances ||--o{ assistance_recommendations : assistance_id
    client_assistances ||--o{ assistance_change_sets : assistance_id
    client_assistances ||--o{ assistance_prepared_documents : assistance_id
    client_assistances ||--o{ assistance_document_requests : assistance_id
    assistance_document_requests |o--o{ assistance_prepared_documents : request_id
    client_assistances ||--o{ assistance_workflow_audit : assistance_id
    client_assistances ||--o{ assistance_milestones : assistance_id
    client_assistances |o--o{ document_objects : assistance_id

    credit_needs {
        uuid id PK
        uuid org_id
        bigint version
        uuid source_application_id UK
        bigint source_application_version
        bigint requested_amount_kopecks
        bigint minimum_useful_amount_kopecks
    }
    client_assistances {
        uuid id PK
        uuid request_id UK
        uuid org_id FK
        uuid need_id FK
        uuid application_id
        bigint consent_version
        bigint request_version
        bigint event_version
        timestamptz closed_at
        text close_reason
    }
    client_assistance_grants {
        uuid id PK
        uuid assistance_id FK
        uuid assignment_id UK
        uuid agent_id
        uuid org_id FK
        uuid need_id FK
        uuid application_id
        bigint version
        timestamptz revoked_at
    }
    client_assignment_states {
        uuid assignment_id PK
        uuid assistance_id FK
        bigint version
        jsonb snapshot
    }
    assistance_recommendations {
        uuid id PK
        uuid assistance_id FK
        jsonb snapshot
    }
    assistance_change_sets {
        uuid id PK
        uuid assistance_id FK
        uuid application_id
        jsonb snapshot
    }
    assistance_document_requests {
        uuid id PK
        uuid assistance_id FK
        jsonb snapshot "требования, версии, review"
    }
    assistance_prepared_documents {
        uuid id PK
        uuid assistance_id FK
        uuid grant_id
        uuid application_id "nullable до заявки"
        uuid request_id FK "nullable"
        uuid item_id
        text storage_bucket
        text storage_key
        text review_status "UPLOADED, ACCEPTED, REJECTED"
        uuid uploaded_by
        timestamptz expires_at "по умолчанию плюс 24 часа"
        timestamptz applied_at
        timestamptz bank_transferred_at
    }
    document_objects {
        text bucket PK
        text object_key PK
        uuid application_id "nullable, без FK"
        uuid assistance_id FK "nullable"
        text sha256
        timestamptz delete_requested_at
        timestamptz deleted_at
    }
    assistance_workflow_audit {
        uuid id PK
        uuid assistance_id FK
        uuid actor_id
        text action
        uuid resource_id
    }
    assistance_milestones {
        uuid id PK
        uuid assistance_id FK
        uuid application_id
        text stage
        uuid resource_id
        jsonb snapshot
    }
```

На потребность и заявку разрешено одно открытое сопровождение; на сопровождение — один неотозванный grant, на assignment — один grant. Рекомендации, пакеты и запросы документов хранят версионные JSON-снимки; применение проверяет актуальность версии и согласие клиента. `assistance_workflow_audit` фиксирует действия, `assistance_milestones` — подтверждённые факты; уникальность `(assistance_id, application_id, stage, resource_id)` исключает повторный факт.

`assistance_outbox` публикует `client.assistance.events` и имеет собственную уникальность `(producer, aggregate_type, aggregate_id, aggregate_version)`. `client_agent_processed_events` дедуплицирует `agent.events` по ID/версии назначения и проверяет `payload_hash`. Эти сущности отделены от application outbox и `processed_events` банковских проекций.

## Кредиты в bank_db и client_db

![Банковский кредит и неизменяемая история](diagrams/loan-db.svg)

| Таблица | Назначение и ключевые ограничения |
|---|---|
| bank `application_securities` | Обеспечение по делу, позиция уникальна в заявке; `PENDING`, `VERIFIED`, `REJECTED`. Отказ требует публичной причины. |
| bank `loans` | Авторитетный кредит; `application_id` уникален и FK на `cases`. `cases(id, loan_id)` ссылается на тот же кредит составным FK. Версия, лимит, выдано, резерв, основной долг, проценты и `as_of_date`; условия и публичный снимок — `state` JSON. |
| bank `loan_requests` | Транши и погашения (`TRANCHE`, `SCHEDULED`, `EARLY_PARTIAL`, `EARLY_FULL`), `PENDING`, `DISBURSED`, `POSTED`, `REJECTED`. `POSTED` обязан сходиться по principal+interest; не больше 100 запросов каждого класса на кредит. |
| bank `loan_schedule` | График: дата, начисленные/оплаченные части основного долга и процентов. |
| bank `loan_transactions` | Неизменяемые `DISBURSEMENT`, `INTEREST_ACCRUAL`, `REPAYMENT`. Одна проводка на request, одно начисление на день; составной FK `(loan_id, request_id)`. |
| bank `loan_audit` | Неизменяемая история действий, уникальная `(loan_id, version)`. |
| bank `loan_processed_events` | Inbox команд, уникальные event и `(loan_id, command_version)`, fingerprint 32 байта. |
| bank `loan_idempotency` | Отпечаток и сохранённый ответ по `(org_id, resource_id, operation, key)`. |
| bank `loan_outbox` | `bank.events`, сохранённый protobuf и trace context; уникальная версия кредитного агрегата. |
| client `client_loans` | Проекция полного банковского кредита/истории; `application_id` уникален, `bank_version` отделён от `command_version`. Статусы `ACTIVE`, `OVERDUE`, `REPAID`, `CLOSED`. |
| client `client_loan_list_versions` | Версия списка кредитов организации. |
| client `client_loan_pending_requests` | Pending до банковского подтверждения, ключ `(loan_id, kind, request_id)`; payload обязан содержать тот же ID и статус `PENDING`. |
| client `client_loan_commands` | Идемпотентный ответ по `(org_id, loan_id, kind, idempotency_key)`, composite FK на кредит своей организации. |

Deferred constraint triggers проверяют остатки `loans` против проводок и резервов при commit. Уменьшить накопленную выдачу, откатить дату или поменять владельца/лимит нельзя; принятая оферта защищена от изменения условий. `SINGLE` допускает одну выдачу; для `NON_REVOLVING_LINE` погашение не восстанавливает израсходованный лимит.

С client migration 00010 `outbox.aggregate_id` больше не имеет прямого FK на `applications`: тип `APPLICATION` либо `Loan` выбирает generated `application_id`/`loan_id` с соответствующим FK. Уникальность порядка теперь `(aggregate_type, aggregate_id, aggregate_version)`. `LoanPublicStatePublished` передаёт полный снимок, график, транши, погашения и проводки; это не изменение application status.

## agent_db

![Очередь, слоты, назначения и монеты](diagrams/agent-db.svg)

Владелец — `agent-service`. Миграции `00001–00011`. Финансовая анкета и приватные ответы принадлежат client-service; агентская БД хранит оригиналы исходной папки в `partner_documents`, безопасную проекцию условий и собственный рублёвый учёт. Банковский скоринг сюда не передаётся. `agents.id` соответствует `auth.users.id` только по значению.

| Таблица | Данные и инварианты |
|---|---|
| `agents` | Агент и признак активности. |
| `agent_slots` | Емкость агента: PK `(agent_id, slot_no)`, FK на `agents`. |
| `assistance_requests` | Проекция клиентского сопровождения, scope/версии согласия, `OPEN`/`CLOSED`, очередь `next_attempt_at`, публичные milestones. Один открытый need/application. |
| `assignments` | FK на сопровождение и слот, собственная версия; `OFFERED`, `PENDING_ACTIVATION`, `ACTIVE`, `DECLINED`, `EXPIRED`, `ACTIVATION_REJECTED`, `CLOSED`. Только три первых занимают слот, `ACTIVE` требует grant. Частичные уникальные индексы запрещают двойное назначение и занятие слота. |
| `activation_jobs` | Одна задача на назначение, стабильный уникальный idempotency key, attempts/lease/backoff, error code и trace context. `blocked_at` сохраняет неразрешённую финальную активацию для сверки. |
| `assignment_audit` | Одна запись на `(assignment_id, assignment_version)`, актор `SYSTEM` или `AGENT`. |
| `outbox` | `AssignmentPublicStatePublished` в `agent.events`, уникальная версия assignment, W3C trace context в разрешённых headers. |
| `processed_events` | Inbox `client.assistance.events`: уникальные event/версия aggregate, проверка payload hash (migration 00002). |
| `idempotency_keys` | Защита HTTP-ответа агента с отпечатком запроса и сохранённым ответом. |
| `agent_coin_ledger` | История неизменяемых начислений прежней программы; новые записи запрещены миграцией `00007`; уникальная `(application_id, stage)`. FK на `assistance_requests`; actor/assignment/grant — сохранённые идентификаторы подтверждённого этапа. |

SQL view `agent_coin_milestones` разворачивает накопленные снимки фактов. Прежняя программа монет заморожена миграцией `00007`: `record_agent_coins` не начисляет награды, триггер `agent_coin_awards_frozen` запрещает новые строки ledger. `/agent/coins` доступен для чтения исторического баланса и журнала. Монеты не являются деньгами и не конвертируются в комиссии. Текущие рублёвые начисления, реестры и выплаты учитываются отдельно в `settlement_*`; основанием комиссии служит подтверждённая банковская проводка выдачи.

## Миграции и эксплуатация схем

Миграции применяются в своей БД командами `make auth-db-up client-db-up bank-db-up agent-db-up`. Для старых demo volumes client migration 00017 восстанавливает кредитные колонки, которые могли отсутствовать из-за исторического совпадения номеров миграций; 00014 сохраняет legacy MIME, 00018 разрешает документы до создания заявки. Не заменяйте эти миграции ручной правкой goose history. Комментарии таблиц добавлены во все четыре схемы; [проверка](../scripts/quality/check_table_comments.sql) проверяет их наличие. Down-миграции S3/запросов документов могут отказать, если откат потеряет уже сохранённые данные.

Client migration `00019_signature_offer.sql` добавляет `timeline_entries.offer_id` (FK на `offers`): новая оферта требует новой подписи клиента, исторические записи сохраняют NULL. Календарный согласованный график хранится в JSON `offers.credit_terms.payment_schedule`; отдельная SQL-миграция банка для его полей не требуется.


## Таблицы партнёрского канала

Агентский runtime использует
`partner_prospects`, `partner_cases`, `partner_documents`, `partner_invitations`,
`partner_commands` и группой `settlement_*` (получатель, членство, атрибуция,
проводки, начисления, реестры и выплаты). Client-db добавляет
`borrower_mandates`, `partner_applications`, `partner_collection_tasks`,
`partner_delivered_documents`, `partner_link_failures`, `document_analysis_jobs`
и `document_transmission_backfill`. Bank-db добавляет `partner_intakes`,
`bank_partner_*`, `bank_product_history`, `bank_bonus_reservations`,
`bank_money_transfers`, партнёрские inbox/outbox.

Оригиналы, разрешения на передачу, SHA и результаты анализа хранятся у владельцев
данных; приватные ответы клиента не становятся доступными агенту вместе со статусом
готовности папки. Подробные инварианты — в миграциях agent `00007–00009`,
client `00020–00024`, bank `00014–00018`, а сценарии — в
[канале агента](agent-origination/README.md) и
[расчётах](agent-origination/SETTLEMENT_HANDOFF.md).

## Согласование условий, полномочия и вход по ссылке

| Владелец | Таблицы | Инварианты |
|---|---|---|
| bank_db | `bank_counteroffer_reviews`, `bank_counteroffer_revisions` | Одно согласование на заявку, возрастающие неизменяемые редакции и происхождение оценки |
| bank_db | `bank_counteroffer_commands`, `bank_counteroffer_inbox` | Авторизованное решение, его результат и дедупликация; итоговая оферта уникальна по согласованию/редакции |
| client_db | `client_counteroffer_reviews`, `client_counteroffer_inbox`, `client_counteroffer_commands` | Независимые версии маршрута/состояния, живая проверка grant, решение и исходящее событие в одной транзакции |
| agent_db | `counteroffer_reviews`, `counteroffer_inbox`, `counteroffer_receipts`, `counteroffer_availability` | Только безопасные условия, квитанции и доступность сотрудника; блокировка маршрута очищает финансовую проекцию |
| client_db | `agent_representations` | PDF-доказательство, SHA-256, срок и разрешённые действия; составной FK на `borrower_mandates(org_id,user_id)` |
| client_db | `client_session_links` | Только 32-байтовый хеш секрета, одна строка на заявку, срок до 24 часов, FK на представительство, сопровождение и grant |
| agent_db | `settlement_payout_documents` | Снимок и номер документа неизменяемы, готовые PDF-байты и SHA-256 сохраняются; статус генерации отделён от выплаты |

Client migrations `00025–00030` сохраняют evidence платежей/ответов и обновляют профиль анализа документов; `00031–00033` добавляют согласование, представительство и ссылки. Agent `00010–00011` добавляют проекцию согласования и документы выплат. Bank `00019–00021` добавляют согласование, неизменяемость оферт и автора `AGENT` в аудите. Auth остаётся на `00003`: сведения защищённой ссылки принадлежат клиентскому сервису.

Отчёты `document_analysis_jobs` содержат версию профиля, источник, lease, попытки, поля и проверки. Изменение/отзыв источника блокирует публикацию и чтение старого отчёта. Оригиналы клиентских документов лежат в S3; PDF-доказательство полномочия и PDF-заявки на выплату хранятся у владельцев в PostgreSQL. Архивирование одних БД не заменяет согласованный backup объектов.

[Миграции client](../services/client-service/migrations/README.md) · [bank](../services/bank-service/migrations/README.md) · [agent](../services/agent-service/migrations/README.md) · [auth](../services/auth/migrations/README.md).
