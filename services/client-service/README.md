# client-service

## Путь клиента и состояния

![Вертикальный путь клиента: основной сценарий и альтернативные исходы](../../docs/diagrams/client-flow.svg)

[Исходник и сборка схемы](../../docs/diagrams/README.md). Статусы ниже — **публичная проекция** банка в `client_db`; действие клиента может сначала стать `*_PENDING`, пока банк не подтвердит его через `bank.events`.

| Ситуация | Действие и событие | Что видит клиент после ответа банка |
|---|---|---|
| Черновик `DRAFT` | Заполнить форму, приложить документы, `/submit` → `ApplicationSubmitted`. | `SUBMITTED`, затем `UNDER_REVIEW`; неполная форма даёт 422 и оставляет `DRAFT`. Ненужный черновик удаляется через `DELETE`. |
| Банку не хватает данных | Получить `NEEDS_INFO`, ответить через `/info` → `InfoProvided`. | Повторное рассмотрение; возможны оферта, запрос данных или отказ. |
| Банк предложил условия | `OFFER_AVAILABLE`: `/offer/accept` → `OfferAccepted`. | Сначала `ACCEPT_PENDING`, после подтверждения `FORMALIZING`. |
| Оформление | `/sign` → `ContractSigned`. | Сначала `SIGN_PENDING`, после банковского worker — `DISBURSED` (симуляция). |
| Отказ от оферты / отзыв заявки | `/offer/decline` → `OfferDeclined` или `/cancel` → `ApplicationCancelled`. | `DECLINE_PENDING` / `CANCEL_PENDING`, затем `CLOSED`. |
| Истекла оферта | Срок проверяет банковский worker. | `CLOSED` после банковского события. |
| Банк отказал | Банк публикует `REJECTED`. | `REJECTED` с публичной причиной. |

Техническая последовательность в двух частях: [заявка → оферта](../../docs/diagrams/client-journey.svg) и [принятие → демо-выдача](../../docs/diagrams/fulfillment.svg). Исходники — рядом с SVG в `docs/diagrams/`.

Клиент обновляет карточку через GET: ответ на команду и окончательное банковское состояние появляются в разное время. Подробные события и поля — в [protobuf-контракте](../../proto/events/events.proto), HTTP-маршруты — в [Client API](../../api/client.yaml).

Для продукта `SME_CASHFLOW_V2` клиент дополнительно заполняет пожелания к условиям, видит публичную оценку денежного потока и до трёх расчётных вариантов. Вариант имеет статус `CALCULATED` и не является офертой: условия подтверждает аналитик банка, затем действует тот же путь принятия, подписи и демо-выдачи. [Контракт Assessment API](../../api/assessment.yaml) · [описание оценки v2](../../docs/ASSESSMENT_V2.md).

### Данные для показа

Основной сценарий жюри проходит по продукту `SME_CASHFLOW_V2` («Демо: денежный поток», 100 тыс.–5 млн ₽, 6–36 мес.): учётка `client@smart-credit.test`, ИНН `7707083893`, заявка **5 000 000 ₽ / 12 месяцев**, цель «Товар и текущие расходы» (`WORKING_CAPITAL`). В блоке «Если всю сумму дать не получится» укажите минимальную сумму **1 000 000 ₽** (`minimum_useful_amount_kopecks`): без неё банк не уменьшает сумму и показывает «Подходящих условий не нашлось» (`NO_AFFORDABLE_OPTION`). Кабинет показывает обязательные поля и план документов по выбранному продукту. После оценки клиент видит до трёх расчётных вариантов; для появления оферты назначенный аналитик подтверждает один из них в `/bank`. [Сквозная проверка сценария v2](../../scripts/assessment_docker_smoke.py).

Другие исходы: `ip@smart-credit.test` (ИП на патенте, ИНН `990000000115`) — банк запрашивает только патент (`NEEDS_INFO`), для показа подойдёт любой файл допустимого формата; `closing@smart-credit.test` (ликвидируемое ООО, ИНН `1111111117`) — автоматический `REJECTED`. ИНН профиля нельзя изменить после первого сохранения (`409 PROFILE_IDENTITY_IMMUTABLE`), поэтому у каждой персоны своя учётка.

Для отдельной проверки базового продукта `WORKING` (условия тоже подтверждает аналитик) используйте профиль ООО «Северная пекарня» из локальной персоны `bureau-mocks`: ИНН `7707083893`, ОКВЭД `10.71`, дата регистрации `2019-04-15`, выручка за 12 месяцев **8 400 000 ₽**, прибыль **960 000 ₽**, обязательства **1 200 000 ₽**. В заявке: **3 000 000 ₽** на **18 месяцев**, цель `WORKING_CAPITAL`. Тип обязательного документа — `BANK_STATEMENT`; для демонстрации формата подойдёт [синтетический TXT](../../docs/demo-bank-statement.txt). При изменении данных банковские правила могут привести к другому исходу. Для положительного исхода дождитесь `MANUAL_REVIEW` и подтвердите актуальные условия в `/bank` от имени аналитика.

## Данные и границы хранения

![Ключевые таблицы client_db и реальные связи](../../docs/diagrams/client-db.svg)

[Исходник PlantUML](../../docs/diagrams/client-db.puml) · [Миграции](migrations/README.md).

`client-service` владеет отдельной `client_db` в PostgreSQL. `companies` и `products` хранят профиль и копию банковского каталога; `applications` и `application_documents` — заявку и метаданные файлов; `info_requests`, `offers`, `timeline_entries` — публичную историю и ответы банка. Поля `applications.assessment_input` и `applications.public_assessment` относятся к оценке v2. `outbox`, `processed_events`, `idempotency_keys` отвечают за доставку и защиту от повтора. Оригинальные байты файлов лежат в Docker volume `client_documents`, а не в таблицах. Структура, версии и миграции — в [README схемы](migrations/README.md).

HTTP-сервис кабинета клиента с техническими ручками и чтением профиля компании:

- `GET /healthz` — `204 No Content`, если процесс отвечает; БД не проверяется.
- `GET /readyz` — `204 No Content` при успешном ping `client_db`, иначе `503 Service Unavailable`. Время проверки ограничено `CLIENT_READINESS_TIMEOUT`.
- `GET /client/company` — возвращает профиль компании текущей организации из `org_id` проверенного JWT. При отсутствии профиля возвращает `404` в формате `application/problem+json`.
- `PUT /client/company` — создаёт или обновляет профиль. Для создания ETag не нужен; для обновления используется `If-Match: "<version>"`.
- `GET /client/products` — возвращает клиентскую копию каталога банка; параметр `purpose` поднимает совпадающие продукты в начало, не скрывая остальные. `purpose_tags` остаются явными ограничениями продукта, проверяемыми перед отправкой.
- `GET /client/products/{product_id}` — возвращает условия и обязательные документы выбранного продукта.
- `POST /client/applications` — создаёт черновик заявки со снимками выбранного продукта и профиля компании; требует `Idempotency-Key`.
- `GET /client/applications` — возвращает список заявок организации с фильтром по статусу и cursor-пагинацией.
- `GET /client/applications/{application_id}` — возвращает карточку заявки, форму, документы, активный запрос банка или оферту и вычисленные действия.
- `GET /client/applications/{application_id}/timeline` — возвращает публичную историю заявки своей организации от старой записи к новой; для чужой или несуществующей заявки отвечает `404`.
- `PATCH /client/applications/{application_id}` — автосохраняет форму черновика по `If-Match`.
- `POST /client/applications/{application_id}/documents` — принимает демо-файл до 5 MiB и сохраняет его метаданные с `Idempotency-Key`.
- `GET /internal/client/applications/{application_id}/documents/{document_id}/content` — возвращает исходные байты документа с Content-Type его формата. Требует JWT роли `ANALYST` или `ADMIN`; проверяет связь документа с заявкой, `submitted_at` и статус, отличный от `DRAFT`. Несовпадающая заявка, черновик, отсутствующий документ или файл дают `404 DOCUMENT_NOT_FOUND`. Внутренний `storage_key` не возвращается.
- `POST /client/applications/{application_id}/submit` — проверяет заполненность черновика, переводит его в `SUBMITTED` и сохраняет событие `ApplicationSubmitted` в outbox. Без `can_submit=true` в JWT возвращает `403 SUBMIT_NOT_ALLOWED`.
- `POST /client/applications/{application_id}/info` — проверяет актуальный запрос банка, сохраняет уточнённый снимок заявки и отправляет `InfoProvided` через outbox.
- `POST /client/applications/{application_id}/offer/accept` — подтверждает выбранную актуальную оферту, переводит действие в `ACCEPT_PENDING` и отправляет `OfferAccepted` через outbox; после подтверждения банка заявка переходит к оформлению.
- `POST /client/applications/{application_id}/offer/decline` — отказывается от выбранной актуальной оферты, переводит действие в `DECLINE_PENDING` и отправляет `OfferDeclined` через outbox; окончательное закрытие заявки выполняется после подтверждения банка.
- `POST /client/applications/{application_id}/sign` — проверяет подтверждённую банком оферту и состояние `FORMALIZING`, переводит действие в `SIGN_PENDING` и отправляет `ContractSigned` через outbox.
- `DELETE /client/applications/{application_id}` — удаляет только собственный `DRAFT`; требует `If-Match: "<version>"`. Успех: `204` без тела; чужая/удалённая заявка: `404 APPLICATION_NOT_FOUND`; иной статус: `409 APPLICATION_STATE_CONFLICT`; устаревшая версия: `409 APPLICATION_VERSION_CONFLICT`. Сервер выдаёт `DELETE_DRAFT` в `allowed_actions`. Метаданные документов и история удаляются в транзакции, файлы — фоновым worker с очередью `deleted_drafts` и повтором при ошибке. Повтор создания с прежним ключом удалённого черновика возвращает `404`, а не создаёт новый черновик.
- `POST /client/applications/{application_id}/cancel` — отзывает отправленную заявку до подписи, устанавливает `CANCEL_PENDING` и отправляет `ApplicationCancelled` через outbox. Требует `Idempotency-Key`; необязательная причина содержит до 500 символов. Черновики, завершённые заявки, подписанные договоры и заявки с pending-действием возвращают `409`. Окончательное закрытие подтверждает банк.

Технические ручки доступны без JWT и возвращают пустое тело. Бизнес-ручки
`/client/*` требуют Bearer JWT с ролью `CLIENT`; профиль всегда выбирается по `org_id` из
токена. При недоступной БД
сервис продолжает работать, readiness восстанавливается после её подключения.
Kafka используется для outbox relay в `client.events` и проекции входящих
`bank.events`; недоступность брокера не останавливает HTTP-сервис и не входит в
проверку readiness. Непубликованные события остаются в outbox и будут повторены
после восстановления брокера.
Демо-файлы сохраняются в локальный Docker volume `client_documents`.

### Проверка разрешения агента

`POST /internal/client/assistances/{assistance_id}/check-access` вызывается напрямую
из `agent-service`. В `Authorization` передаётся Bearer JWT сервиса, в
`X-Agent-Authorization` — Bearer JWT пользователя с ролью `AGENT`.
Ручка читает актуальный grant из PostgreSQL и возвращает `200` с
`Cache-Control: no-store` только для назначенного агента и точного scope.
Чужое, закрытое или отозванное разрешение даёт `404`.

Примените миграции `client-service` и передайте в его окружение
`CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH` (путь к публичному RSA-ключу в PEM)
и `CLIENT_AGENT_SERVICE_JWT_KEY_ID` (ожидаемый `kid`). Используйте отдельную от
`auth-service` пару ключей. `CLIENT_AGENT_SERVICE_JWT_ISSUER` по умолчанию
равен `agent-service`, `CLIENT_AGENT_SERVICE_JWT_MAX_TTL` — `2m`.
Без настроенного сервисного ключа ручка возвращает `503` при предъявлении
обоих Bearer-токенов.

`POST /internal/client/assistances/{assistance_id}/activate-grant` принимает
сервисный JWT и `Idempotency-Key`. Активация записывает grant и событие в одной
транзакции. Отмена сопровождения или удаление черновика отзывает grant.
[Контракт внутреннего API](../../api/client-assistance-internal.yaml).

На брокере должны существовать топики `client.assistance.events` и `agent.events`.
Сервис публикует из `assistance_outbox` в первый и читает статусы назначений из
второго с группой `${CLIENT_KAFKA_CONSUMER_GROUP}-assignments`. Тест
`TestAssistanceKafkaIntegration` запускается с `CLIENT_TEST_DATABASE_URL` и
`CLIENT_TEST_KAFKA_BROKERS`, которые указывают на отдельные PostgreSQL и Kafka.

В `FORMALIZING` карточка возвращает последнюю оферту в поле `offer`, включая
её ID и условия, даже если банк больше не передаёт `active_offer`. Это позволяет
вызвать `/sign` после обновления страницы без локального кеша браузера.

Загрузка принимает PDF, PNG, JPG/JPEG, DOC/DOCX, XLS/XLSX, CSV и TXT: проверяет
расширение и признаки формата в содержимом (сигнатуру PDF и маркер конца файла,
заголовок изображения, тип OLE-документа, структуру ZIP-контейнера Office).
TXT/CSV должны быть непустым текстом UTF-8 без управляющих символов, кроме
перевода строки и табуляции. CSV проверяется как таблица минимум из двух колонок
с одинаковым числом полей; разделитель — запятая, точка с запятой или табуляция.
Неподдерживаемый или нераспознанный формат возвращает `422 INVALID_DOCUMENT`
с пояснением. Это базовая проверка формата, а не полный разбор или проверка
подлинности выписки/бизнес-плана. Оригинальные байты сохраняются без изменений
в volume; размер, SHA-256 и остальные метаданные — в `application_documents`.

Загрузка сохраняет непустой файл до 5 MiB и метаданные; извлечение значений
из PDF/Excel/изображения в этом контракте отсутствует. Суммы и реквизиты клиент
заполняет в форме вручную. Пустой файл отклоняется с `422 INVALID_DOCUMENT`.
Submit с незаполненной формой или без обязательных документов возвращает
`422 INVALID_APPLICATION`: `detail` перечисляет недостающие данные. Заявка
остаётся в `DRAFT`, событие в банк не создаётся. Неполный ответ на запрос банка
даёт `422 INVALID_INFO_RESPONSE` с пояснением и сохраняет `NEEDS_INFO`.
При ответе без `document_ids` отправляется весь сохранённый набор документов.

## Запуск в Docker

Из корня репозитория добавьте переменные `AUTH_*` и `CLIENT_*` из `.env.example`
в локальный `.env`, затем выполните:

```sh
make client-up
```

Команда создаёт постоянный ключ auth, запускает Postgres и auth, применяет
миграции `auth_db`/`client_db`, собирает и запускает `client-service` с Kafka.
Используется общий Dockerfile
`deploy/docker/go-service.Dockerfile` с `SERVICE_PATH=services/client-service`.
Внутри контейнера сервис слушает `:8080` и подключается к `postgres:5432`;
на компьютере доступен по адресу `http://localhost:8083`.
Docker healthcheck вызывает `/readyz`. Клиент проверяет JWT через JWKS по
`http://auth:8080/.well-known/jwks.json`; issuer/audience берутся из `AUTH_*`,
таймаут и кеш — из `CLIENT_JWKS_TIMEOUT` и `CLIENT_JWKS_CACHE_TTL`.
В `.env` локальный `CLIENT_JWKS_URL` указывает на порт `8082`; Compose заменяет
его адресом Docker-сервиса. Токены с ролями ANALYST/ADMIN дают `403`.

```sh
make client-logs
make client-down
```

`client-down` удаляет только контейнер клиента. Auth, Postgres и данные сохраняются.
Проверить ручки через уже запущенный gateway можно по адресам
`http://localhost:8000/internal/client/healthz` и
`http://localhost:8000/internal/client/readyz` (при стандартном `GATEWAY_PORT`).
Gateway направляет `/api/client/*` в `client-service:8080`, `/api/auth/*` —
в `auth:8080`. Для Go-процессов на компьютере используйте прямые порты.
Внутреннее скачивание доступно напрямую на порту `8083` и через gateway на
порту `8000` с полным путём `/internal/client/applications/.../documents/.../content`.
Для этого пути gateway сохраняет префикс; технические `/internal/client/healthz`
и `/internal/client/readyz` продолжают перенаправляться на `/healthz` и `/readyz`.
Ответ скачивания содержит `Content-Disposition: attachment`, `Cache-Control: no-store`
и `X-Content-Type-Options: nosniff`. Чтение ограничено volume документов;
небезопасный ключ и символьная ссылка вместо файла не обслуживаются.

## Проверка

Из корня репозитория:

```sh
go test ./services/client-service/...
```

Полный прогон всех тестов, включая SQL и файловое хранилище, с race detector:

```sh
CLIENT_TEST_DATABASE_URL='postgres://user:password@127.0.0.1:5432/test_db?sslmode=disable' \
  make client-test
```

Используйте отдельную тестовую БД. Каждый тест создаёт собственную временную
схему, применяет миграции и удаляет схему после проверки. `make client-test`
требует непустую `CLIENT_TEST_DATABASE_URL` и при недоступной БД завершится
ошибкой. Обычный `go test` без переменной пропускает SQL-тесты.
Проверяются снимки черновиков,
protobuf-события, идемпотентность, tenant isolation и повторные
публичные снимки банка, принятие оферты, права доступа к скачиванию документов
и чтение исходных файлов.

CI `.github/workflows/client.yml` выполняет `make client-test` при push и PR
с изменениями client-service или его зависимостей, а также по ручному запуску.
Для каждого задания поднимается отдельная PostgreSQL 16.15 и задаётся
`CLIENT_TEST_DATABASE_URL`. Все существующие тесты client-service запускаются
с `-race -count=1 -timeout=5m`, затем выполняются lint и проверка Compose.

### Цели финансирования

`WORKING_CAPITAL` — «Товар и текущие расходы»; `EQUIPMENT` — «Оборудование и транспорт»; `EXPANSION` — «Помещение и открытие новой точки»; `OTHER` — «Несколько целей или другая цель» (подписи кабинета). Старые коды и числовые значения protobuf сохранены. `OTHER` не означает обход ограничений: продукт должен явно содержать этот тег.

`PATCH` принимает `purpose_description` (до 1000 Unicode-символов); отсутствие поля сохраняет текст, пустая строка очищает. Черновик может быть неполным, но отправка с `OTHER` требует непустого пояснения. Пояснение возвращается в `form.purpose_description`, а также в верхнем `purpose_description`, доступном даже до заполнения суммы/срока. В ответе на запрос банка используется `fields.purpose_description`. Банк получает текст в protobuf `ApplicationForm` и возвращает в `BankCase.application.purpose_description`.

Перед выпуском применяются client-миграции `00004`, `00005` и bank-миграция `00008`. Сначала обновляются backend/consumers, затем UI с новым enum. Демо-сид публикует версию 2 универсального продукта с явной поддержкой `OTHER`, не меняя снимки старых заявок.

### Запросы транша и погашения

Маршруты `POST /client/loans/{loan_id}/tranche-requests` и `POST /client/loans/{loan_id}/repayments`
сохраняют `PENDING` и команду в outbox одной транзакцией. Для публикации
`TrancheRequested` и `RepaymentRequested` задайте `CLIENT_LOAN_EVENTS_ENABLED=true`
в окружении процесса client-service после развёртывания consumer банка.
По умолчанию команды по кредитам остаются в outbox до включения публикации.

## Согласование агентского контрпредложения: этап 4

Миграция 27 добавляет безопасный банковский снимок/историю, независимые версии
маршрута и доступности, inbox с event_id/hash и постоянные квитанции команд.
`partner.counteroffer.bank` и `partner.counteroffer.agent` подключены к существующему
partner worker. Изменение снимка/квитанции, inbox и исходящий маршрут коммитятся
вместе; решение и `partner.counteroffer.decisions` outbox также атомарны.

В runtime подключены GET `/internal/client/partner-cases/{case_id}/counteroffer-review/access`
и POST `.../decisions`. Нужен отдельный JWT agent-service → client-service со scope
`counteroffer-review`; штатные JWT `linked-case-access`, пользовательские JWT и
другой audience не подходят. Используются существующие RSA-ключи
`CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH` / `CLIENT_AGENT_SERVICE_JWT_KEY_ID`.
Клиентский signer на существующих `CLIENT_PARTNER_JWT_PRIVATE_KEY_PATH` /
`CLIENT_PARTNER_JWT_KEY_ID` выдаёт JWT client-service → agent-service со scope
`counteroffer-availability`. Internal ingress остаётся закрытым извне.

Команда не вызывает agent-service. Под application/link/assistance/grant locks
проверяются сохранённая атрибуция, живой scope, назначение, grant/version и
access_revision. Отзыв конфликтует с SHARE-lock assistance/grant; переназначение —
с application/link lock. Commit команды определяет порядок относительно отзыва.
При противоположном административном порядке блокировок PostgreSQL может прервать
одну транзакцию как deadlock: безопасен повтор с прежним Idempotency-Key.
Квитанция проверяет доступ заново; тот же key после продвижения банковской версии
восстанавливает прежний decision_id и актуальный сохранённый результат.

На старте и каждые 30 секунд выполняется живой HTTP GET agent availability до
клиентской транзакции. Под блокировками повторно читается grant. Недоступность
проверки блокирует маршрут; последующий банковский снимок не восстанавливает
кеш доступности после неудачи. Доступность старше 60 секунд не разрешает маршрут;
новый checked_at при той же availability.version обновляет свежесть, а не назначение.
При BLOCKED нет review/финансов. Закрытие сопровождения и переназначение сразу
публикуют блокировку в своей транзакции. Прямое изменение grant в БД обнаруживается
живой проверкой команды/чтения и периодической сверкой маршрута.

TERMS_NEGOTIATION очищает промежуточную оферту, старые поля формы, план,
assessment, обеспечение и документы из карточки; остаётся обычная отмена заявки.
AGENT COUNTER защищён по сохранённой атрибуции даже до нового банковского события:
новое принятие/отклонение и подпись AVAILABLE counter запрещены. Банк-подтверждённые
принятые legacy пути в FORMALIZING и прямые COUNTER сохраняют прежний путь.
Итоговая OFFER хранит source_counteroffer и принимается/подписывается самим клиентом.

Флаг COUNTEROFFER_REVIEW_ENABLED не включён. Автоматического/массового backfill нет.
Прежде чем отдельно разворачивать клиентскую защиту, нужно согласовать судьбу
активных legacy AGENT COUNTER и дренировать ACCEPT_PENDING/SIGN_PENDING. Перенос
по BackfillOne требует внешнего fence и сверки клиента/банка; этап 4 не доказывает
готовность production-переноса. Сквозной запуск зависит от этапа 3 и frontend.
