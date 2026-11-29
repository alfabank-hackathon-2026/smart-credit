# Нагрузочное тестирование Smart Credit

Команды выполняются из корня репозитория. Нужны Python 3, Docker с Compose, а для изолированных интеграционных проверок — Go; сценарии агента также используют OpenSSL. k6 запускается в Docker (`grafana/k6:1.4.0`), Kafka — в `mostafamoradian/xk6-kafka:2.2.0`. Используйте синтетические данные и отдельный тестовый проект: кредитные сценарии сохраняют заявки и документы, а метрики включают параллельный трафик.

## Быстрый старт и текущие ограничения

```sh
make WITH_OBSERVABILITY=1 demo-up
```

Это поднимает приложение, три Gateway и наблюдаемость. Подготовьте две компании в кабинетах тестовых клиентов: `auth-dev-seed` создаёт учётки, но не заменяет сохранение профилей компаний. По умолчанию сценарий использует `client@smart-credit.test` и `ip@smart-credit.test`.

После разделения Gateway в Makefile и изолированном k6-runner остался адрес `http://gateway:8080`. В текущем Compose такого сервиса или сетевого alias нет. Поэтому `make q1-load-http`, k6-часть `make q1-smoke`, `make q1-load-credit` и `make q1-load-contract` требуют исправления runner перед использованием. Передача `BASE_URL` в `make q1-load-http` это не исправляет: target задаёт адрес внутри `docker run`. Для HTTP на уже запущенном стенде используйте команду ниже через общий web-origin. Изолированные функциональные проверки без k6 выполняются отдельно.

## HTTP на запущенном тестовом стенде

Экспортируйте `K6_CLIENT_PASSWORD` с паролем тестовых клиентов, а для кредитного пути также `K6_ANALYST_PASSWORD`. Пароли не вставляйте в командную строку или отчёт. Сеть по умолчанию — `smart-credit_default`; при другом имени проекта замените `Q1_NETWORK`.

```sh
# K6_CLIENT_PASSWORD уже задан в окружении.
docker run --rm --network "${Q1_NETWORK:-smart-credit_default}" \
  -e BASE_URL=http://web:8080 -e LOAD_PROFILE=smoke \
  -e K6_CLIENT_PASSWORD -e K6_CLIENT_EMAILS \
  -v "$PWD/scripts/quality:/qa:ro" \
  grafana/k6:1.4.0 run /qa/client-load.js
```

`web` направляет клиентские и банковские запросы в соответствующие Gateway. Для чтения и auth достаточно `client-gateway:8080`; кредитному пути нужен общий origin, принимающий оба акторских API. Host-порт `localhost:3000` недоступен как loopback хоста из контейнера k6.

Параметры передаются в `docker run` через `-e`:

| Параметр | Назначение |
|---|---|
| `LOAD_PROFILE` | `smoke` по умолчанию; в Make аналог — `Q1_LOAD_PROFILE` |
| `K6_CLIENT_EMAILS` | Не менее двух разных тестовых учёток через запятую |
| `K6_HTTP_MODE=auth` | Вход, refresh, me, logout; без `K6_PRODUCT_ID` и `K6_CREDIT_FLOW` |
| `K6_PRODUCT_ID` | UUID продукта; в режиме чтения примерно каждая четвёртая итерация создаёт, правит и удаляет черновик |
| `K6_CREDIT_FLOW=1` | Отправка заявки, запрос документов, банковский исход; требует продукт и пароль аналитика |
| `K6_CREDIT_FINISH=contract` | Дополнительно оферта, принятие, подписание и ожидание демовыдачи |
| `K6_ANALYST_EMAIL` | По умолчанию `analyst@smart-credit.test` |
| `K6_HTTP_TIMEOUT` | Таймаут отдельного HTTP-запроса, по умолчанию `20s` |

Для смешанного прогона до демовыдачи заранее сохраните профили `client@smart-credit.test` и `warehouse@smart-credit.test` и проверьте продукт `SME_CASHFLOW_V2`:

```sh
docker run --rm --network "${Q1_NETWORK:-smart-credit_default}" \
  -e BASE_URL=http://web:8080 -e LOAD_PROFILE=normal \
  -e K6_CLIENT_PASSWORD -e K6_ANALYST_PASSWORD -e K6_ANALYST_EMAIL \
  -e K6_CLIENT_EMAILS=client@smart-credit.test,warehouse@smart-credit.test \
  -e K6_PRODUCT_ID=10000000-0000-4000-8000-000000000022 \
  -e K6_CREDIT_FLOW=1 -e K6_CREDIT_FINISH=contract \
  -e K6_ACTIVE_USERS=2 -e K6_CREDIT_VUS=1 -e Q1_LOAD_DURATION=10s \
  -v "$PWD/scripts/quality:/qa:ro" \
  grafana/k6:1.4.0 run /qa/client-load.js
```

`10s` — окно запуска новых итераций, завершение заявок занимает дополнительное время (`gracefulStop=130s`, для кредитного smoke `maxDuration=150s`). Для большей нагрузки измените число VU и длительность после успешного короткого прогона. При 50 VU и `K6_CREDIT_VUS=10` десять пользователей проходят кредитный путь, сорок читают каталог и заявки. Для сценария с запросом документов уберите `K6_CREDIT_FINISH` и выберите продукт/профили, приводящие к `NEEDS_INFO`.

## Профили HTTP и gRPC

Профили определены в [`load-profiles.js`](load-profiles.js), результаты сценариев — в [`journey-results.js`](journey-results.js).

| Профиль | Нагрузка |
|---|---|
| `smoke` | Два VU, по одной итерации; базовый предел 30 секунд |
| `normal` | Постоянные VU, по умолчанию 5 минут |
| `step` | Выход на половину VU за 15 секунд, 45 секунд удержания; выход на базовые VU за 15 секунд, удержание 1м45с; выход на двойные за 15 секунд, удержание 1м45с; спад за минуту |
| `spike` | Выход на половину VU за минуту, рост до двойных за 5 секунд, пик 30 секунд, возврат за 5 секунд, спад за минуту |
| `soak` | Постоянные VU 30 минут |

`K6_ACTIVE_USERS` задаёт базовое число VU (HTTP 50, gRPC 10); `smoke` всегда использует 2 VU. `Q1_LOAD_DURATION` меняет только `normal`; `K6_THINK_TIME` — паузу между итерациями в секундах (по умолчанию 1). `K6_CREDIT_VUS` допустим только для `normal` с кредитным путём, от 1 до общего числа VU. VU не задаёт фиксированный RPS: он зависит от задержек и пауз.

## Изолированные проверки и отчёты

| Проверка | Команда | Область |
|---|---|---|
| Профиль v2, доступ, остановка телеметрии и восстановление Kafka | `python3 scripts/profile_v2_docker_smoke.py --quality` | Временные auth/client/bank и три БД |
| PostgreSQL, bureau или Kafka | `make q1-recovery Q1_RECOVERY_DEPENDENCY=postgres` (либо `bureau`, `kafka`) | Отдельный временный проект |
| Реальное сопровождение, рекомендации и пакеты агента | `python3 scripts/profile_v2_docker_smoke.py --agent-workflow` | Четыре БД, сервисное делегирование |
| Агент и его телеметрия при сбоях | `python3 scripts/profile_v2_docker_smoke.py --agent-telemetry` | [Подробная проверка](../../deploy/observability/README.md#проверка-телеметрии-агента-на-временном-стенде) |
| Обслуживание выданного кредита | `python3 scripts/profile_v2_docker_smoke.py --servicing` | Реальные client/bank APIs |
| Quality плюс k6 smoke | `make q1-smoke` | k6-этап ограничен устаревшим адресом `gateway` |
| Кредитный путь / демовыдача под k6 | `make q1-load-credit` / `make q1-load-contract` | Ограничены тем же адресом |

Скрипт выбирает случайное имя Compose-проекта, временные пароли и loopback-порты; в `finally` удаляет его контейнеры и тома. `--quality` проверяет комментарии прикладных таблиц auth/client/bank, доступ к чужому черновику, запрет клиенту банковского API, идемпотентность отправки и повторную доставку. Kafka, Collector и Jaeger останавливаются перед отправкой: outbox должен сохранить событие до восстановления. PostgreSQL recovery проверяет отсутствие частичных изменений после HTTP 500; bureau recovery — ручное рассмотрение и повтор оценки без дублирования аудита. Эти проверки не измеряют производительность.

`--images-from PREFIX` переиспользует образы `PREFIX-{auth,client-service,bank-service,scoring,bureau-mocks,assistant}:latest`, для сценариев агента — также `agent-service`; `--agent-telemetry` дополнительно переиспользует `minio` и `document-storage-init`. Миграции и сценарии берутся из текущего checkout, бинарники — из образов. `--rebuild-workflows` пересобирает client и agent при переиспользовании остальных образов. Старая сборка не подтверждает текущие исходники.

Для k6-flow предусмотрены `--k6-flow PROFILE`, `--k6-contract` и `--k6-report-dir PATH`; Make передаёт их через `Q1_SMOKE_ARGS`. `--k6-contract` и отчёт требуют `--k6-flow`. Каталог отчёта должен отсутствовать; например, получите родительский каталог через `mktemp -d`, а для отчёта укажите новый дочерний путь. До исправления адреса `gateway` эти режимы не подтверждают успешный нагрузочный прогон.

Отчёт содержит `k6-summary.json` и `prometheus.json`, если этапы успели их записать. Prometheus экспортируется с шагом 10 секунд за интервал от 30 секунд перед нагрузкой до 15 секунд после: HTTP RPS/p95/5xx, CPU/RSS, outbox, Kafka lag/offsets и ошибки БД. При ошибке `service-logs.txt` содержит логи client-gateway, client-service и bank-service; агент и Collector добавляются в режиме agent telemetry. Временный адрес Grafana печатается в терминале и перестаёт работать после удаления проекта. Частичный отчёт не означает успешного сценария.

## gRPC scoring, bureau и assistant

Эти targets используют текущие DNS-имена сервисов и не зависят от HTTP Gateway:

```sh
make q1-load-grpc
make q1-load-grpc Q1_LOAD_PROFILE=normal K6_ACTIVE_USERS=10 K6_GRPC_SERVICE=scoring
```

По умолчанию сценарий вызывает scoring `Score`, три метода бюро и методы помощника `SummarizeCase`, `ExplainDecision` и `Help` на синтетических фикстурах из репозитория. `K6_GRPC_SERVICE` позволяет нагрузить отдельно `scoring`, `bureau` или `assistant`. Для scoring и bureau k6 сообщает gRPC-задержки. Для assistant отдельный процесс Python выполняет те же три RPC через ролевые Unix-сокеты. Он печатает число ответов, медиану и максимум по методу. В режиме all два прогона идут последовательно. В Grafana бизнес-вызовы gRPC видны на дашборде «Нагрузочное тестирование», метрики самого помощника — в «Зависимостях».

Для проверки резервных ответов используйте тестовый стенд с недоступным провайдером модели. Для проверки генерации запустите стенд с доступной моделью.

```sh
make q1-load-grpc K6_GRPC_SERVICE=assistant K6_ASSISTANT_MODE=fallback
make q1-load-grpc K6_GRPC_SERVICE=assistant K6_ASSISTANT_MODE=model
```

Сеть выбирается `Q1_NETWORK`. По умолчанию (`K6_GRPC_SERVICE=all`) вызываются scoring `Score`, три метода bureau и assistant `SummarizeCase`, `ExplainDecision`, `Help` с синтетическими фикстурами. Адреса меняются через `K6_SCORING_ADDR`, `K6_BUREAU_ADDR`, `K6_ASSISTANT_ADDR`, таймаут — `K6_GRPC_TIMEOUT` (по умолчанию `30s`).

`K6_ASSISTANT_MODE=any` проверяет формат и доступность. `fallback` требует шаблонного ответа от всех трёх RPC, `model` — участия модели; режим выбирается только для `assistant` или `all`. Подготовьте отдельную конфигурацию доступности/генерации модели: один флаг k6 не меняет провайдера. Счётчики `assistant_model_responses`, `assistant_fallback_responses`, `assistant_unknown_responses` показывают фактический источник. В `Help` при выключенной генерации единственный `NEXT_STEP` может возвращаться шаблоном без вызова LLM; в режиме композиции ответ только со статусом без текста модели также может остаться шаблонным. Доступность модели сама по себе не гарантирует прохождения режима `model`. `Guide` этим нагрузочным сценарием не вызывается.

## Kafka

```sh
make q1-load-kafka
make q1-load-kafka KAFKA_VUS=5 KAFKA_BATCHES=40 KAFKA_BATCH_SIZE=100 KAFKA_PARTITIONS=3
```

Создаётся отдельный топик `smart-credit-q1-<16 hex>`. По умолчанию два производителя записывают по 20 пакетов из 50 сообщений (2 000 сообщений); отдельная consumer group вычитывает их и сверяет уникальные ключи. В конце топик удаляется. Настройки: `KAFKA_BROKERS`, `KAFKA_VUS`, `KAFKA_BATCHES`, `KAFKA_BATCH_SIZE`, `KAFKA_BATCH_PAUSE`, `KAFKA_PARTITIONS`, `KAFKA_PAYLOAD_BYTES`. Запись и чтение измеряются отдельно.

На дашборде нагрузки выберите период и тестовый топик. Два нижних графика показывают broker offsets и committed offsets consumer; они отличаются от lag. Collector включает этот шаблон имён в фильтр топиков и групп. После изменения Collector-конфига перезапустите его с теми же Compose-файлами своего проекта.

## Как оценить результат

1. Проверьте код k6: `0` — пороги выполнены, `99` — нарушен хотя бы один threshold. Make может вернуть собственный ненулевой код с `Error 99` в выводе.
2. Для каждого обязательного пути должны быть попытки и 100% успешных `journey_success`, нулевые `unfinished_journeys` и `dropped_iterations`. Для кредитного пути проверьте `credit_submissions`, для документов — `credit_info_responses`, для демовыдачи — `credit_disbursements`, а также `credit_submit_to_bank_outcome_ms` и `credit_submit_to_disbursement_ms`.
3. HTTP пороги: p95 обычного API ≤1 секунды, `http_req_failed<1%`, `checks=100%`. `409`/`422` считаются отдельно в `business_4xx`, но неожиданный ответ всё равно проваливает проверку шага. `HTTP 0` означает отсутствие ответа; смотрите `http_transport_errors` и таймаут, такой сбой не обязан попадать в серверные HTTP 5xx.
4. В Grafana своего тестового стенда после [импорта нагрузочного дашборда](dashboards/load-testing.json) выберите точное время нагрузки. Сверьте RPS, серверные p50/p95/p99, 5xx, gRPC, outbox, Kafka, CPU/RSS. VU и длительность полного пути смотрите в k6; серверные гистограммы измеряют отдельные операции. [Настройка наблюдаемости](../../deploy/observability/README.md).

Для сравнения сохраняйте профиль, VU, длительность, фактический RPS, число завершений, версии образов, ресурсы, объём данных и место запуска генератора. Короткий smoke подтверждает сценарий; baseline требует повторяемого `normal`/`step` при сопоставимых условиях. На временном API-стенде `web` не запускается, поэтому его readiness-панель может быть красной.

## Приёмка интерфейса

Для client/bank используйте одну синтетическую заявку: изменение суммы, отправка, запрос документа и ответ, оферта, подписание и демовыдача. Для агента проверьте принятие назначения, рекомендацию продукта, изменения черновика пакетом, подтверждение клиентом, отзыв и журнал монет. API-сценарий `--agent-workflow` не заменяет ручную проверку кабинетов. Для каждой попытки запишите роль, результат, время, неверные переходы и повторный ввод; browser-регрессии web выполняются отдельным Web CI workflow.
