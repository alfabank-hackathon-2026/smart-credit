# agent-service

Сервис распределения и сопровождения клиентских обращений агентами. Принимает
`client.assistance.events`, хранит очередь и назначения в отдельной `agent_db`,
публикует `agent.events` и предоставляет кабинет только текущего агента.
Контракты: [Agent API](../../api/agent.yaml), [workflow](../../api/assistance-workflow.yaml),
[внутренний Client API](../../api/client-assistance-internal.yaml),
[события Protobuf](../../proto/assistance/assistance.proto).

## Архитектура C4

### L1 — контекст агентской подсистемы

Схема показывает границу агентской подсистемы; auth и клиентская подсистема —
соседние части Smart Credit. Клиент даёт согласие и подтверждает изменения,
агент готовит материалы. Банковское решение остаётся в банковском контуре.

![C4 L1: агент, клиент и соседние подсистемы Smart Credit](../../docs/diagrams/agent-context.svg)

[Исходник PlantUML](../../docs/diagrams/agent-context.puml).

### L2 — контейнеры и интеграции

`agent-gateway` направляет запросы в `agent-service`. HTTP API, consumer и
фоновые workers работают в одном Go-процессе. Сервис владеет только `agent_db`;
актуальный grant и финансовые материалы проверяются и читаются через
`client-service`. Сервисный JWT подписывается отдельным ключом; для доступа
агента и workspace дополнительно передаётся его исходный AGENT JWT.

![C4 L2: agent-gateway, agent-service, agent_db и интеграции](../../docs/diagrams/agent-containers.svg)

[Исходник PlantUML](../../docs/diagrams/agent-containers.puml) ·
[Общая архитектура проекта](../../docs/ARCHITECTURE.md).

## Путь сопровождения

![Согласие, назначение, активация и подтверждение клиентом](../../docs/diagrams/agent-flow.svg)

Клиент разрешает помощь по потребности либо существующему черновику. Событие
клиентского сервиса попадает в устойчивую очередь. Диспетчер выбирает активного
агента со свободным местом и создаёт `OFFERED`; место занято уже на этом этапе.
Принятие возвращает `202 PENDING_ACTIVATION`, сохраняет activation job и outbox
в одной транзакции. Только подтверждённый `client-service` grant переводит
назначение в `ACTIVE` и открывает рабочую карточку.

Агент предлагает продукты, изменения и документы. Клиент подтверждает выбор и
пакет, отправляет заявку или ответ банку. Отмена помощи, удаление черновика,
завершение потребности либо терминальный исход заявки закрывают назначение и
освобождают место. Подробные переходы, версии, документы и начисления — в
[сквозном контракте](../../docs/AGENT_WORKFLOW.md).

## HTTP API и доступ

| Метод и путь процесса | Поведение |
|---|---|
| `GET /healthz` | `204`: процесс отвечает. |
| `GET /readyz` | `204`: доступна БД и готов Kafka consumer; иначе `503`. |
| `GET /agent/assignments` | Только свои назначения; `cursor`, `limit` (1–100), `status`, `skip_revoked`. |
| `GET /agent/assignments/{id}` | Своя проекция и `ETag` по `assignment_version`; чужая — `404`. |
| `POST /agent/assignments/{id}/accept` | `202 PENDING_ACTIVATION`; нужны UUID `Idempotency-Key` и `If-Match`. |
| `POST /agent/assignments/{id}/decline` | `200 DECLINED`, место освобождается. |
| `GET /agent/assignments/{id}/workspace` | Рабочие данные только своего `ACTIVE` назначения. |
| `POST .../workspace/recommendations`, `.../packages` | Публикация предложений для подтверждения клиентом. |
| `POST .../workspace/documents` | Подготовка файла в multipart, до подтверждения вне документов заявки. |
| `POST .../workspace/document-requests`, `.../document-review` | Дозапрос клиенту и принятие/возврат загруженного файла. |
| `GET .../workspace/documents/{document_id}` | Просмотр или скачивание (`download=true`) доступного файла. |
| `GET /agent/coins` | Собственный баланс и журнал; `cursor`, `limit` (1–100). |

Снаружи agent-gateway добавляет префикс `/api`; по умолчанию его адрес
`http://localhost:8002`. В web и на финальном стенде используется общий вход
`/api/agent/`. Пути `/internal/client/*` наружу не публикуются.

Защищённые пути требуют RS256 access JWT auth: `role=AGENT`, ненулевой UUID
`sub`, явно `can_submit=false`, без `org_id`. Подпись проверяется через JWKS,
issuer/audience должны совпадать с auth. Другая валидная роль получает `403`,
ошибка проверки токена (в том числе недоступный JWKS без подходящего кеша) — `401`.

Перед выдачей `ACTIVE` проекции выполняется синхронный `check-access` в
`client-service`. Отзыв доступа даёт `404`, недоступная или некорректная проверка —
`503` без данных. `skip_revoked=true` пропускает только подтверждённые `404`,
но не скрывает сбои проверки. До активации возвращаются routing-поля; после
закрытия остаются идентификаторы, статусы, причины и минимальная история этапов.
Финансовый профиль, документы и предложения хранятся в клиентском сервисе.
Ответы кабинета имеют `Cache-Control: no-store`.

## Данные и фоновые процессы

![Таблицы agent_db: очередь, слоты, назначения и начисления](../../docs/diagrams/agent-db.svg)

Миграции находятся в [migrations](migrations). Межбазовых FK нет; UUID профиля
в `agents` совпадает с `auth.users.id` агента. Одного auth-пользователя недостаточно:
для распределения нужен профиль `agents.is_active=true`.

| Таблицы | Назначение |
|---|---|
| `agents`, `agent_slots` | Участие в распределении и места агента. |
| `assistance_requests` | Проекция клиентских snapshot, очередь, следующая попытка, milestones. |
| `assignments`, `assignment_audit` | Попытки назначения, версии, резерв места, аудит переходов. |
| `activation_jobs` | Устойчивая активация со стабильным ключом, lease, retry и блокировкой неоднозначного результата. |
| `processed_events` | Inbox: дедупликация event ID и версии агрегата, контроль хеша payload. |
| `outbox` | События назначения, lease и повтор публикации с тем же event ID. |
| `idempotency_keys` | Результаты accept/decline и проверка совпадения исходной команды. |
| `agent_coin_ledger` | Неизменяемые начисления условных монет по milestones. |

В одном процессе работают consumer, dispatch, expiration, activation и outbox
workers. `OFFERED`, `PENDING_ACTIVATION`, `ACTIVE` удерживают место. `DECLINED`
и `EXPIRED` допускают новую попытку с новым ID; последний отказавшийся агент
исключён на cooldown (по умолчанию `3m`), другим доступным агентам отдаётся
приоритет. Без свободных мест запрос откладывается на `5s`. Отклонённая активация
не распределяется повторно по той же устаревшей версии запроса.

Consumer подтверждает Kafka offset после commit БД. Ошибочный payload или
конфликт не пропускается: запись повторяется, readiness становится `503`.
Outbox доставляет события как минимум один раз и сохраняет порядок версий
одного назначения. Lease позволяют восстановиться после рестарта.

## Запуск

Демонстрационный сервер: [вход в Smart Credit](https://212.113.117.16/login).
После входа под агентской учёткой откроется кабинет агента. Единственная агентская учётка —
`agent@smart-credit.test`, пароль — `agent`. Для такого же пароля при локальном
запуске задайте `AUTH_DEV_AGENT_PASSWORD=agent` в `.env`.

Для полного локального демо из корня репозитория с `.env` по `.env.example`:

```sh
make demo-up
```

Для уже работающего локального клиентского контура:

```sh
make demo-agent-up
make gateway-up
```

`demo-agent-up` применяет agent-миграции, создаёт опциональную auth-учётку
`agent@smart-credit.test` и совпадающий профиль агента, запускает сервис через
[Compose overlay](../../deploy/compose.agent-demo.yml). Пара сервисных ключей и
случайный пароль (если `AUTH_DEV_AGENT_PASSWORD` не задан) сохраняются в
`.data/demo-agent-identity/`. Они используются повторно при следующем запуске.
Приватный ключ монтируется только агентскому сервису, публичный — клиентскому.
Это отдельная пара, не ключ подписи access JWT auth.

Запуск Go-процесса требует PostgreSQL, Kafka с обеими темами, миграций,
доступного auth/client-service и настроенной сервисной пары:

```sh
set -a
source .env
set +a
make agent-db-up
make agent-run
```

Процесс по умолчанию слушает `:8084`. `make agent-db-status` показывает миграции;
`make agent-db-down` откатывает одну миграцию и может удалять её данные.

## Конфигурация

Источник значений — [config.go](internal/config/config.go) и
[.env.example](../../.env.example). `AGENT_DATABASE_URL` обязателен.

| Настройки | Значения по умолчанию / назначение |
|---|---|
| `AGENT_HTTP_ADDR` | `:8084`; HTTP read/write `10s`, read-header `5s`, idle `60s`. |
| `AGENT_KAFKA_BROKERS`, `AGENT_KAFKA_CONSUMER_GROUP` | `127.0.0.1:9092`, `agent-service`. |
| `AGENT_JWKS_URL`, `AGENT_JWT_ISSUER`, `AGENT_JWT_AUDIENCE` | Локальный auth `:8082`, `smart-credit-auth`, `smart-credit`. |
| `AGENT_JWKS_TIMEOUT`, `AGENT_JWKS_CACHE_TTL` | `2s`, `5m`. |
| `AGENT_CLIENT_SERVICE_URL`, `AGENT_CLIENT_ACCESS_TIMEOUT`, `AGENT_ASSIGNMENT_READ_TIMEOUT` | `http://127.0.0.1:8083`, `2s`, `5s`. URL — origin без пути и credentials. |
| `AGENT_SERVICE_JWT_PRIVATE_KEY_PATH`, `AGENT_SERVICE_JWT_KEY_ID`, `AGENT_SERVICE_JWT_ISSUER` | Путь и `kid` задаются вместе; issuer `agent-service`. |
| `AGENT_CAPACITY`, `AGENT_OFFER_TTL`, `AGENT_REASSIGNMENT_COOLDOWN` | `5`, `5m`, `3m`. |
| `AGENT_DISPATCH_POLL_INTERVAL`, `AGENT_DISPATCH_OPERATION_TIMEOUT`, `AGENT_DISPATCH_RETRY_DELAY` | `1s`, `5s`, `5s`. |
| `AGENT_EXPIRATION_POLL_INTERVAL`, `AGENT_EXPIRATION_OPERATION_TIMEOUT` | `1s`, `5s`. |
| `AGENT_ACTIVATION_POLL_INTERVAL`, `AGENT_ACTIVATION_OPERATION_TIMEOUT`, `AGENT_ACTIVATION_LEASE_DURATION`, `AGENT_ACTIVATION_RETRY_DELAY` | `1s`, `10s`, `30s`, `2s`. |
| `AGENT_OUTBOX_POLL_INTERVAL`, `AGENT_OUTBOX_OPERATION_TIMEOUT`, `AGENT_OUTBOX_FINISH_TIMEOUT`, `AGENT_OUTBOX_LEASE_DURATION`, `AGENT_OUTBOX_RETRY_DELAY` | `500ms`, `15s`, `5s`, `30s`, `2s`. |
| `AGENT_READINESS_TIMEOUT`, `AGENT_SHUTDOWN_TIMEOUT` | `2s`, `10s`. |

На клиентском сервисе задаются совпадающие `CLIENT_AGENT_SERVICE_JWT_KEY_ID`,
`CLIENT_AGENT_SERVICE_JWT_ISSUER` и `CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH`;
`CLIENT_AGENT_SERVICE_JWT_MAX_TTL=2m`. Агент подписывает service JWT на `60s`
с `sub=agent-service`, `aud=client-service`. Без пары сервис запускается,
но активация и чтение активных дел не работают. Неверный ключ при настроенном
пути останавливает запуск. Таймаут access должен помещаться в общий read timeout,
тот — в HTTP write timeout; lease активации должен превышать её operation timeout
более чем на секунду. HTTP `408`, сетевые ошибки и ошибки чтения оборванного
ответа активации повторяются с тем же ключом; детали — в сквозном контракте.

## Партнёрское привлечение и рублёвый кошелёк

В свежем main добавлены runtime агентского привлечения, приватного сбора
документов и рублёвых расчётов с агентством. Это дополнение к назначениям и grants,
а не доступ агента ко всем данным организации. Контракты:
`agent-origination.yaml`, `partner-common.yaml`, `partner-settlements.yaml`;
миграции agent `00007–00009`, client `00020–00024`, bank `00014–00018`.
Сохраняются отдельные финансовые записи партнёрского кошелька и исторический
журнал монет. Актуальные роли, статусы досье, приватные файлы и приёмка:
[агентский канал](../../docs/agent-origination/README.md),
[расчёты с партнёром](../../docs/agent-origination/SETTLEMENT_HANDOFF.md),
[реестр API](../../api/README.md).

## Проверка

```sh
go test ./services/agent-service/internal/domain/... ./services/agent-service/internal/usecase/... ./services/agent-service/internal/http/... ./services/agent-service/internal/client/...
make agent-db-test
make agent-test
python3 scripts/profile_v2_docker_smoke.py --agent-workflow
python3 scripts/profile_v2_docker_smoke.py --agent-telemetry
```

Для двух `make`-проверок нужна отдельная `AGENT_TEST_DATABASE_URL`;
Kafka-интеграции дополнительно используют `AGENT_TEST_KAFKA_BROKERS`.
Docker smoke создаёт отдельный временный стек и проверяет реальное прохождение
до банка, отмену, недоступность карточки и ledger; telemetry smoke — также
HTTP/SQL/Kafka traces, метрики, логи и восстановление после отказов.
Критерии сквозной проверки сопровождения описаны в
[тестовых сценариях](../../docs/TEST_SCENARIOS.md#8-агент-согласие-доступ-и-документы).
