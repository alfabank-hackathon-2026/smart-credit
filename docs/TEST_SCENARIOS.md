# Сценарии проверки

Смежные сценарии: [партнёрское привлечение](agent-origination/README.md), [кошелёк и выплаты](agent-origination/SETTLEMENT_HANDOFF.md), [банковские AI-помощники](BANK_AI_ASSISTANTS.md).

Сводный перечень автоматических и ручных проверок. Для каждого прогона сохраняйте фактический результат и условия запуска. Команды выполняются из корня репозитория после `cp .env.example .env` (если `.env` ещё нет). Подробности оценки v2 и Help — в [ASSESSMENT_RUNBOOK.md](ASSESSMENT_RUNBOOK.md), статусы и поток событий — в [ARCHITECTURE.md](ARCHITECTURE.md).

## Проверки перед push

Отдельные CI workflow проверяют auth, client, bank, agent, scoring, assistant
и web. Деплой ждёт успешные проверки целевого релиза. Доступные локальные команды
приведены ниже. Комплект подписанных договоров для ручной приёмки —
[SERVICING_DEMO.md](SERVICING_DEMO.md).

## 1. Статические проверки и контракты

| Проверка | Команда | Ожидаемый результат |
|---|---|---|
| Линтеры и форматирование Go | `make lint` | golangci-lint v2.15.0 без замечаний. |
| Сгенерированный protobuf актуален | `make gen-proto-check` | Go/Python-код в `proto/gen` совпадает с `proto/*/*.proto`. |
| Сиды профилей и моки согласованы | `make profile-seed-check` | Проходят `seed/profile-requirements`, `bureau-mocks/internal/persona`, `bureau-mocks/internal/grpcserver`. |
| Python-линтер scoring | `make scoring-lint` | `ruff check` и `ruff format --check` без замечаний. |
| Типы web | `npm --prefix web run typecheck` | `tsc -b` без ошибок; после изменения `api/*.yaml` сначала `make web-gen`. |

## 2. Unit- и интеграционные тесты Go

```sh
go test -race ./...
```

Без переменных БД выполняются unit-тесты, SQL-тесты пропускаются. Для SQL-тестов поднимите `make infra-up`, примените миграции (`make auth-db-up client-db-up bank-db-up agent-db-up`) и задайте выделенные тестовые базы:

```sh
export BANK_DATABASE_URL=...          # все миграции bank применены
export CLIENT_TEST_DATABASE_URL=...   # тесты создают отдельные схемы
export AUTH_TEST_DATABASE_URL=...
export AGENT_TEST_DATABASE_URL=...
make auth-test client-test agent-test # race detector, требуют тестовые БД
go test -race ./services/bank-service/...
```

Не направляйте тесты на рабочую БД. Точечные цели Makefile для bank_db:

| Цель | Что проверяет | Ожидаемый результат |
|---|---|---|
| `make bank-outbox-test` | Relay outbox: порядок `aggregate_version`, повтор после истёкшего lease | Событие более поздней версии не публикуется раньше предыдущей. |
| `make bank-decision-test` | Решение аналитика: оферта, аудит, outbox, replay ключа; второй тест вызывает напрямую сохранённую функцию `complete` автоматического решения, которую worker v2 не использует | Одна запись решения, одна оферта, одно событие на повтор с тем же ключом. |
| `make bank-audit-test` | История дела | Стабильный порядок при равном времени, внутренние детали не раскрываются. |
| `make bank-catalog-test` | Публикация каталога | Полный снимок публикуется только при изменении `content_hash`. |
| `make bank-offer-test` | `OfferAccepted`/`OfferDeclined` | Атомарное применение и дедупликация по `processed_events`. |
| `make bank-cancel-test` | `ApplicationCancelled` | Дело `CANCELLED`, открытый запрос закрыт, оферта `DECLINED`, повтор игнорируется. |
| `make bank-signing-test` | `ContractSigned` и демо-выдача | `OFFER_ACCEPTED → SIGNING → DISBURSED`, ровно один `DEMO_DISBURSED`. |
| `make bank-offer-expiry-test` | Worker истечения оферт | Истечение один раз; ответ клиента до истечения выигрывает; заблокированное дело пропускается. |
| `make auth-db-test` | Миграции auth в изолированной схеме | Up/down без ошибок. |
| `make auth-dev-seed-test` | Seed учёток ANALYST/ADMIN/CLIENT и опционально AGENT | Учётки создаются идемпотентно. |
| `make bank-scoring-smoke` | Go-adapter к запущенному scoring (`TestLiveScoringAdapter`) | Ответ проходит проверку контракта v1. |

Ключевые unit-пакеты без БД: `pkg/assessment` (скоркарта v2, кандидаты, стресс, допуск), `pkg/creditcalc` (дифференцированный ACT/365, BANK-01), `pkg/requirements`, `pkg/assistanthelp` (рендер Help и паритет с Python по `pkg/assistanthelp/testdata/parity.json`), `services/bank-service/internal/document/statement` (парсер демо-выписки).

## 3. Python

| Проверка | Команда | Ожидаемый результат |
|---|---|---|
| Scoring: модель, валидация, gRPC, контракт, fixtures | `make scoring-sync && make scoring-test` | Все тесты `ml/scoring/tests` проходят. |
| Assistant: сервер, Help, паритет с Go | `PYTHONPATH=proto/gen/python uv run --project ml/assistant --locked python -m unittest discover -s ml/assistant/tests -v` | Все тесты проходят без Ollama: проверяются шаблоны и разбор ответов модели. |
| Обновление общих fixtures Help (при согласованном изменении рендера) | `PYTHONPATH=proto/gen/python:ml/assistant ml/scoring/.venv/bin/python scripts/generate_help_fixtures.py` | `pkg/assistanthelp/testdata/parity.json` перегенерирован; Go и Python тесты снова зелёные. |

## 4. Smoke-проверки запущенных сервисов

| Скрипт / цель | Предусловие | Что проверяет | Ожидаемый результат |
|---|---|---|---|
| `make scoring-smoke` (`scripts/scoring_smoke.py`) | `make scoring-up` | Общие fixtures `seed/scoring/personas.json` против реального gRPC scoring. | Совпадение баллов, грейдов и причин с fixtures. |
| `make scoring-smoke-go` | `make scoring-up` | Тот же контракт из Go-клиента (`cmd/scoring-smoke`). | Успешный ответ. |
| `make scoring-evaluate` (`scripts/evaluate_scoring.py`) | `make scoring-up` | Согласие с fixtures и латентность RPC. | JSON-отчёт в `/tmp/smart-credit-scoring-evaluation.json`. Это не валидация предсказательной силы. |
| `make bureau-smoke` | `make bureau-up` | gRPC health, профиль, кредитная история, настроенная ошибка, неизвестный ИНН. | `bureau smoke passed: ...`. |
| `make assistant-smoke` (`scripts/assistant_smoke.py`) | `make assistant-up` | Оба RPC `AssistantService` на снимке семи банковских сценариев `ml/assistant/scenarios.json`. | Тексты содержат продукт, грейд, цель, статус и причины; `model_version` равна `OLLAMA_MODEL` или `template`, если Ollama недоступен. |
| `scripts/assistant_help_smoke.py --target "unix:${ASSISTANT_CLIENT_SOCKET}"` | assistant запущен; `PYTHONPATH=proto/gen/python` | `AssistantHelpService/Help` на `ml/assistant/tests/fixtures/help-smoke.json`. | Ожидаемый source задаётся сценарием; fixture использует тестовый каталог, сервер должен быть запущен с ним. Основной режим полной генерации и smoke шаблонов проверяются отдельно — [README assistant](../ml/assistant/README.md). |

## 5. Сквозные Docker-сценарии

Каждый скрипт создаёт собственный Compose project со случайными портами и volumes, собирает образы, мигрирует базы и в `finally` удаляет только свой проект. Нужны Docker, Python 3, Go и ресурсы на сборку. С Colima временные файлы должны быть внутри `$HOME`: `TMPDIR=$HOME/.cache/smart-credit-smoke python3 scripts/<script>.py`.

| Скрипт | Что проверяет | Ожидаемый результат |
|---|---|---|
| `make auth-smoke-test` (`scripts/auth_docker_smoke.py` → `TestDockerAuthClientIntegration`) | auth + client-service + client-gateway: публичные probes JWKS/products (без доступа к internal), 401 без токена и с повреждённым токеном, логин, HttpOnly refresh-cookie на `/api/auth` с `SameSite=Strict`, `me`, изоляция организаций по JWT (параметр `org_id` игнорируется), 403 для чужой роли, logout, восстановление gateway после пересоздания контейнеров, неизменность JWKS. | Тест проходит, ключ подписи сохраняется после пересоздания. |
| `scripts/profile_v2_docker_smoke.py` | Профиль v2 через auth, client, Kafka и bank на продукте `SME_PROFILE_V2`: каталог из `bank.events`, черновик с `can_submit`, отправка, `NEEDS_INFO` с требованиями у клиента и банка, загрузка документов по `requirement_id` и периоду, `InfoProvided`. | `E2E v2 catalog → submit → NEEDS_INFO → InfoProvided → <статус> passed`; итог — `MANUAL_REVIEW`, `OFFER`, `COUNTER_OFFER` или `REJECTED`, запрос не открывается повторно. |
| `scripts/assessment_docker_smoke.py` (Ollama намеренно недоступен) | ООО: оценка `READY_FOR_CONFIRMATION` с альтернативами и `baseline_v1`, проекция оценки у клиента, Help с шаблоном, 409 на неизвестный каталог, 403 клиенту на банковскую оценку; recheck: новое поколение, идемпотентный повтор; 422 на ставку вне кандидата; `COUNTER` → принятие → повторная подпись → ровно одна демо-выдача; ИП ПСН: запрос только патента и `MANUAL_REVIEW` после ответа; ликвидируемая компания: `REJECTED` с `COMPANY_LIQUIDATION`; сиды `demo.sql`: маршрутизация обогащения и оценки (`scripts/bank_integration.py`). | `All assessment E2E scenarios passed`. |

Скрипт также дожидается публикации обновлённого каталога со всеми четырьмя целями,
включая `OTHER`, в клиентском сервисе: такой каталог не должен блокировать очередь событий.

Дополнительная проверка восстановления: `python3 scripts/assessment_docker_smoke.py --check-recovery`.
После обычных сценариев скрипт останавливает Kafka и банк только своего временного
Compose-проекта, отправляет новую заявку через клиентский сервис, проверяет сохранение
события в outbox, запускает сервисы и ждёт обработки. Затем перезапускает клиентский
и банковский сервисы: состояние заявки должно сохраниться, повторной выдачи быть не должно.
Этот тест проверяет восстановление после перезапуска, а не доступность при отказе всего сервера.

## 6. Коллекции Postman (`postman/`)

Подготовка — `postman/README.md`: `make demo-up`, импорт пяти коллекций и окружения `Smart-Credit-Local.postman_environment.json`, пароли `client_password`/`analyst_password` из `AUTH_DEV_*` локального `.env`, working directory — папка `postman`. Файл загрузки — `postman/fixtures/bank-statement.txt`: синтетическая выписка в формате `SMART_CREDIT_DEMO_STATEMENT_TXT_V1`, которую принимает парсер `services/bank-service/internal/document/statement` (суммы операций сходятся с оборотами и остатками). client-service сохраняет оригинал и при включённом анализе формирует отдельный отчёт с полями и проверками. Запуск — Collection Runner, 1 итерация, задержка 1000 мс, коллекции по одной (общие переменные окружения).

Все коллекции выполняют общие шаги 01–09: логин клиента, профиль ООО «Северная пекарня» (ИНН `7707083893`), каталог с продуктом `WORKING`, черновик, `PATCH` формы (3 000 000 ₽, в `Manual-Reject` — 5 000 000 ₽; 18 мес., `WORKING_CAPITAL`), загрузка выписки (201, `BANK_STATEMENT`), отправка.

| Коллекция | Дальнейшие шаги | Ожидаемый результат |
|---|---|---|
| `Smart-Credit-Cancel` | Отзыв, ожидание, повтор отзыва с тем же ключом, новый отзыв с другим ключом, проверки банка аналитиком. | Клиент `CLOSED`, банк `CANCELLED`, аудит `APPLICATION_CANCELLED`; повтор с тем же ключом — 202, новый ключ после закрытия — 409. |
| `Smart-Credit-Manual-Reject` | Ожидание `MANUAL_REVIEW`, `take`, решение `REJECT`, ожидание у клиента, аудит. | Клиент `REJECTED`, в аудите есть запись с `actor_type = ANALYST`. |
| `Smart-Credit-Offer-Accept` | Ожидание оферты, принятие, ожидание `FORMALIZING`, проверка дела. | Клиент `FORMALIZING`, банк `OFFER_ACCEPTED`. |
| `Smart-Credit-Offer-Decline` | Ожидание оферты, отказ, ожидание `CLOSED`, проверка дела. | Клиент `CLOSED`, банк `CANCELLED`. |
| `Smart-Credit-Sign-Disburse` | Ожидание оферты, принятие, подпись, ожидание выдачи, аудит. | Клиент и банк `DISBURSED`, в аудите `CONTRACT_SIGNED` и `DEMO_DISBURSED`. |

Ограничение текущей версии: коллекции принятия, отказа и подписи были написаны под автоматическую оферту, а конвейер v2 её не выпускает — дело останавливается в `MANUAL_REVIEW`. Шаг «Wait for offer» опрашивает статус до 60 раз; за это время аналитик должен взять дело и подтвердить вариант оценки (кабинет банка или `POST /backoffice/applications/{id}/take` и `/decision`). Иначе шаг завершится сообщением `Expected automatic offer; received ...` или по превышению числа опросов.

## 7. Браузерный сценарий

Стенд с backend поднимает `make demo-up` (веб на `http://localhost:3000`). Каталог берётся из продуктов и правил `services/bank-service/seeds/demo.sql`; демо-дела того же seed client-service пропускает, так как у них нет клиентских заявок. Учётки создаёт `make auth-dev-seed` (входит в `demo-up`), пароли — значения `AUTH_DEV_*` локального `.env` (см. корневой README; клиентские персоны используют пароль клиента): `client@smart-credit.test` (ООО, ИНН `7707083893`), `ip@smart-credit.test` (ИП на ПСН, ИНН `990000000115`), `closing@smart-credit.test` (ликвидация, ИНН `1111111117`), `analyst@smart-credit.test`. ИНН фиксируется при первом сохранении профиля, поэтому у каждой персоны своя учётка.

| Шаг | Роль | Действие | Ожидаемый результат |
|---|---|---|---|
| 1 | Клиент `client@` | Заполнить профиль ООО с ИНН `7707083893` (на публичном стенде уже заполнен); в «Подобрать кредит» выбрать цель «Товар и текущие расходы» и продукт «Кредит по денежному потоку» (`SME_CASHFLOW_V2`). | Черновик с планом требований и подсказками. |
| 2 | Клиент | 5 000 000 ₽ / 12 мес.; в блоке «Если всю сумму дать не получится» — «Минимальная сумма» 1 000 000 ₽; «Отправить заявку». | «Отправлена», примерно через 10 с «На рассмотрении»: `VALIDATION → ENRICHMENT → SCORING →` оценка `→ MANUAL_REVIEW`, до трёх расчётных вариантов. Без минимальной суммы банк не уменьшает запрос: «Подходящих условий не нашлось» (`NO_AFFORDABLE_OPTION`). |
| 3 | Аналитик | `/bank`, открыть дело, «Взять в работу»; при необходимости «Пересчитать оценку». | Допуск, источники (`is_mock`), факторы скоркарты v2, график потока, до трёх вариантов, история поколений. |
| 4 | Аналитик | «Предложить этот вариант», заполнить обязательный «Внутренний комментарий» (1–2000 символов) и «Причину для клиента», «Зафиксировать решение». | Оферта или, если сумма меньше запрошенной, контрпредложение с точными условиями варианта. |
| 5 | Клиент | Статус «Есть предложение»: просмотреть варианты и «Помощник», «Принять предложение». | `OFFER_AVAILABLE` → «Оформление» (`FORMALIZING`); При timeout/unavailable допустим аварийный шаблон; в полной генерации очередь/невалидный текст дают явную ошибку без изменения заявки. |
| 6 | Клиент | Отметить «Подтверждаю выбранные условия кредита», «Подписать договор». | Через несколько секунд «Деньги выданы» (`DISBURSED`), в аудите банка `CONTRACT_SIGNED` и `DEMO_DISBURSED`. |
| 7 | Клиент `ip@` | Заявка ИП на ПСН на тот же продукт. | Банк запрашивает только патент: «Нужны данные» → загрузка допустимого файла в слот патента → «Ответ отправлен» → «На рассмотрении»; дело возвращается аналитику с расчётом. |
| 8 | Клиент `closing@` | Заявка ООО с ИНН `1111111117` (персона `LIQUIDATING` в `seed/personas.yaml`). | «Отказ» (`REJECTED`) без участия аналитика, примерно через 15 с. |
| 9 | Клиент | В черновике «Удалить черновик» и подтвердить. | `DELETE /client/applications/{id}` → 204, черновик исчезает из списка. |

Без backend тот же интерфейс проверяется в демо-режиме `make web-mock` (`http://localhost:5173`, учётки `*@demo.local` с паролем `demo`); правила мока упрощены и не являются источником правил банка, поведение оценки и Help в нём задаётся фикстурами и не подтверждает работу модели. Логика форм и подсказок без браузера — `npm --prefix web test`.


## 8. Агент: согласие, доступ и документы

Автоматический сквозной прогон создаёт отдельный временный стенд:

```bash
python3 scripts/profile_v2_docker_smoke.py --agent-workflow
python3 scripts/profile_v2_docker_smoke.py --agent-telemetry
```

Первый включает реальное делегирование browser API → agent-service → client-service. Второй проверяет PostgreSQL-интеграцию агента, экспорт телеметрии и недоступность Collector. Это не команды для изменения существующего рабочего стенда; они требуют ресурсов на сборку и поднимают свой Compose project. Дополнительные сценарии — [AGENT_WORKFLOW.md](AGENT_WORKFLOW.md).

| Проверка | Ожидаемое поведение |
|---|---|
| AGENT login → me → refresh → logout | Роль `AGENT`, без `org_id`, `can_submit=false`; CLIENT/ANALYST не получают Agent API. |
| Новая потребность → запрос помощи | Один открытый запрос на need/application, версия согласия сохранена. |
| Назначение и принятие | `OFFERED → PENDING_ACTIVATION → ACTIVE`; клиентский доступ открывается только после grant. |
| Таймаут ответа активации | Worker повторяет стабильный ключ; уже созданный grant не дублируется, слот не освобождается из-за таймаута. |
| Отказ или истечение OFFERED | Слот освобождается; открытый запрос доступен для нового назначения, история старого сохраняется. |
| Чужое/отозванное назначение | Нет доступа к финансовым данным: 404; недоступный authoritative access-check — 503. |
| Рекомендация и пакет | Агент готовит, клиент подтверждает. Прямой submit/sign от AGENT запрещён. |
| Дозапрос документов до создания заявки | Клиент загружает допустимый PDF; агент видит версию файла, принимает/отклоняет; пакет использует проверенную версию. Дозапрос агента не создаёт банковский `info_request`. |
| Применение пакета/передача в банк | Метки применения и передачи независимы; preview использует защищённый оригинал, bucket/key наружу не выдаются. |
| Новая попытка с переносом сопровождения | Новая заявка имеет `source_application_id`; scope и версии grant/assignment меняются, идентификаторы и история сопровождения сохраняются. |
| История монет | `/agent/coins` возвращает сохранённые начисления прежней программы. После миграции `00007` новые начисления запрещены; сопровождение и повторы событий не увеличивают баланс. Текущие комиссии учитываются отдельно в рублёвом кошельке. |

Ручной показ: клиент `/cabinet` → помощь; агент `/agent` → принять → подготовить; клиент → подтвердить → отправить; аналитик `/bank` → решение; клиент → принять и подписать. Локальную личность агента готовит `make demo-agent-identity`, серверная подготовка отличается — [README final](../deploy/server/README.final.md).

## 9. Обслуживание кредита и S3

```bash
python3 scripts/profile_v2_docker_smoke.py --servicing
```

Скрипт включает credit events на своём стенде и проверяет настоящий client/bank путь. В локальном `make demo-up` их включает demo-overlay; базовый Compose и финальный сервер требуют проверки `BANK_LOAN_EVENTS_ENABLED`/`CLIENT_LOAN_EVENTS_ENABLED`.

| Проверка | Ожидаемое поведение |
|---|---|
| Подпись → Loan | Условия принятой оферты неизменяемы, открытие кредита атомарно с подписью. |
| SINGLE | Одна полная выдача после проверки обязательного обеспечения; повтор события не создаёт второй кредит или проводку. |
| NON_REVOLVING_LINE | Pending-транш резервирует лимит; превышение доступного лимита отклоняется; погашение не восстанавливает использованный лимит. |
| Плановое/досрочное погашение | Daily catch-up, `ACT_365_FIXED`, half-up, реальный график `DIFFERENTIATED`; сумма проводки равна principal+interest. |
| Повтор ключа и конкурирующая версия | Идемпотентный ответ либо ожидаемый conflict; нет повторной проводки и потери резерва. |
| Клиентская проекция | Полный `LoanPublicStatePublished` обновляет график, операции и запросы; pending снимается после банковского подтверждения. |
| Загрузка/preview/скачивание | Оригинал читается через авторизованный HTTP из S3, SHA-256 совпадает; нет публичного S3 URL или filesystem fallback. |
| Удаление черновика/истечение temporary файла | Метаданные и очередь очистки согласованы, потерянная попытка delete повторяется через `document_objects`. |

SQL-тесты `document_s3_integration_test.go` и соседние storage tests находятся в `services/client-service/internal/repository/application`; условия запуска читаются из самих тестов. Миграция старых файлов — отдельная утилита из [README client-service](../services/client-service/README.md), не часть runtime fallback.

## 10. Телеметрия, нагрузка и recovery

```bash
python3 scripts/profile_v2_docker_smoke.py --quality
python3 scripts/profile_v2_docker_smoke.py --recovery postgres
python3 scripts/profile_v2_docker_smoke.py --recovery bureau
python3 scripts/profile_v2_docker_smoke.py --recovery kafka
```

Recovery запускается отдельно от `--quality`/k6. Проверки должны подтвердить сохранение бизнес-состояния, повторную доставку outbox и восстановление проекций, без повторной выдачи или начисления. Отказ Collector не должен блокировать бизнес-команды. Метрики, трассы и безопасные логи должны связываться через trace ID, без JWT, документов и чувствительных полей в labels.

Нагрузочные HTTP/gRPC/Kafka/credit-профили, рабочие команды текущей топологии, thresholds и отчёты — [Q1 README](../scripts/quality/README.md). Старые цели `q1-load-http`/`--k6-flow` используют удалённый DNS `gateway`; следуйте описанному обходу через `web`. `K6_ASSISTANT_MODE=model` предъявляет более строгое условие к source каждого ответа, чем доступность модели: rule-only ответ Help может корректно иметь TEMPLATE.

Локальное включение наблюдаемости и agent-overlay — [observability README](../deploy/observability/README.md). Grafana подключает четыре рабочих экрана: обзор, доставку событий, зависимости/ресурсы и логи; runtime-панели свёрнуты на экране зависимостей. Нагрузочный экран [`load-testing.json`](../scripts/quality/dashboards/load-testing.json) импортируется вручную. Фактические результаты производительности нужно записывать вместе с профилем, ресурсами, версией кода, временем и отчётом конкретного прогона; этот документ не задаёт измеренный SLA.

## 11. Проверка документации и диаграмм

```bash
git diff --check
plantuml -checkonly docs/diagrams/*.puml
plantuml -tsvg docs/diagrams/*.puml
```

При JAR-установке используйте `java -jar /path/to/plantuml.jar` вместо `plantuml`. Каждый SVG обязан соответствовать одноимённому PlantUML-исходнику; проверьте UTF-8, ссылки, отсутствие error-диаграмм и читаемость схем. Для OpenAPI описательные правки не должны менять paths/schemas/security; проверяйте `$ref` и генерацию типов. `api/common.yaml` пока содержит устаревший enum политики требований без `sme-profile-v2` — [известный разрыв](SOURCE_FIRST_AUDIT.md), не подтверждение отсутствия v2 в runtime.

## 12. Агентская заявка, защищённая ссылка и PDF-выплата

| Проверка | Ожидаемый результат |
|---|---|
| Учебная компания на входе | Подготавливается черновик через API, выбор не записывает банковское решение |
| Полномочие агентства | Действующий сотрудник заполняет/подаёт в разрешённых пределах; без полномочия или после отзыва команда отклоняется |
| [Комплект четырёх PDF](../demo/agent-test-data/README.md) | Типы и реальные периоды совпадают с позицией; отчёт содержит поля/источники, анкета автоматически не изменяется |
| Другая дата документа | Смена метаданных не устраняет расхождение с текстом PDF |
| Контрпредложение | Возврат → новая редакция → согласование → одна итоговая оферта; повтор не создаёт дубликат |
| Отзыв grant/смена сотрудника | Условия скрыты, обходное принятие промежуточной оферты запрещено |
| Ссылка клиенту | Точный представитель, срок до 24 часов, сброс прежней браузерной сессии; подпись отдельным действием |
| Публичный gateway handoff | `POST /api/auth/client-handoff` проходит разрешённый маршрут; текущая базовая allowlist без обновления возвращает 404 |
| PDF-заявка на выплату | Снимок/номер стабильны, повтор генерации не создаёт выплату, чужой пользователь не скачивает документ |

Проверки с PostgreSQL находятся в origination клиента, counteroffer банка/агента, handoff auth и settlement агента. Используйте отдельные тестовые БД. Для UI: `web/e2e/live-client-handoff.spec.ts`, `live-scenario-prefill.spec.ts`, `live-partner-origination.spec.ts`, `live-partner-settlements.spec.ts`. Контролируемые HTTP-ответы в браузерных тестах не доказывают работу Kafka, S3 или реальных моделей.

При проверке документации дополнительно сверяйте локальные ссылки/якоря, наличие всех миграций, соответствие PlantUML и SVG, а для PDF-комплекта — байты, размеры и SHA-256 из manifest. Публичные адреса проверяйте без раскрытия паролей; перенаправление Grafana на авторизацию не подтверждает доступ к дашбордам.
