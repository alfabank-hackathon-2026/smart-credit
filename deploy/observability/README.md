# Наблюдаемость Smart Credit

Публичная Grafana финального сервера: [https://212.113.117.16/grafana/](https://212.113.117.16/grafana/).
Нужен вход под учётной записью Grafana; анонимный доступ выключен. HTTPS
проксируется через edge, прямой порт 3001 остаётся на loopback. Настройка
другого домена и проверка — в [инструкции финального сервера](../server/README.final.md).

Из корня репозитория подготовьте локальный `.env` по `.env.example` и запустите демо.

```sh
make ENV_FILE=.env.example observability-config
make WITH_OBSERVABILITY=1 demo-up
python3 scripts/observability_smoke.py
```

Для уже работающего демо используйте оба Compose-файла с тем же именем проекта. Команда пересоздаст сервисы с включённой телеметрией и сохранит тома. Перед её запуском примените актуальные миграции. Если демо уже запускалось через `make demo-up`, сохраните агентский overlay:

```sh
make auth-db-up client-db-up bank-db-up agent-db-up
make WITH_OBSERVABILITY=1 demo-up
```

| Инструмент | Локальный адрес |
|---|---|
| Grafana, обзор Smart Credit | [localhost:3001](http://127.0.0.1:3001/d/smart-credit-operations) |
| Prometheus | [localhost:9090](http://127.0.0.1:9090) |
| Alertmanager | [localhost:9093](http://127.0.0.1:9093) |
| Jaeger | [localhost:16686](http://127.0.0.1:16686) |

Grafana использует `admin/admin` на одноразовом локальном стенде. Для общего стенда задайте `OBS_GRAFANA_USER` и `OBS_GRAFANA_PASSWORD` в окружении Compose до первого запуска. Оператор может открыть UI через SSH-туннель. OTLP, Loki и служебные соединения остаются в сети Compose. Alertmanager принимает алерты в receiver `local` без webhook/email: отправка внешних уведомлений не настроена.

## Поток данных и конфигурация

Go-сервисы используют общий `pkg/telemetry`, Python scoring и assistant — собственную OpenTelemetry-инструментацию. Приложения отправляют метрики, трейсы и логи по OTLP/gRPC в `otel-collector:4317`. Collector передаёт трейсы в Jaeger (`4317`), логи в Loki (`3100/otlp`), а метрики отдаёт Prometheus на `8889`. Grafana обращается к трём источникам внутри Compose-сети. Stdout nginx и других контейнеров автоматически в Loki не собирается: здесь нет filelog/promtail.

[`compose.observability.yml`](../compose.observability.yml) добавляет `OTEL_EXPORTER_OTLP_ENDPOINT`, `APP_VERSION`, `APP_ENVIRONMENT`, `OTEL_TRACES_SAMPLER` и `OTEL_TRACES_SAMPLER_ARG` шести базовым сервисам: auth, client-service, bank-service, bureau-mocks, scoring и assistant. Без OTLP endpoint сервисы работают без экспорта. UI-порты переопределяются через `OBS_GRAFANA_PORT`, `OBS_PROMETHEUS_PORT`, `OBS_ALERTMANAGER_PORT`, `OBS_JAEGER_PORT`.

Collector каждые 15 секунд проверяет readyz auth/client/bank и healthz web; отдельно читает Kafka offsets/consumer lag топиков `client.events`, `bank.events`, `client.assistance.events`, `agent.events` и временных `smart-credit-q1-<16 hex>`. Доступность HTTP не заменяет проверку фонового бизнес-пути.

Локальный `compose.agent-demo.yml` запускает агента, но сам не передаёт ему OTLP-переменные и не добавляет `collector.agent.yml`. Поэтому `make WITH_OBSERVABILITY=1 demo-up` не включает экспорт и readyz-пробу агента автоматически. Они включены финальным overlay и изолированным `--agent-telemetry` smoke. Для запуска агента на хосте endpoint Collector по умолчанию недоступен снаружи: нужен отдельно доступный `OTEL_EXPORTER_OTLP_ENDPOINT`.

## Дашборды

| Экран | Что на нём смотреть |
|---|---|
| [Обзор](http://127.0.0.1:3001/d/smart-credit-operations) | Готовность стенда, трафик, долю 5xx и задержку HTTP p95 |
| [Заявки и Kafka](http://127.0.0.1:3001/d/smart-credit-credit-flow) | Заявки на этапах, время банковской обработки, очередь outbox и отставание Kafka |
| [Зависимости](http://127.0.0.1:3001/d/smart-credit-dependencies) | SQL, пул PostgreSQL, gRPC-вызовы, задержку LLM и причины перехода на шаблон |
| [Ресурсы](http://127.0.0.1:3001/d/smart-credit-runtime) | CPU, RSS, память Go-объектов, goroutine и запуск экземпляров |
| [Логи и трейсы](http://127.0.0.1:3001/d/smart-credit-diagnostics) | Ошибки и соседние события выбранного сервиса, переход к трейсу |
| [Нагрузочное тестирование](http://127.0.0.1:3001/d/smart-credit-load) | HTTP и бизнес-gRPC, очереди, CPU/RSS и отдельные графики тестового топика Kafka за время прогона |

Ссылки вверху дашбордов сохраняют выбранный период. На экранах ресурсов и диагностики можно выбрать один или несколько сервисов. Пороги на карточках помогают заметить изменение. Правила оповещений находятся в `alerts.yml`.

Для разбора нагрузочного прогона выберите его начало и конец на дашборде «Нагрузочное тестирование». Фильтр топика действует на два нижних графика Kafka. Для сопоставления используйте сводку k6 за тот же период с числом VU, результатами проверок и сквозными задержками. Серверные перцентили Grafana рассчитаны по гистограммам Prometheus.

## Уровень и поля логов

Укажите в `.env` уровень `LOG_LEVEL=DEBUG`, `INFO`, `WARN` или `ERROR`. По умолчанию используется `INFO`. Чтобы изменить уровень на уже запущенном демо, пересоздайте контейнеры с обновлённым окружением.

```sh
make WITH_OBSERVABILITY=1 demo-up
```

Go-логгер собирается при старте и передаётся через контейнер в HTTP-обработчики и фоновые компоненты. Один порог применяется к JSON в stdout и экспорту в Loki. У бизнес-записей есть `component`, `entity`, `operation` и ID объекта. Завершение HTTP-запроса записывается один раз с шаблоном маршрута и временем ответа. Ответы 5xx идут с уровнем `ERROR`, остальные с `INFO`. Плановые HTTP-пробы готовности измеряет Collector. Поля `trace_id` и `span_id` добавляются из текущего спана.

## Как читать телеметрию

- Выберите на обзоре период со сбоями и перейдите в «Логи и трейсы». Раскройте нужную запись и откройте Jaeger по полю `trace_id`. Из трейса ссылка на логи использует тот же идентификатор. На графиках задержек к трейсам также ведут экземплары, если для выбранных точек есть образцы.
- Трейс отправки проходит через SQL, outbox, публикацию и обработку Kafka. Банковские фоновые шаги открывают отдельные трейсы со ссылкой на команду, от которой они произошли. Старые строки outbox без контекста обрабатываются с отдельным трейсом. HTTP `X-Trace-ID` остаётся отдельным идентификатором ответа API и не обязан совпадать с OpenTelemetry trace ID. Для поиска в Jaeger используйте ID OpenTelemetry из логов.
- Пауза перед публикацией измеряется возрастом outbox. Kafka lag сравнивает подтверждённые offset групп с концом партиций. На панели также показано последнее измерение обработчика после commit. Возраст банковского этапа определяется по последнему обновлению дела.
- `agent-service` использует общие HTTP/SQL/Kafka и worker-инструменты, экспорт логов, метрик и трейсов. Финальный Compose включает экспорт и отдельную проверку readyz через `collector.agent.yml`; локальный стек без контейнера агента эту проверку не включает. Collector наблюдает также `client.assistance.events`, `agent.events` и агентские группы. Для host-запуска `make agent-run` задайте доступный `OTEL_EXPORTER_OTLP_ENDPOINT` отдельно. Отдельных бизнес-метрик длины очереди назначений, вместимости и подтверждений в текущем наборе нет; состояние этих процессов проверяйте также через API и логи.

## Метрики и алерты

В Prometheus имена OpenTelemetry преобразованы в snake_case с суффиксами единиц: `http_server_requests_total`, `http_server_request_duration_seconds_bucket`, `smartcredit_operations_total`, `smartcredit_operation_duration_seconds_bucket`, `smartcredit_db_pool_connections`, `smartcredit_outbox_pending`, `smartcredit_outbox_oldest_age_seconds`, `smartcredit_process_cpu_time_seconds_total`, `smartcredit_process_memory_rss_bytes`. Для операций доступны `operation_kind`, `operation_name`, `outcome`; для HTTP — шаблон `http_route` и код `http_response_status_code`. Не используйте ID заявки как метку ряда метрик.

[`alerts.yml`](alerts.yml) задаёт следующие предварительные пороги:

| Алерт | Условие и выдержка |
|---|---|
| `CollectorUnavailable` | `up{job="smart-credit"}=0` в течение 1 минуты |
| `ServiceNotReady` | HTTP-проба не даёт 2xx в течение 2 минут |
| `HighServerErrorRate` | 5xx > 1% за окно 5 минут при ≥20 запросах, выдержка 5 минут |
| `OutboxStuck` | старейшая запись outbox >60 секунд, выдержка 2 минуты |
| `DatabasePoolSaturated` | занято >90% лимита пула, выдержка 5 минут |

Правил для Kafka lag, latency и ресурсов сейчас нет. Receiver `local` группирует по имени алерта и сервису (`group_wait=15s`, `group_interval=5m`, `repeat_interval=4h`).

## Бюджет и проверка сбоев

Prometheus хранит данные 7 дней с целевым лимитом TSDB 512 MB. Loki применяет хранение 72 часа и ограничивает поток записи. Jaeger хранит трейсы 48 часов в Badger. Лимит Jaeger составляет 1 GiB с учётом блочного кэша Badger (256 MiB), таблиц в памяти и открытия накопленных трейсов после перезапуска. Лимиты шести контейнеров наблюдаемости суммарно составляют 2,75 CPU и 2,75 GiB RAM. Docker хранит до трёх файлов stdout по 10 MB на контейнер. Для жёсткой квоты на тома Loki и Jaeger выделите файловую систему с квотой на сервере. Измеряйте фактический рост томов при нагрузке. Пороговые значения алертов предварительные, их нужно пересмотреть по результатам базового прогона.

Полная выборка включена локально для smoke. На общем стенде задайте `APP_ENVIRONMENT`, `APP_VERSION`, `OTEL_TRACES_SAMPLER=parentbased_traceidratio` и подходящую долю `OTEL_TRACES_SAMPLER_ARG`, например `0.1`. Общая Go-инструментация не записывает тела HTTP, SQL-аргументы, токены и документы; SQL-спаны содержат вид операции. Логгер пропускает разрешённый набор полей (включая UUID заявки/назначения/помощи), а вместо текста `error` сохраняет `error_type`. Проверяйте также собственную инструментацию новых компонентов.

На локальном стенде остановите Collector и запустите проверку бизнес-пути. Затем восстановите Collector и прогоните полную проверку.

```sh
docker compose --env-file .env -f deploy/docker-compose.yml -f deploy/compose.observability.yml stop otel-collector
python3 scripts/observability_smoke.py --business-only
docker compose --env-file .env -f deploy/docker-compose.yml -f deploy/compose.observability.yml start otel-collector
python3 scripts/observability_smoke.py
```

Smoke создаёт заявку и обновляет профиль тестовой учётной записи. Используйте его только на демо с синтетическими данными. Если указали свои пароли, передайте переменные `AUTH_DEV_CLIENT_PASSWORD`, `AUTH_DEV_ANALYST_PASSWORD`, `OBS_GRAFANA_USER` и `OBS_GRAFANA_PASSWORD` в окружении процесса.

При отдельных Gateway у observability_smoke.py задавайте --api для клиентского входа и --backoffice-api для банковского (по умолчанию 8000/8001). При проверке через web-origin задайте обеим опциям один адрес web.

## Проверка телеметрии агента на временном стенде

```sh
python3 scripts/profile_v2_docker_smoke.py --agent-telemetry
```

Команда создаёт отдельный Compose-проект и синтетические учётки, применяет миграции четырёх БД и запускает тесты агента с PostgreSQL и race detector. Затем полный агентский сценарий выполняется при остановленном Collector. После восстановления проверяются HTTP/SQL/Kafka-трейсы в Jaeger, метрики HTTP, SQL, Kafka, пула, процесса, outbox и readyz в Prometheus, а также запись Loki с ID HTTP-трейса. В конце временные контейнеры и тома удаляются. Порты доступны только через loopback. Проверка не требует `--quality`: общая проверка комментариев к таблицам выполняется отдельно.

Для переиспользования заранее подготовленных образов можно передать `--images-from PREFIX`: нужны `PREFIX-{auth,client-service,bank-service,scoring,bureau-mocks,assistant,agent-service,minio,document-storage-init}:latest`. Образ агента должен содержать проверяемые изменения. Использование старого образа не проверяет исходники текущей ветки.

Расширенная проверка также создаёт ошибки авторизации и временно останавливает `client-service`, Kafka и PostgreSQL только внутри временного Compose-проекта. Проверяется отказ без частичной выдачи данных, различие healthz/readyz, восстановление соединений, доставка запроса помощи после восстановления Kafka без двойного назначения, прирост счётчиков ошибок БД и перезапуск агента. Loki проверяется как по trace_id, так и по строковому UUID assistance_id. Это функциональная проверка сбоев и наблюдаемости; нагрузочный baseline и длительные прогоны выполняются отдельно.

При включении на финальном сервере обновите установленную копию `deployer/compose.final.yml` по процедуре релиза: деплой читает серверные overlays из каталога deployer. Одного наличия изменённого файла в исходниках релиза недостаточно. Автоматическая публикация и изменение рабочего стенда не входят в smoke-проверку.
