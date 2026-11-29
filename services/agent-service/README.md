# agent-service

Сервис агентского канала: распределяет клиентские обращения, ведёт портфель
агентства, досье и приглашения заёмщика, рассчитывает партнёрское вознаграждение
и рублёвый кошелёк. Владеет `agent_db`; клиентские grants и банковское решение
остаются в client-service и bank-service.
Контракты: [Agent API](../../api/agent.yaml), [workflow](../../api/assistance-workflow.yaml),
[внутренний Client API](../../api/client-assistance-internal.yaml),
[события сопровождения](../../proto/assistance/assistance.proto),
[привлечение](../../api/agent-origination.yaml),
[расчёты](../../api/partner-settlements.yaml).

## Архитектура C4

### L1 — контекст агентской подсистемы

Схема показывает границу агентской подсистемы; auth и клиентская подсистема —
соседние части Smart Credit. Клиент даёт согласие и подтверждает изменения,
агент готовит материалы. Банковское решение остаётся в банковском контуре.

![C4 L1: агент, клиент и соседние подсистемы Smart Credit](../../docs/diagrams/agent-context.svg)

[Исходник PlantUML](../../docs/diagrams/agent-context.puml).

### L2 — контейнеры и интеграции

`agent-gateway` направляет запросы в `agent-service`. HTTP API, consumers и
фоновые workers работают в одном Go-процессе. Сервис владеет только `agent_db`;
партнёрские досье и их исходные файлы хранит сам, а актуальный grant и
клиентские финансовые материалы проверяются и читаются через
`client-service`. Сервисный JWT подписывается отдельным ключом; для доступа
агента и workspace дополнительно передаётся его исходный AGENT JWT.

![C4 L2: agent-gateway, agent-service, agent_db и интеграции](../../docs/diagrams/agent-containers.svg)

[Исходник PlantUML](../../docs/diagrams/agent-containers.puml) ·
[Общая архитектура проекта](../../docs/ARCHITECTURE.md).

## Путь сопровождения

![Два входа: сопровождение клиента, привлечение агентством и расчёты](../../docs/diagrams/agent-flow.svg)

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
Клиентский финансовый профиль, материалы workspace и предложения хранятся
в клиентском сервисе. Исходные файлы партнёрского досье — отдельный ресурс agent_db.
Ответы кабинета имеют `Cache-Control: no-store`.

## Данные и фоновые процессы

![Таблицы agent_db: сопровождение, портфель, приглашения и RUB](../../docs/diagrams/agent-db.svg)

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
| `agent_coin_ledger` | Исторические монеты; новые начисления запрещены миграцией `00007`. |
| `settlement_partners`, `settlement_members`, `active_partner_members` | Агентства, членство MEMBER/MANAGER и проверка активного участия. |
| `partner_prospects`, `partner_cases` | Портфель компаний, автор привлечения, текущий исполнитель, связь с заявкой. |
| `partner_documents`, `partner_invitations`, `partner_commands` | Исходные файлы, замороженные приглашения и идемпотентные команды. |
| `settlement_attributions`, `settlement_qualifications`, `settlement_financed_companies` | Зафиксированный тариф и коммерческая квалификация. |
| `settlement_postings`, `settlement_entries`, `settlement_statements`, `settlement_payouts` | Банковские проводки, комиссия, реестры и попытки выплат. |
| `partner_event_*`, `partner_stream_*`, `settlement_events`, `settlement_commands` | Устойчивый транспорт и защита повторов партнёрского контура. |

В одном процессе работают consumer, dispatch, expiration, activation и outbox
workers, а также partnerstream worker и relay партнёрских расчётов. `OFFERED`, `PENDING_ACTIVATION`, `ACTIVE` удерживают место. `DECLINED`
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

Запуск Go-процесса требует PostgreSQL, Kafka с темами сопровождения и партнёрского канала, миграций,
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

У агента есть два входа: клиентский запрос помощи проходит очередь и слоты,
а привлечённая им компания — портфель `/agent/prospects` и дело
`/agent/partner-cases`. `GET /agent/partner` показывает активное членство;
`/agent/partner/members` и `/agent/partner-products` дают сотрудников и каталог.
MEMBER ведёт назначенное дело и может взять свободное; MANAGER также назначает
сотрудника и управляет делами своего агентства. Чужое агентство недоступно.

Исполнитель собирает версионное досье, загружает PDF (до 5 MiB), выпускает
приглашение. Client-service проверяет организацию и полномочие заёмщика,
показывает замороженную версию и принимает `CONFIRM`, `REQUEST_CHANGES` или
`DECLINE`. Подтверждение фиксирует автора привлечения и тариф, затем через
`partner.origination.agent/client` связывает заявку, assistance и grant.
Партнёрское назначение не проходит повторно legacy dispatch и не занимает его слот.
Смена исполнителя/закрытие связанного дела проверяется через внутренний
`/internal/client/partner-cases/{case_id}/access` с версией доступа.

Банк видит intake и открывает сбор позиций. `/agent/partner-cases/{case_id}/collection`
показывает разрешённые агенту позиции и общий статус приватных; ответ агента
разрешён только при действующем grant и явном доступе к позиции. Заёмщик может
передавать приватный файл напрямую, сохраняя его вне доступа агента.
Формальную подачу выполняет клиент либо назначенный агент по документально проверенному полномочию. Итоговую банковскую оферту принимает и подписывает клиент.
Банковский `COUNTER_OFFER` существует; отдельный сценарий пересогласования
контроффера через партнёрское досье в текущем агентском API отсутствует.

`/agent/wallet/cases/{case_id}` показывает комиссию автору привлечения
либо MANAGER своего агентства.
Кошелёк `/agent/wallet`, проводки, реестры и выплаты доступны MANAGER;
`/backoffice/partner-settlements/*` — ADMIN. Тариф v2 фиксируется при подтверждении:
1% от фактически проведённой выдачи, 1,1% при пяти профинансированных компаниях
за предыдущий месяц; бонус 2 000 ₽ требует банковской квалификации нового клиента
и суммарной выдачи от 100 000 ₽. Отмена проводки корректирует начисления.
Реестр периода проходит проверку, согласование/спор и демо-выплату; неизвестный
результат сначала сверяется, новая попытка возможна после подтверждённого отказа.
Это синтетический расчёт без реального банковского перевода.

`/agent/coins` сохраняет только исторический журнал: программа новых монет
заморожена. Рублёвые проводки и монеты не складываются.

Помимо service JWT сопровождения применяются scoped JWT партнёрского канала:
client → agent имеет scope `partner-invitations`, agent → client —
`linked-case-access`, TTL 60 секунд. Для первого настраиваются
`AGENT_PARTNER_CLIENT_PUBLIC_KEY_PATH` и `AGENT_PARTNER_CLIENT_KEY_ID`;
второй использует сервисную пару агента. Подробности:
[сквозной контракт](../../docs/AGENT_WORKFLOW.md),
[агентский канал](../../docs/agent-origination/README.md),
[расчёты](../../docs/agent-origination/SETTLEMENT_HANDOFF.md).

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

## Согласование агентского контрпредложения

Подключены операции `GET /agent/partner-cases/{case_id}/counteroffer-review` и `POST .../decisions`. Чтение возвращает безопасную редакцию и ETag `review.version`; решение требует UUID `Idempotency-Key` и `If-Match`. Первичный результат может быть `PENDING`: финансовое решение применяет банк асинхронно.

Доступен только назначенный активный сотрудник агентства. Менеджер сначала назначает дело себе. Agent-service блокирует членство, активность и дело, затем проверяет живой доступ через client-service. Отсутствующая настройка ключей, неверный ответ или сетевой сбой возвращают `503 COUNTEROFFER_ACCESS_UNAVAILABLE`. Повтор потерянного ответа использует прежний ключ; отзыв доступа после фиксации команды не отменяет уже принятую команду.

Сервисные JWT используют `AGENT_SERVICE_JWT_PRIVATE_KEY_PATH` / `AGENT_SERVICE_JWT_KEY_ID` и `AGENT_PARTNER_CLIENT_PUBLIC_KEY_PATH` / `AGENT_PARTNER_CLIENT_KEY_ID`. Вызов agent → client имеет audience `client-service`, scope `counteroffer-review`; обратная проверка доступности — audience `agent-service`, scope `counteroffer-availability`. Internal API наружу не публикуется.

Проекция приходит из `partner.counteroffer.client`. При `BLOCKED`/`PENDING` финансовые условия очищаются. Банк получает авторизованные решения из отдельного `partner.counteroffer.decisions`: агент не публикует туда напрямую. Снимки доступности сотрудника публикуются в `partner.counteroffer.agent` из транзакционной outbox; сверка выполняется при старте и каждые 30 секунд.

Нужна миграция `00010`. Банковский `COUNTEROFFER_REVIEW_ENABLED` по умолчанию `true`; отключение флага не переносит старые предложения и не отменяет серверную защиту промежуточных AGENT COUNTER. [Полный процесс, ошибки и перенос](../../docs/agent-origination/COUNTEROFFER_REVIEW.md).

## Заявка агента и документы на выплату

Назначенный агент заполняет и подаёт связанную заявку через клиентский сервис при документально проверенном полномочии. Право не возникает из старого согласия на сопровождение. Окончательные условия принимает и подписывает директор. На этапе оформления агент получает ссылку клиенту на документы с ограниченным сроком; [порядок входа](../../docs/agent-origination/CLIENT_ACCESS.md).

Миграция `00011` добавляет `settlement_payout_documents`: неизменяемый снимок, номер `PR-<payout_id>`, PDF и SHA-256. Новая выплата и документ создаются в одной транзакции; исторические выплаты не дополняются автоматически. Менеджер читает `/agent/wallet/documents`, администратор — `/backoffice/partner-settlements/documents`; содержимое скачивается через `/{document_id}/content`. `FAILED` документа повторяет генерацию из исходного снимка, без новой команды выплаты. [Состояния и права](../../docs/agent-origination/PAYOUT_DOCUMENTS.md).

[Комплект четырёх PDF для заявки агента](../../demo/agent-test-data/README.md).

Проверки без внешних сервисов: `go test -short ./services/agent-service/...`. PostgreSQL-набор для согласования и документов: `go test -race -count=1 ./services/agent-service/internal/counteroffer ./services/agent-service/internal/settlement ./services/agent-service/migrations` с отдельной `AGENT_TEST_DATABASE_URL`. Эти тесты не подтверждают реальные денежные переводы.
