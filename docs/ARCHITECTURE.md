# Архитектура

Документ описывает топологию из `deploy/docker-compose.yml`, `deploy/compose.agent-demo.yml`, `deploy/compose.observability.yml`, `deploy/server/compose.final.yml`, nginx и кода сервисов. Контракты: [OpenAPI](../api/README.md), gRPC и события в `proto/*/*.proto`. Локальная база Compose и `make demo-up` различаются: demo-overlay добавляет agent-service и включает обмен событиями кредитов. Схемы БД — в [DATA_MODEL.md](DATA_MODEL.md), проверки — в [TEST_SCENARIOS.md](TEST_SCENARIOS.md).

## Компоненты

![Контейнеры, четыре БД, Kafka и S3](diagrams/architecture.svg)

[Прямые HTTP/gRPC-вызовы](diagrams/integrations.svg) отделены от событий и от [телеметрии](diagrams/observability.svg). Все host-порты в таблице относятся к локальному стенду; внутри Compose auth/client/bank слушают `8080`, agent — `8084`.

| Компонент | Порт на хосте | Ответственность |
|---|---|---|
| `web` | 3000 | Единая точка входа: статика React и прокси `/api/auth`, `/api/.well-known`, `/api/client`, `/api/backoffice`, `/api/agent` внутри compose-сети. Остальные `/api/*` → 404. |
| `client-gateway` | 8000 | Только клиентские API, четыре auth-маршрута и JWKS; остальные пути 404. |
| `backoffice-gateway` | 8001 | Только банковские API, четыре auth-маршрута и JWKS; остальные пути 404. |
| `agent-gateway` | 8002 | Только `/api/agent/*`, четыре auth-маршрута и JWKS. В базе Compose upstream — агент на хосте; в demo-overlay — `agent-service:8084`. |
| `swagger-ui` | 8081 | Swagger UI по `api/auth.yaml`, `client.yaml`, `bank.yaml`, `agent.yaml`, `assessment.yaml`. |
| `auth` | 8082 | Логин, обмен защищённой клиентской ссылки, refresh-cookie, `me`, выпуск RS256 JWT, `/.well-known/jwks.json`. Роли `CLIENT`, `AGENT`, `ANALYST`, `ADMIN`. БД `auth_db`. |
| `client-service` | 8083 | Профиль компании, каталог (проекция), черновики, документы, отправка и действия клиента, Help клиента, проекция публичной оценки. Потребности, согласия/grants, рекомендации, пакеты и запросы документов агента; проекция кредитов. Оригиналы — приватный S3 bucket, `client_documents` — legacy volume миграции. БД `client_db`. |
| `agent-service` | не опубликован в demo-overlay; 8084 при запуске на хосте | Очередь сопровождений, слоты, активация/retry; портфель агентства, исходные досье и приглашения; рублёвый ledger, реестры и демо-выплаты. БД `agent_db`. Исторические монеты заморожены. Доступ к клиентским данным — через client-service. |
| `bank-service` | 8080 | Конвейер дела (validation → enrichment → scoring → assessment), очередь и решения аналитика, повторная оценка, оферты, истечение, подпись, демо-выдача, аудит, публикация каталога; обеспечение, разовые кредиты/линии, транши, ежедневные проценты, график и погашения. БД `bank_db`. |
| `bureau-mocks` | 50053 | gRPC-моки внешних источников по `seed/personas.yaml`: профиль компании, кредитная история, синтетические источники оценки. |
| `scoring` | 50051 | Python gRPC `ScoringService/Score`: детерминированная скоркарта `monotone-scorecard-v1` (`ml/scoring/models/scorecard-v1.json`). В v2 её результат хранится как `baseline_v1`. |
| `assistant` | Unix-сокеты, без host-порта | Python gRPC: `AssistantService` (резюме дела, текст решения) и `AssistantHelpService/Help`, `/Guide`. Help поддерживает историю чата и проверяемую генерацию; Guide рассчитывает покрытие покупки и рекомендует готовые варианты. `ParseDocument` извлекает реквизиты, `ReadDocumentPage` читает сканы. В Compose банк и клиент подключены к разным Unix-сокетам; assistant находится только в inference-сети. Вызывает Ollama; timeout/unavailable допускают аварийный шаблон. В полной генерации очередь и невалидный текст дают явную ошибку Help. |
| `postgres` | 5432 | PostgreSQL 16.15, четыре БД с отдельными ролями (`deploy/postgres/init-dbs.sh`). |
| `kafka` | 9092 (внутри 19092) | Apache Kafka 3.9.2 KRaft, четырнадцать топиков: `client.events`, `bank.events`, `client.assistance.events`, `agent.events` и десять `partner.*` по одной партиции (`make infra-up`). |
| `minio` / `document-storage-init` | не опубликован | Приватные оригиналы S3; init создаёт bucket. Метаданные, SHA-256 и очередь очистки — в client_db. |
| OpenTelemetry Collector / Prometheus / Loki / Jaeger / Grafana / Alertmanager | 9090 / 16686 / 3001 / 9093 для UI, loopback | Дополнительный observability-overlay; метрики, трассы, логи, dashboards и алерты. [Конфигурация](../deploy/observability/README.md). |
| Ollama | 11434 | Локально запускается на хосте и не входит в compose; на публичном сервере — контейнер из `deploy/server/compose.server.yml`. Модель по умолчанию `OLLAMA_MODEL=qwen2.5:7b`. |

Swagger UI открывается на `http://localhost:8081` (`make docs-up`). Спецификации раздаёт его nginx, запросы Try it out проходят через соответствующий Gateway. `/internal/*` и backend health/readiness через публичные входы недоступны.

## Ключевые свойства

* **Изоляция данных.** Каждый сервис владеет своей БД. Межбазовых внешних ключей нет (`org_id`, `client_user_id`, `assignee_id` — просто UUID). Ни один бизнес-сервис не читает чужую БД. Проекции заявок, кредитов и назначений передаются через Kafka; авторитетный grant и агентский workflow проверяются синхронно в client-service.
* **Outbox и идемпотентность.** Бизнес-изменение и событие пишутся в одной транзакции в таблицу `outbox`; relay публикует сохранённый protobuf `Event` без изменений, соблюдая порядок `aggregate_version`. Получатель вставляет `event_id` в `processed_events` в той же транзакции, что и изменение, и подтверждает offset Kafka после commit. Повторы HTTP-команд защищены `idempotency_keys` (заголовок `Idempotency-Key`), конкурентные изменения — `If-Match` с версией.
* **Защита документа.** Аналитик получает содержимое файла из приватного S3 через bank-service: bank вызывает `GET /internal/client/applications/{id}/documents/{doc}/content` у client-service с токеном сотрудника (маршрут доступен только ролям staff) и сверяет SHA-256 с метаданными дела.
* **Устаревшие события клиента.** Если команда клиента уже неприменима к делу (например, отзыв после отказа), bank-service помечает событие обработанным, пишет в `audit_log` действие `CLIENT_EVENT_SKIPPED` и не блокирует consumer (`repository/receive`, `Skip`).
* **Черновики и каталог.** Черновик (`DRAFT`, ещё не отправлявшийся) клиент удаляет `DELETE /client/applications/{id}` с `If-Match`; application-события в `client.events` нет; при действующем сопровождении закрытие и отзыв grant публикуются через `assistance_outbox`, файлы удаляет worker `documentcleanup` по реестру `document_objects` и tombstone `deleted_drafts`. Старый volume не является runtime fallback для S3. `GET /client/products?purpose=` возвращает весь каталог, продукты с подходящей целью — первыми; `purpose_tags` продукта остаются жёстким ограничением при отправке. Цель `OTHER` требует непустого `purpose_description`.
* **JWT.** auth подписывает access-токены, client-service, bank-service и agent-service проверяют подпись по JWKS (`CLIENT_JWKS_URL`, `BANK_JWKS_URL`, `AGENT_JWKS_URL`) с кешем. AGENT не имеет `org_id` и не может отправлять заявки. Сервисный JWT агента подписывается отдельным ключом, а не ключом auth.
* **Без автоматической оферты.** Конвейер v2 заканчивается в `MANUAL_REVIEW`, `NEEDS_INFO` или `REJECTED` (`services/bank-service/internal/repository/assessment/repository.go`, `RunOnce`). Положительный исход всегда подтверждает аналитик: решение `APPROVE`/`COUNTER` принимается только с условиями, совпадающими с актуальным кандидатом сохранённой оценки (`CheckCurrentOffer`); иначе 422. Прежний код автооферты в `repository/decision` не вызывается: worker решения делегирует в `assessmentrepository.RunOnce`.
* **LLM не принимает решений.** Модель только формулирует текст резюме, пояснения и Help из фактов, переданных backend. Help использует режимы проверяемой генерации `help-compose-v1` и совместимого планирования по каталогу; backend ограничивает факты, варианты и действия, проверяет ответ. Timeout/unavailable допускают аварийный шаблон; при полной генерации `QUEUE_FULL` и `INVALID_MODEL_OUTPUT` возвращают явные ошибки, а не успешный текст. История чата не расширяет доступные факты. Статус дела, сумма, ставка и исход модель не меняет. При недоступности модели допустим аварийный шаблон с причиной; качество и source проверяются отдельно.
* **Синтетические источники.** Все внешние сведения помечены `is_mock=true`; список моков — в `THIRD_PARTY_NOTICES.md`, раздел «Смоделированные интеграции».

## Статусы дела в bank-service

Допустимые значения — ограничения в миграциях bank-service, включая `00019_counteroffer_review.sql`; переходы — предикаты `WHERE status = ...` в `services/bank-service/internal/repository/*`. `SUBMITTED` есть в ограничении и как значение по умолчанию, но код создаёт дело сразу в `VALIDATION` (или `MANUAL_REVIEW`).

```mermaid
stateDiagram-v2
    [*] --> VALIDATION: ApplicationSubmitted
    [*] --> MANUAL_REVIEW: неизвестный продукт или политика, конфликт метаданных документа

    VALIDATION --> ENRICHMENT: данные полны
    VALIDATION --> NEEDS_INFO: не хватает полей или документов
    VALIDATION --> MANUAL_REVIEW: некорректный снимок

    ENRICHMENT --> SCORING: ответы bureau-mocks или BUREAU_UNAVAILABLE
    SCORING --> DECISION: baseline v1 или код ошибки

    DECISION --> MANUAL_REVIEW: оценка готова к подтверждению или NO_AFFORDABLE_OPTION
    DECISION --> NEEDS_INFO: не хватает требований или финансовых данных
    DECISION --> REJECTED: стоп-фактор допуска

    NEEDS_INFO --> VALIDATION: InfoProvided
    NEEDS_INFO --> NEEDS_INFO: InfoProvided v2, требования не закрыты
    NEEDS_INFO --> MANUAL_REVIEW: InfoProvided v2 требует проверки

    MANUAL_REVIEW --> MANUAL_REVIEW: take, назначение аналитика
    MANUAL_REVIEW --> OFFER: решение APPROVE
    MANUAL_REVIEW --> COUNTER_OFFER: COUNTER по прямой заявке
    MANUAL_REVIEW --> AGENT_NEGOTIATION: COUNTER по агентской заявке
    AGENT_NEGOTIATION --> AGENT_NEGOTIATION: возврат или новая редакция
    AGENT_NEGOTIATION --> OFFER: согласование агентом
    MANUAL_REVIEW --> NEEDS_INFO: решение REQUEST_INFO
    MANUAL_REVIEW --> REJECTED: решение REJECT
    MANUAL_REVIEW --> VALIDATION: recheck
    NEEDS_INFO --> VALIDATION: recheck

    OFFER --> OFFER_ACCEPTED: OfferAccepted
    COUNTER_OFFER --> OFFER_ACCEPTED: OfferAccepted
    OFFER --> CANCELLED: OfferDeclined
    COUNTER_OFFER --> CANCELLED: OfferDeclined
    OFFER --> EXPIRED: истёк expires_at
    COUNTER_OFFER --> EXPIRED: истёк expires_at

    OFFER_ACCEPTED --> SIGNING: ContractSigned
    SIGNING --> DISBURSED: демо-worker и проверка обеспечения

    VALIDATION --> CANCELLED: ApplicationCancelled
    MANUAL_REVIEW --> CANCELLED: ApplicationCancelled
    OFFER_ACCEPTED --> CANCELLED: ApplicationCancelled

    DISBURSED --> [*]
    REJECTED --> [*]
    CANCELLED --> [*]
    EXPIRED --> [*]
```

Отзыв (`ApplicationCancelled`) принимается из любого статуса от `SUBMITTED` до `OFFER_ACCEPTED` включительно (`cancellableStatus` в `repository/receive/repository.go`); на схеме показаны три представителя. После `SIGNING` отзыв невозможен. Истечение оферты выполняет `offerexpiry` worker; ответ клиента после `expires_at` также переводит дело в `EXPIRED`. Решение `REQUEST_INFO` снимает назначение (`assignee_id = NULL`), поэтому после ответа клиента дело может взять любой аналитик. Recheck (`POST /backoffice/applications/{id}/recheck`) доступен назначенному аналитику, увеличивает `assessment_generation`, закрывает открытый запрос данных и повторяет конвейер с `VALIDATION`.

### Отображение для клиента

bank-service публикует клиенту только `ApplicationPublicStatePublished` с `ClientStatus` (`proto/events/events.proto`); client-service хранит его в `applications.status`. Скоринг, данные бюро и комментарии аналитика клиенту не передаются.

| Статус в bank_db | `ClientStatus` / `applications.status` | Событие публикует |
|---|---|---|
| — | `DRAFT` | только client-service |
| `SUBMITTED`, `VALIDATION` | `SUBMITTED` | client-service при отправке; банк ещё не публиковал состояние |
| `ENRICHMENT`, `SCORING`, `DECISION`, `MANUAL_REVIEW` | `UNDER_REVIEW` | validation (`UnderReview`), assessment и take (`ManualReview`/`UnderReview`), recheck |
| `NEEDS_INFO` | `NEEDS_INFO` | validation, assessment, решение `REQUEST_INFO` |
| `AGENT_NEGOTIATION` | `TERMS_NEGOTIATION` | безопасный снимок банка и маршрут клиентского сервиса |
| `OFFER`, `COUNTER_OFFER` | `OFFER_AVAILABLE` | решение аналитика `APPROVE`/`COUNTER` |
| `OFFER_ACCEPTED`, `SIGNING` | `FORMALIZING` | ответ на оферту, подпись |
| `DISBURSED` | `DISBURSED` | disbursement worker |
| `REJECTED` | `REJECTED` | assessment или решение `REJECT` |
| `CANCELLED`, `EXPIRED` | `CLOSED` | отзыв, отказ от оферты, истечение |

Пока команда клиента не подтверждена банком, client-service не меняет последний подтверждённый статус, а ставит `pending_action`: `INFO_SENT`, `ACCEPT_PENDING`, `DECLINE_PENDING`, `SIGN_PENDING`, `CANCEL_PENDING`.

## Основной сквозной сценарий

```mermaid
sequenceDiagram
    autonumber
    actor C as Клиент
    participant CS as client-service
    participant K as Kafka
    participant BS as bank-service
    participant BM as bureau-mocks
    participant SC as scoring
    actor A as Аналитик

    C->>CS: POST /client/applications/{id}/submit
    CS->>CS: tx: status=SUBMITTED + outbox ApplicationSubmitted
    CS-->>K: relay → client.events
    K-->>BS: ApplicationSubmitted
    BS->>BS: tx: processed_events + cases VALIDATION + audit
    BS->>BS: validation worker → ENRICHMENT, outbox UNDER_REVIEW
    BS->>BM: GetCompanyProfile, GetCreditHistory, GetAssessmentSources
    BS->>BS: enrichment_results, assessment_sources → SCORING
    BS->>SC: Score (baseline v1)
    BS->>BS: scoring_attempts, score_results → DECISION
    BS->>BS: pkg/assessment Evaluate → assessments, MANUAL_REVIEW
    BS-->>K: outbox ApplicationPublicStatePublished UNDER_REVIEW + публичная оценка
    K-->>CS: bank.events → applications.status, public_assessment

    A->>BS: POST /backoffice/applications/{id}/take
    A->>BS: GET .../assessment, POST .../decision APPROVE или COUNTER
    BS->>BS: CheckCurrentOffer: условия = кандидат оценки
    BS->>BS: tx: decisions + offers + OFFER/COUNTER_OFFER + outbox
    BS-->>K: OFFER_AVAILABLE
    K-->>CS: проекция оферты

    C->>CS: POST .../offer/accept
    CS-->>K: OfferAccepted
    K-->>BS: OFFER_ACCEPTED, outbox FORMALIZING
    C->>CS: POST .../sign
    CS-->>K: ContractSigned
    K-->>BS: SIGNING; открыть Loan в той же транзакции
    BS->>BS: disbursement worker → DISBURSED, audit DEMO_DISBURSED; loan servicing
    BS-->>K: DISBURSED
    K-->>CS: applications.status = DISBURSED
```

Каждый переход в bank-service выполняется одной транзакцией: обновление `cases` с проверкой статуса и версии, запись `audit_log` и, если меняется публичное состояние, строка `outbox`. Worker'ы захватывают дела через `FOR UPDATE SKIP LOCKED` и lease (`lease_until`), поэтому повторный запуск не дублирует переход.


## Сопровождение агента и границы доступа

[C4 L1: контекст агента](diagrams/agent-context.svg) и
[C4 L2: контейнеры](diagrams/agent-containers.svg) встроены в
[README agent-service](../services/agent-service/README.md#архитектура-c4).

![Сопровождение, партнёрское привлечение и расчёты](diagrams/agent-flow.svg)

`client-service` создаёт кредитную потребность (`credit_needs`) и сопровождение с версией согласия. События `AssistanceRequested`, `AssistanceRequestCancelled`, `AssistanceGrantActivated`, `AssistanceGrantRevoked` идут через отдельный `assistance_outbox` в `client.assistance.events`; protobuf-обёртка — `AssistanceEvent` в [assistance.proto](../proto/assistance/assistance.proto). Снимки содержат scope и подтверждённые этапы, не финансовое досье.

`agent-service` хранит inbox, durable queue и слоты. Dispatch резервирует свободный слот и создаёт `OFFERED`; принятие — `PENDING_ACTIVATION`, а не немедленный доступ. Activation worker обращается в client-service с идемпотентным ключом. Только сохранённый grant позволяет перейти в `ACTIVE`. Потерянный или задержанный HTTP-ответ не доказывает отказ: повтор выполняется с тем же ключом. После отказа агента или истечения предложения запрос остаётся в очереди для следующего назначения. Состояние назначений публикуется в `agent.events`, client-service хранит свою проекцию.

Для workspace agent-service предъявляет короткий сервисный RS256 JWT (`sub=agent-service`, `aud=client-service`) и передаёт исходный AGENT JWT. Client-service сверяет личность, scope, assignment и действующий grant на каждом обращении. Даже известный агенту ID не даёт доступа к отозванному сопровождению: 404; если доступ нельзя проверить — 503. Публичные gateway блокируют `/internal/*`. Клиентское финансовое workspace не копируется в agent_db. Исходное партнёрское
досье и его файлы — отдельные ресурсы agent-service.

Рекомендации, пакеты изменений, временные документы и запросы документов агента принадлежат client-service. Агент готовит предложение; клиент подтверждает рекомендацию/применение пакета и самостоятельно отправляет заявку, принимает оферту и подписывает договор. Запрос агента не является банковским `info_request`. Перепривязка к новой заявке меняет scope и версии grant/назначения, сохраняя их идентификаторы, слот и историю. Подробности и статусы — [README агента](../services/agent-service/README.md).

## Кредит после подписи

![Открытие кредита, транши, проценты и погашения](diagrams/loan-servicing.svg)

`DISBURSED` завершает путь заявки, но не жизненный цикл кредита. Банк хранит авторитетный `Loan`, клиент — проекцию `client_loans`. `ContractSigned` открывает кредит в одной транзакции с банковским переходом; разовый режим `SINGLE` создаёт внутренний запрос полной выдачи, `NON_REVOLVING_LINE` обслуживает отдельные транши. Обязательное обеспечение должно быть проверено до выдачи. Для локального полного сценария demo-overlay включает `BANK_LOAN_EVENTS_ENABLED` и `CLIENT_LOAN_EVENTS_ENABLED`; в базовом Compose оба по умолчанию `false`.

Клиент отправляет `TrancheRequested`/`RepaymentRequested` в `client.events`; банк фиксирует результат, график, проводки и публикует полный `LoanPublicStatePublished` в `bank.events` через `loan_outbox`. У кредита свои версия и порядок команд. Клиент показывает pending отдельно, пока банк не подтвердил результат. Команды защищены `If-Match` и `Idempotency-Key`; повтор не создаёт новую проводку.

Фактический график — `DIFFERENTIATED`, проценты — `ACT_365_FIXED`, начисление по дням с округлением half-up и catch-up перед операцией. Assessment и обслуживание используют общее ядро `pkg/creditcalc.Project`; согласованный календарный график сохраняется в `credit_terms.payment_schedule`. `payment_kopecks` — максимальный платёж графика. Версия финансовой политики — `sme-cashflow-policy-v3`. Pending-транш резервирует лимит; погашение уменьшает долг, но не возвращает использованный лимит невозобновляемой линии. Неизменяемые проводки и deferred SQL constraints связывают остатки с историей. Это демонстрационный учёт без реальных переводов. [API и ограничения обслуживания](../services/bank-service/README.md).

## Документы и S3

Runtime client-service сохраняет оригиналы в приватный MinIO/S3 bucket; в `application_documents` — метаданные, в `document_objects` — реестр хранения и надёжная очередь удаления. Ни клиент, ни агент, ни банк не получают публичный S3 URL или ключ доступа. Файлы выдаются авторизованными HTTP-маршрутами; банк сверяет SHA-256 со снимком дела. Предпросмотр PDF читает этот же защищённый оригинал.

`assistance_prepared_documents` хранит файлы до применения пакета (срок по умолчанию 24 часа), `assistance_document_requests` — запросы агента и решения по версиям ответов клиента. До появления заявки `application_id` может быть NULL; связь идёт через сопровождение. Применение и передача в банк отмечаются отдельно. Legacy volume `client_documents` нужен только явной проверяемой миграции, описанной в [README client-service](../services/client-service/README.md). Для поддерживаемых выписок реализован анализ: формальные проверки и извлечённые значения сохраняются отдельно; они не подменяют автоматически финансовую анкету и не являются подтверждением подлинности документа.

## Телеметрия и проверка под нагрузкой

![Сбор и просмотр телеметрии](diagrams/observability.svg)

Go `pkg/telemetry` и Python `ml/telemetry/smart_credit_telemetry` связывают HTTP, gRPC, PostgreSQL, Kafka и фоновые workers. `traceparent`/`tracestate` переживают outbox; Collector принимает OTLP/gRPC, опрашивает readiness и Kafka. Метрики экспортируются в Prometheus, трассы — Jaeger, логи — Loki; Grafana соединяет источники. Alertmanager получает срабатывания Prometheus. Панели показывают latency/ошибки, состояние зависимостей, очередь/outbox, runtime и результаты нагрузки; наличие панели не является результатом теста.

Стек включается `make demo-up WITH_OBSERVABILITY=1`. Агент инструментирован, но локальный `compose.agent-demo.yml` пока не добавляет ему OTLP environment и отдельную readiness-проверку Collector; финальный overlay это делает. Инструкция и воспроизводимый вариант — [observability README](../deploy/observability/README.md).

Нагрузочные сценарии покрывают HTTP, gRPC, Kafka и кредитный путь; есть smoke и recovery-проверки. Профили, k6 thresholds, выбор отдельного стенда и файлы отчётов — [Q1 README](../scripts/quality/README.md). Старые make-цели с upstream `gateway:8080` требуют описанного там обхода через текущий web/gateway. Этот аудит не запускал нагрузку и не заявляет измеренную пропускную способность.


## Партнёрское привлечение и расчёты

Агентский канал состоит из двух входов. Входящий запрос клиента использует
очередь, слоты и activation worker. Привлечённая агентством компания проходит
портфель `partner_prospects`, дело `partner_cases`, досье и замороженное
приглашение заёмщику. Активное членство MEMBER/MANAGER ограничивает агентство,
назначенного исполнителя и менеджера. Client-service проверяет CLIENT,
организацию, ИНН и мандат; подтверждение фиксирует атрибуцию/тариф и запускает
событийное связывание с заявкой, assistance и grant. Такое назначение обходит
legacy dispatch. Агент подаёт связанную заявку при документально проверенном полномочии; принятие итоговой оферты и подпись остаются действиями клиента.

Исходные PDF партнёрского досье хранятся как `partner_documents.content` в agent_db.
Позициями банковского сбора и приватными ответами заёмщика владеет client-service;
для агента нужны grant и разрешение на конкретную позицию. Приватный
`CLIENT_TO_BANK` файл агенту не выдаётся. Внутренние вызовы client → agent
используют scoped JWT `partner-invitations`, agent → client — `linked-case-access`
с TTL 60 секунд и отдельными сервисными ключами.

Тариф v2 (1%/1,1% и условный бонус нового клиента) фиксируется при подтверждении,
а рублёвые начисления возникают по банковским проводкам фактической выдачи.
Отмена выдачи создаёт обратные начисления. MANAGER работает с кошельком,
реестрами и спорами своего агентства, ADMIN закрывает периоды и запускает
демо-выплаты. Неизвестный результат сверяется до новой попытки. Исторический
`agent_coin_ledger` доступен для чтения, новые монеты запрещены миграцией `00007`.

Прямое `COUNTER_OFFER` подтверждается клиентом по `offer_id`. Заявка с атрибуцией `AGENT` проходит `AGENT_NEGOTIATION`; агент согласует редакцию, после чего банк выпускает итоговую `OFFER`. Новая папка для согласования не создаётся.

Партнёрские топики: `partner.origination.agent`, `partner.origination.client`,
`partner.intake.bank`, `partner.intake.client`, `partner.settlements.bank`,
`partner.settlements.agent`. Очереди transport, inbox и outbox находятся в своих
сервисах; чужие БД не читаются. Контракты:
[agent-origination.yaml](../api/agent-origination.yaml),
[partner-settlements.yaml](../api/partner-settlements.yaml).
Сквозные переходы, права и правила кошелька — [AGENT_WORKFLOW.md](AGENT_WORKFLOW.md).

## Анализ документов и клиентский вход

Client-service арендует задачи анализа, читает приватный оригинал с проверкой SHA-256 и публикует отчёт после повторной проверки актуальности. Apache Tika извлекает текст и таблицы; PDF разбирается по страницам, изображения читаются `qwen2.5vl:3b`, резервный OCR выполняет Tesseract. Текстовые фрагменты обрабатываются `qwen2.5:7b` через клиентский Unix-сокет. Поля, цитаты и проверки не переписывают финансовый вход автоматически. [Настройка](../services/client-service/README.md#асинхронный-анализ-документов).

Agent-service подаёт заявку только при документально проверенном полномочии из client-service. Auth обменивает хранимую клиентом защищённую ссылку на обычную сессию точного представителя; подпись остаётся его отдельным действием. [Границы и ограничение публичного gateway](agent-origination/CLIENT_ACCESS.md).

Контрпредложение с атрибуцией `AGENT` проходит отдельный маршрут согласования. Доступ проверяется живым grant и назначением, решение фиксируется в client-service и применяется банком; результатом становится единственная итоговая оферта. [Версии и события](agent-origination/COUNTEROFFER_REVIEW.md).

Полная карта таблиц, включая новые согласования, полномочия, защищённые ссылки и PDF-заявки на выплату, находится в [модели данных](DATA_MODEL.md#согласование-условий-полномочия-и-вход-по-ссылке). Направления расширения инфраструктуры — в [корневом README](../README.md#дальнейшее-масштабирование-проекта).
