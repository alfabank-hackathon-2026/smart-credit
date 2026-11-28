# bank-service

## Путь сотрудника банка и состояния дела

![Вертикальный путь банка: проверки, решение аналитика и исходы](../../docs/diagrams/bank-flow.svg)

[Исходник и сборка схемы](../../docs/diagrams/README.md). Сотрудник входит как `ANALYST` в `/bank`, открывает список и карточку дел. После `ApplicationSubmitted` банк создаёт дело в `VALIDATION`; неизвестная версия продукта направляет его в `MANUAL_REVIEW`. Полное дело проходит `ENRICHMENT` → `SCORING` → `DECISION`; последний статус означает **ожидание банковских правил**, а не одобрение.

| Ветка | Банковские статусы и действие сотрудника | Публичный результат |
|---|---|---|
| Неполная заявка | `NEEDS_INFO`; ответ клиента `InfoProvided` возвращает дело в `VALIDATION`. | Запрос данных; затем новое рассмотрение. |
| Автоматическая оценка | Из `DECISION` возможны `NEEDS_INFO`, `MANUAL_REVIEW`, `REJECTED`. | Запрос данных, ручной разбор или отказ; автоматической оферты нет. |
| Ручной разбор | Назначенный аналитик берёт `MANUAL_REVIEW` через `/take`, затем `/decision`: `APPROVE`/`COUNTER`, `REQUEST_INFO`, `REJECT`. После `REQUEST_INFO` назначение снимается. | `OFFER`/`COUNTER_OFFER`, `NEEDS_INFO` или `REJECTED`. |
| Принятая оферта | `OFFER_ACCEPTED` → `SIGNING` после подписи и открытия Loan → `DISBURSED` после первой фактической демо-выдачи. | Разовая выдача после проверки обеспечения или открытая линия с отдельными траншами. |
| Отказ/отзыв/истечение | `OfferDeclined` или `ApplicationCancelled` → `CANCELLED`; worker срока → `EXPIRED`. | Клиент получает `CLOSED`. |

Версия дела (`ETag`/`If-Match`), `Idempotency-Key` и назначение аналитика обязательны для ручного решения; параметры описаны ниже. Оригинал уже отправленного документа банк получает защищённым HTTP GET от client-service, который читает приватный S3; все изменения бизнес-состояния между контурами идут через Kafka.

Для продукта `SME_CASHFLOW_V2` действует дополнительный путь: экспертная оценка денежного потока формирует варианты со статусом `CALCULATED`, затем назначенный аналитик подтверждает актуальный вариант; только после этого возникает оферта. В рабочем месте банка доступны допуск и источники, факторы оценки, пересчёт и сравнение поколений. [Контракт Assessment API](../../api/assessment.yaml) · [подробные правила v2](../../docs/ASSESSMENT_V2.md) · [описание оценки](../../docs/ASSESSMENT_V2.md).

## Данные и границы хранения

![Ключевые таблицы bank_db и реальные связи](../../docs/diagrams/bank-db.svg)

[Исходник PlantUML](../../docs/diagrams/bank-db.puml) · [Миграции](migrations/README.md).

`bank-service` владеет `bank_db`: `products`, `product_rules`, `catalog_publication` — каталог и правила; `cases`, `enrichment_results`, `scoring_attempts`, `score_results` — дела и проверки; `assessments`, `assessment_commands` — неизменяемые оценки v2 и команды; `decisions`, `info_requests`, `offers`, `audit_log` — решения и аудит; `application_securities`, `loans`, `loan_requests`, `loan_schedule`, `loan_transactions`, `loan_audit`, `loan_processed_events`, `loan_idempotency`, `loan_outbox` — обслуживание; `outbox`, `processed_events`, `idempotency_keys` — доставка и дедупликация. Банк хранит снимки клиентских данных, но не читает `client_db` напрямую. Таблицы, версии и миграции — в [README схемы](migrations/README.md).

## Доступ к Bank API

Все маршруты, кроме `/healthz` и `/readyz`, требуют Bearer access JWT от auth.
Банк проверяет подпись RS256 по публичному JWKS, `iss`, `aud`, срок действия и
роль `ANALYST` или `ADMIN`. Идентификатор сотрудника для назначения дела и аудита
берётся из `sub`. Адрес JWKS задаётся через `BANK_JWKS_URL`; в локальном запуске
по умолчанию используется `http://127.0.0.1:8082/.well-known/jwks.json`, в
Docker Compose — `http://auth:8080/.well-known/jwks.json`. `BANK_JWT_ISSUER` и
`BANK_JWT_AUDIENCE` должны совпадать с настройками auth. Ключи кешируются на
`BANK_JWKS_CACHE_TTL`, а неизвестный `kid` вызывает обновление JWKS.

После этапа `SCORING` дело в `DECISION` обрабатывает автоматический worker.
Он вызывает конвейер оценки `assessmentrepository.RunOnce` для зафиксированной
версии продукта и сохраняет оценку, аудит и публичное событие в одной
транзакции. Исход — `MANUAL_REVIEW`, `NEEDS_INFO` или `REJECTED`; оферту
создаёт только подтверждение аналитика. `DECISION` сам по себе не означает
одобрения. Проверка записи исхода на PostgreSQL: `make bank-decision-test`.

`bank-service` читает protobuf `Event` из `client.events` (ключ Kafka —
`aggregate_id`). Адреса брокеров задаёт `BANK_KAFKA_BROKERS` через запятую;
локальное значение по умолчанию — `127.0.0.1:9092`, в Docker Compose —
`kafka:19092`. Группа задаётся `BANK_KAFKA_CONSUMER_GROUP` (по умолчанию
`bank-service`). При временной недоступности Kafka процесс продолжает работать,
consumer переподключается.

Для нового `ApplicationSubmitted` в одной транзакции создаются `cases`, `audit_log` и
`processed_events`. Известная версия продукта даёт статус `VALIDATION` и
`next_run_at`; отсутствующая версия остаётся доступной аналитикам в
`MANUAL_REVIEW` с причиной `UNKNOWN_PRODUCT`. Повтор того же `event_id`
не создаёт второе дело. Offset подтверждается только после commit.

`InfoProvided` принимается только для дела в `NEEDS_INFO` с тем же открытым
`request_id` и более новой `aggregate_version`. Банк сохраняет полные обновлённые
снимки компании, формы и документов, закрывает запрос и снова ставит дело в
`VALIDATION`. Одновременно сбрасывается актуальность прежнего scoring. Изменение
дела, аудит и `processed_events` коммитятся вместе; повтор того же `event_id`
не меняет дело второй раз. Ответ с неверным `request_id`, устаревшей версией или
на дело в другом статусе пропускается: банк фиксирует его в `processed_events` и аудите как
`CLIENT_EVENT_SKIPPED`, подтверждает offset и пишет предупреждение в лог.

Worker `VALIDATION` проверяет сохранённую заявку по версии выбранного продукта:
наличие суммы и срока, цель, финансовые поля компании и метаданные обязательных
документов. Полная заявка переходит в `ENRICHMENT`. При нехватке данных создаётся
открытый `info_requests`, дело переходит в `NEEDS_INFO`, а в outbox записывается
`ApplicationPublicStatePublished` со списком нужных полей и документов. Переход,
аудит, запрос и событие записываются одной транзакцией. Outbox relay публикует
сохранённые protobuf-байты в `bank.events` с ключом `aggregate_id`, затем отмечает
`published_at`. События одной заявки выходят в порядке `aggregate_version`.
При недоступной Kafka relay повторяет отправку; после сбоя между публикацией и
отметкой в БД возможно повторное сообщение с тем же `event_id`.

## Решение аналитика

`POST /api/backoffice/applications/{application_id}/decision` принимает решение
только от аналитика, назначенного на дело в `MANUAL_REVIEW`. Перед запросом
возьмите дело через `/take` и получите актуальную версию из `GET` (заголовок
`ETag`). Передайте её в `If-Match` и новый UUID в `Idempotency-Key`.
`APPROVE` и `COUNTER` требуют `offer`; `REQUEST_INFO` требует `info_request`;
`REJECT` требует `public_reason`. Внутренний `comment` (1–2000 символов)
обязателен при любом исходе и клиенту не показывается. После `REQUEST_INFO`
назначение снимается, и вернувшееся дело может взять любой аналитик.
При повторе с тем же ключом и тем же телом сервер возвращает сохранённый ответ;
другое тело с тем же ключом даёт 409.

Для оферты банк проверяет активный продукт, его версию правил, сумму, срок,
цель, документы, возраст компании, отношение суммы к выручке, просрочку и
минимальную ставку для скоринговых категорий A/B; для цели `OTHER` нужно
непустое `purpose_description`. Срок оферты задаёт `product_rules.offer_ttl_hours`
(в демо-сиде 72 часа). Для оферты необходимы успешные
проверки компании и кредитной истории. Неполные данные или
неподходящие условия дают 422; аналитик может выбрать `REQUEST_INFO`.
Решение, оферта или запрос данных, аудит и публичное protobuf-событие
записываются в одной транзакции. Тест этой транзакции на работающей `bank_db`:
`make bank-decision-test`.

## История дела

`GET /api/backoffice/applications/{application_id}/audit` возвращает записи
`audit_log` от старой к новой. `limit` — от 1 до 100 (по умолчанию 20),
`next_cursor` передаётся в следующем запросе как `cursor`. При одинаковом
`occurred_at` порядок определяет `id`; курсор другого дела отклоняется.
Ответ содержит действие, актёра, причину и сохранённые статусы перехода,
если они есть в записи. Внутренние `details` и комментарии аналитика не
публикуются. Для проверки SQL-пагинации на `bank_db` выполните
`make bank-audit-test`.

## Резюме дела

`POST /api/backoffice/applications/{application_id}/summary` читает дело и
передаёт assistant продукт, цель, статус, grade, коды и проверенные описания
причин скоринга и известных правил банка. Описание причины берётся из
сохранённого результата конкретного дела. Неизвестный код остаётся без
расшифровки; персональные данные компании не передаются. Вызов
ограничен пятью секундами по умолчанию. Дедлайн задаётся через
`BANK_ASSISTANT_TIMEOUT` и должен быть меньше `BANK_HTTP_WRITE_TIMEOUT`;
для показа медленной локальной модели можно использовать `20s`. Если gRPC недоступен или вернул пустой ответ,
bank-service возвращает собственный текст с `source=template`; если шаблон
вернул сам assistant, источник также `template`. Резюме не меняет дело,
решение, аудит или outbox. Адрес gRPC задаётся через
`BANK_ASSISTANT_GRPC_ADDR`; без него ручка сразу использует шаблон.

## Клиентское объяснение решения

При ручном `APPROVE`, `COUNTER` или `REJECT` банк предварительно проверяет
дело и выбранную оферту, затем вызывает `ExplainDecision` до SQL-транзакции.
В assistant передаются исход решения, название исходного продукта заявки,
безопасная публичная причина и проверенные условия выбранной оферты;
внутренний комментарий не передаётся. После
вызова банк повторно проверяет состояние и оферту под блокировкой, сохраняет
клиентский текст вместе с решением и outbox-событием. Для оферты текст также
сохраняется в `offer.explanation`. Идемпотентность считается по исходному
запросу, поэтому повторный запрос возвращает прежний результат даже при
другом ответе модели.

Если ассистент не настроен, недоступен или вернул пустой/слишком длинный
текст, сохраняется исходная публичная причина аналитика; для `APPROVE` без
причины используется короткий шаблон. `REQUEST_INFO` использует исходное
сообщение запроса документов. Условия оферты показываются только после
проверки банком; ассистент их не выбирает. Для полного E2E используйте новое
ручное дело: seed-дело №4 уже содержит решение и не вызывает этот метод
при чтении.

## Outbox и локальная проверка

Для проверки SQL-порядка и повторного claim на работающей `bank_db` выполните
`make bank-outbox-test`. Для ручной проверки доставки отправьте неполную заявку
и найдите напечатанный `application_id` в `outbox`:

```sh
make bank-submitted-smoke MISSING_DATA=1
```

```sql
SELECT event_id, aggregate_version, attempts, published_at
FROM outbox
WHERE aggregate_id = '<application_id>'
ORDER BY aggregate_version;
```

У события со статусом `NEEDS_INFO` поле `published_at` должно заполниться после
подтверждения Kafka. `attempts` может быть больше единицы после сбоя или рестарта.

Для локальной проверки запустите Postgres, Kafka, миграции, seed продуктов и
новую сборку банка, затем выполните:

```sh
make bank-submitted-smoke
```

Команда напечатает `application_id` и `event_id`. Её заявка содержит все поля и
документ, поэтому worker переведёт дело дальше в `ENRICHMENT`. В Swagger Bank API
откройте `GET /api/backoffice/applications/{application_id}` с напечатанным UUID: фактический
статус может быть уже `SCORING` или `DECISION`, если запущены следующие worker'ы.
Для повтора события передайте те же идентификаторы:

```sh
make bank-submitted-smoke APPLICATION_ID=<application_id> EVENT_ID=<event_id>
```

Для проверки `NEEDS_INFO` отправьте отдельную неполную заявку:

```sh
make bank-submitted-smoke MISSING_DATA=1
```

Отправитель уберёт выручку и документы. В карточке дела должны появиться статус
`NEEDS_INFO` и активный запрос с `COMPANY_REVENUE_12M` и `BANK_STATEMENT`.

Скопируйте `info_request.id` из этой карточки и отправьте ответ:

```sh
make bank-info-smoke APPLICATION_ID=<application_id> REQUEST_ID=<info_request.id>
```

Отправитель передаёт полный снимок с выручкой и `BANK_STATEMENT`; для первого
ответа у события `aggregate_version=2`. Если версия событий клиента уже выше,
задайте `CLIENT_EVENT_VERSION=<следующая_версия>`. Повтор с тем же `EVENT_ID`
проверяет дедупликацию. После обработки `info_request` исчезнет из карточки,
выручка и тип документа появятся, а статус пройдёт через `VALIDATION` и может
быстро перейти в `ENRICHMENT` или следующую стадию.

Consumer обрабатывает `ApplicationSubmitted`, `InfoProvided`, `OfferAccepted`,
`OfferDeclined`, `ApplicationCancelled` и `ContractSigned`. Для ответа на оферту он проверяет статус дела, возрастающую версию
события клиента, текущий `offer_id` и срок оферты. Принятие переводит дело в
`OFFER_ACCEPTED`, отказ — в `CANCELLED`. Если ответ пришёл после срока, дело
переходит в `EXPIRED`, а клиент получает закрытое публичное состояние. Аудит и событие сохраняются
вместе с переходом. Повтор события игнорируется. Интеграционная проверка:
`make bank-offer-test` при запущенном PostgreSQL.

Worker раз в секунду закрывает просроченные доступные оферты без ожидания ответа
клиента. Он переводит оферту и дело в `EXPIRED`, пишет системный аудит и
публикует `CLOSED` через outbox в одной транзакции. Ответ клиента и worker
блокируют дело в одном порядке, поэтому побеждает один переход; повторный запуск
не создаёт второй аудит или событие. Проверка: `make bank-offer-expiry-test`.

`ApplicationCancelled` принимается до `SIGNING` при следующей версии события клиента.
Банк закрывает дело как `CANCELLED`, отменяет открытый запрос данных и доступную
оферту, снимает запланированную обработку и публикует `CLOSED`. Причина отзыва
остаётся в аудите. Повтор события не создаёт новый переход. Интеграционная
проверка: `make bank-cancel-test` при запущенном PostgreSQL.

`ContractSigned` принимается только из `OFFER_ACCEPTED` для принятой оферты и
следующей версии события клиента. Банк проверяет время подписи относительно
времени принятия и события, атомарно переводит оферту в `SIGNED`, дело в
`SIGNING`, пишет аудит и публикует `FORMALIZING`. В той же транзакции создаётся связанный Loan. Для разовой выдачи создаётся внутренний запрос полной суммы; после задержки worker выдаёт её только при проверенном обязательном обеспечении и переводит дело в `DISBURSED`. Для линии открывается лимит, а фактические выдачи проводятся отдельными траншами. Аудит и публичные снимки сохраняются вместе с изменением.
Сквозной путь доступен в Postman коллекции `Smart-Credit-Sign-Disburse`;
ей нужна оферта, которую в v2 создаёт только подтверждение аналитика.
Интеграционная проверка: `make bank-signing-test` при запущенном PostgreSQL.

Сообщение другого типа
или с нарушенным контрактом остаётся без подтверждения offset и повторяется с
задержкой; текущий последовательный consumer в это время не читает новые
сообщения. Ошибка видна в логах `bank-service`. Корректное, но устаревшее
событие клиента (например, отзыв после отказа банка или ответ на оферту,
которая уже не является текущей) не блокирует consumer: оно записывается в аудит как
`CLIENT_EVENT_SKIPPED` без изменения дела, offset подтверждается.

## Обслуживание кредита

Реализация [`bank-credit.yaml`](../../api/bank-credit.yaml) использует отдельный
агрегат Loan и миграции `00011_product_credit_capabilities.sql`,
`00012_loan_servicing.sql`, `00013_loan_table_comments.sql`.
Уже подписанные дела старого runtime обрабатывает восстановительный worker:
повторная подпись/открытие не создают второй кредит. Основные маршруты:

| Метод/путь после `/backoffice` | Назначение |
|---|---|
| `GET /loans`, `/loans/{loan_id}` | Портфель и текущие остатки, версия Loan и ближайший платёж. |
| `GET /loans/{loan_id}/schedule` | График с начисленным/погашенным основным долгом и процентами. |
| `GET /loans/{loan_id}/tranche-requests`, `/repayments`, `/transactions` | Запросы, результаты обработки, проводки. |
| `POST /loans/{loan_id}/tranche-requests/{request_id}/decision` | `APPROVE` или `REJECT` транша. |
| `POST /loans/{loan_id}/repayments/{request_id}/decision` | `CONFIRM` или `REJECT` демо-поступления. |
| `POST /applications/{application_id}/securities/{security_id}/review` | `VERIFIED` или `REJECTED` обеспечения. |

Банковские команды требуют роль `ANALYST`/`ADMIN`, `Idempotency-Key` и `If-Match`.
Для транша/платежа это версия Loan, для проверки обеспечения — версия дела.
Отказ требует непустую публичную причину до 500 символов. При верификации
поручительства нужен связанный `GUARANTEE_AGREEMENT`, залога —
`COLLATERAL_DOCUMENT`. Повтор с тем же ключом и содержимым возвращает сохранённый
ответ даже со старым ETag; изменённое тело даёт конфликт.

Поддержаны `SINGLE` и `NON_REVOLVING_LINE`. Обязательное обеспечение проверяется
до выдачи. Срок выборки линии входит в срок договора; ожидающие транши резервируют
лимит. После выдачи доступный лимит уменьшается навсегда: погашение его не
восстанавливает. Просрочка, истёкший срок выборки и нехватка проверенного
обеспечения блокируют выдачу. Фактический график — дифференцированный
(`DIFFERENTIATED`), начисление — `ACT_365_FIXED`: процент за день считается от
остатка основного долга и округляется до копейки half-up. Worker догоняет
пропущенные даты UTC после простоя; перед операцией сначала выполняется catch-up.

Обычный платёж не превышает наступившие обязательства. `EARLY_PARTIAL` меньше
полного долга; `EARLY_FULL` должен совпадать с долгом на дату подтверждения.
Погашение распределяется на просроченные проценты/основной долг, текущие
проценты/основной долг, а при досрочном — на ещё не выставленные проценты и
остаток principal. После транша/досрочного погашения пересчитываются будущие
строки без изменения уже наступивших обязательств. Результаты запроса:
`DISBURSED`, `POSTED` или `REJECTED`. Проверка предметного ограничения может
вернуть успешный HTTP-ответ с итогом `REJECTED`: смотрите статус запроса.

Расчёт операции выполняется на отдельной копии состояния: ошибка переполнения
или перестроения графика не оставляет частично изменённые остатки/проводки.
Loan, график, запросы, аудит, идемпотентность и outbox сохраняются транзакционно.
Снимок `LoanPublicStatePublished` отправляется в `bank.events` с ID и версией
Loan; клиент восстанавливает проекцию последним снимком. Входящие команды
`TrancheRequested`/`RepaymentRequested` читаются из `client.events` при
`BANK_LOAN_EVENTS_ENABLED=true`. Флаг требуется согласовать с
`CLIENT_LOAN_EVENTS_ENABLED=true`; `make demo-up` делает это автоматически.

Модульные проверки арифметики и атомарности:
`go test ./services/bank-service/internal/domain/loan/... ./services/bank-service/internal/usecase/loan/...`.
SQL/HTTP/Kafka-тесты в `internal/repository/loan` требуют отдельную тестовую
инфраструктуру и настроенные переменные; они не подтверждаются обычным прогоном
без неё. Реальных платёжных поручений и интеграции с АБС нет.

## Профиль v2 и уточнение данных

Профиль с версией v2 принимается также для legacy-продукта: адаптер сохраняет
финансовые периоды/основание, историю налоговых режимов и неизвестные финансовые
суммы без подстановки нулей. При этом правила закреплённой версии продукта
продолжают действовать: legacy обязательные поля и документы не исчезают из-за
нового формата профиля. Политика `sme-profile-v2` сначала использует источники,
потом формирует адресный запрос недостающих фактов/файлов. Помесячные вопросы
содержат пути показателей и периоды; сравниваются известные значения, а не
совпадение целиком сериализованных анкет. Противоречие уходит на ручную проверку.

Канал подачи и подтверждённый вклад агента приходят со снимком заявки.
Банк не назначает агента и не применяет неподтверждённые пакеты. Оригиналы
документов читает по защищённому внутреннему HTTP с JWT сотрудника, Content-Type,
размером и SHA-256; `storage_key` в бизнес-события не попадает.

## Чат и выбор расчётного варианта

GET/POST `/backoffice/applications/{application_id}/help` используют общий
`HelpPanel`: контекст содержит проверенные факты, источники, текущий экран,
документы и доступные действия. Устаревшая ревизия после RPC даёт 409.
Собственный текст модели проверяется Python и Go; при неверном тексте/очереди
возвращается ошибка, при недоступности/таймауте — обозначенный аварийный шаблон.
История чата не расширяет права и не подменяет данные дела.

`POST .../credit-guidance` рекомендует только актуальный расчётный вариант с
учётом приоритета клиента, непокрытой части потребности и общей суммы возврата.
Если уже запрошены данные, помощник ведёт к открытому запросу. Условия можно
перенести в форму, но публикация оферты требует назначенного аналитика и обычной
проверки `/decision`. Прежние `/summary` и `ExplainDecision` сохранены отдельно.
Help ограничен 70 секундами по умолчанию; `BANK_ASSISTANT_TIMEOUT` для legacy RPC
имеет кодовый default 5s, а поставляемый пример окружения задаёт 70s. Таймаут
должен быть меньше `BANK_HTTP_WRITE_TIMEOUT` (в примере 90s); nginx ждёт 95s.

## Counteroffer review — stage 2

`COUNTEROFFER_REVIEW_ENABLED=false` by default. With the flag enabled, an analyst's
COUNTER for persisted AGENT attribution starts AGENT_NEGOTIATION and safe bank
snapshots on `partner.counteroffer.bank`. The bank consumes route projections on
`partner.counteroffer.client` and authorized commands on
`partner.counteroffer.decisions`; client-service remains the access authority.
The HTTP operations declared in the separate generated counteroffer package are
registered. Replacement requires the bank assignee and review ETag; case version,
proposal version and transport sequences are separate. An expired/stale version
requires new bank-approved terms; an assigned analyst can run the existing recheck.

Apply migrations 19 and 20 first. Keep the flag disabled until Agent-service,
Client-service, colleague's screens, and controlled data migration are ready.
The bank always rejects acceptance/decline of AVAILABLE AGENT COUNTER offers,
including legacy ones. Existing accepted/signed legacy offers retain their old
signing path. Consequently this deployment is **not behavior-neutral** for active
legacy counters: coordinate client protection/draining before exposing that flow.
A flag-off bank deployment does not establish readiness of the end-to-end feature.

`counteroffer.BackfillOne` is a prepared, explicit single-application operation,
not a startup task or migration hook. It requires a caller-owned SQL transaction,
a locked case version, client-protection and command-drained readiness assertions.
The operator must fence client writes until commit and resolve ACCEPT_PENDING /
SIGN_PENDING first. No endpoint or background worker invokes it. Only unaccepted
AGENT COUNTER sources are eligible; contracts and accepted/signed offers are
rejected. Expired sources become EXPIRED review revisions without closing the
application. Sources without a saved schedule/assessment need fresh bank review.
Repeated transfer of an already reviewed application has no effect. No bulk
transfer has been run in stage 2.
