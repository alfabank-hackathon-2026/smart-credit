# Локальный Compose и gateway

[`docker-compose.yml`](docker-compose.yml) описывает полный демо-стек. `make demo-up` последовательно поднимает Postgres и Kafka, применяет миграции, создаёт локальные учётки, собирает сервисы, загружает демо-данные банка, запускает gateway со Swagger и `web` (кабинет на `http://localhost:3000`). Отдельно `web` можно перезапустить командой `make web-up`.

## Входы

Все указанные публикации локального Compose привязаны к `127.0.0.1`.

- `client-gateway` — nginx на `127.0.0.1:${CLIENT_GATEWAY_PORT:-8000}`, пропускает `/api/client/*`. Конфигурация: [`nginx/client.conf`](nginx/client.conf). Прежний `GATEWAY_PORT` поддерживается как fallback, если `CLIENT_GATEWAY_PORT` не задан.
- `backoffice-gateway` — отдельный nginx на `127.0.0.1:${BACKOFFICE_GATEWAY_PORT:-8001}`, пропускает `/api/backoffice/*`. Конфигурация: [`nginx/backoffice.conf`](nginx/backoffice.conf).
- `agent-gateway` — nginx на `127.0.0.1:${AGENT_GATEWAY_PORT:-8002}`, пропускает `/api/agent/*`. Базовый [`nginx/agent.conf`](nginx/agent.conf) обращается к агенту на хосте (`host.docker.internal:8084`); демо и финальный сервер используют [`nginx/agent-container.conf`](nginx/agent-container.conf) и `agent-service:8084`.
- Все три Gateway пропускают четыре auth-маршрута (`login`, `refresh`, `logout`, `me`) и `/api/.well-known/jwks.json`. Чужой актор, `/internal/*`, health/readiness сервисов и неизвестные пути возвращают 404. `/gateway/healthz` проверяет сам nginx. JWT, роли и принадлежность данных проверяются backend.
- `swagger-ui` — отдельный контейнер на `127.0.0.1:${SWAGGER_PORT:-8081}`, читает `api/*.yaml` из read-only mount. `make docs-up` запускает его без полного стека.
- `web` — статика и nginx на `127.0.0.1:${WEB_PORT:-3000}`; направляет `/api/client/*` в клиентский Gateway, `/api/backoffice/*` в банковский и `/api/agent/*` в агентский; auth/JWKS идут через клиентский. Прямого обхода Gateway к сервисам нет. Общий origin сохраняет HttpOnly refresh-cookie без CORS. Конфигурация: [`nginx/web.conf`](nginx/web.conf).

Nginx Swagger ([`nginx/swagger.conf`](nginx/swagger.conf)) раздаёт схемы и направляет Try it out через соответствующий Gateway; внутренние пути закрыты и там. `make docs-up` позволяет читать схемы без бизнес-сервисов; для выполнения запросов нужны Gateway и backend.

Swagger открыт отдельно на `http://localhost:8081`, не на `/docs/` Gateway. Банк скачивает документы напрямую из `client-service:8080/internal/client/...` в Compose-сети. На сервере HTTPS edge направляет запросы в web. Серверный overlay снимает публикации клиентского и банковского Gateway; агентский сохраняет loopback-порт 8002 из базового Compose.

При переходе остановите старый сервис `gateway` прежним Compose либо удалите именно его оставшийся контейнер. Он не входит в новый Compose; пока старый контейнер работает, прежние маршруты и порт остаются доступны. Не удаляйте тома. Затем используйте `make gateway-up` и пересоберите web командой `make web-up`.

Порты стенда перечислены в [корневом README](../README.md), их переопределения — в [`.env.example`](../.env.example); `bank-service` (8080), `auth` (8082) и `client-service` (8083) публикуются на фиксированных портах `127.0.0.1`. Ключи и пароли храните только в локальном `.env`.

## Агент и локальный демо-вход

`make demo-up` создаёт RSA-пару и данные локального входа в `.data/demo-agent-identity`, применяет миграции `agent_db`, создаёт агента и поднимает его контейнер. [`compose.agent-demo.yml`](compose.agent-demo.yml) подключается автоматически к `demo-up` и `demo-agent-up`; последующие Make-команды подхватывают его, пока существует `.data/demo-agent-identity/private.pem`. Поэтому используйте те же Make-команды и каталог identity для перезапуска стенда.

Overlay включает `CLIENT_LOAN_EVENTS_ENABLED=true` и `BANK_LOAN_EVENTS_ENABLED=true`, настраивает сервисный JWT агента и публичный ключ проверки в client-service. Агент обращается к `http://client-service:8080` через `AGENT_CLIENT_SERVICE_URL`, подписывает делегирование ключом `AGENT_SERVICE_JWT_PRIVATE_KEY_PATH`; клиент проверяет его через `CLIENT_AGENT_SERVICE_JWT_PUBLIC_KEY_PATH` и совпадающий key ID. Топики `client.assistance.events` и `agent.events` создаются `make infra-up` вместе с `client.events` и `bank.events`.

Локальный web собирается с `VITE_LOCAL_DEMO_LOGIN=true`. Маршрут `/api/local-demo/auth/login` работает только с loopback Host, POST и совпадающим HTTP Origin, без входных forwarding-заголовков. Учётные данные читает nginx/njs из закрытого mount, браузер получает обычную auth-сессию. Это локальный режим; серверный релиз не подключает данный overlay.

Для запуска агента на хосте используйте базовый Compose и `make agent-db-up agent-run` с настройками из `.env.example`; не смешивайте такой запуск с автоматически подключённым демо-overlay.

## Хранилища

Postgres содержит четыре отдельные БД и роли (`auth`, `client`, `bank`, `agent`); первичная инициализация — [`postgres/init-dbs.sh`](postgres/init-dbs.sh). Kafka — один KRaft-брокер. Тома Compose сохраняют Postgres (`postgres_data`), ключ auth (`auth_keys`), legacy-файлы (`client_documents`) и объекты MinIO (`client_s3`) после `make infra-down`. Базовый локальный Kafka не имеет отдельного persistent volume; серверные overlays добавляют `kafka_data`.

Текущий Compose использует MinIO, собранный из закреплённой ревизии исходников в [`docker/minio.Dockerfile`](docker/minio.Dockerfile). MinIO хранит оригиналы документов в приватном S3-совместимом bucket; его порты не публикуются. Одноразовый `document-storage-init` создаёт bucket, а клиентский сервис работает через S3 API. Настройки: `CLIENT_S3_ENDPOINT` (по умолчанию `http://minio:9000`), `CLIENT_S3_BUCKET` (`client-documents`), `CLIENT_S3_REGION` (`us-east-1`), `CLIENT_S3_ACCESS_KEY` и `CLIENT_S3_SECRET_KEY`. Подставляя внешний S3, укажите явные credentials; локальный MinIO и init-сервис не отключаются автоматически. Сервис отдаёт документ через авторизованный API, прямого публичного URL bucket нет.

Для переноса старых файлов используйте `document-storage migrate` с настроенными `CLIENT_DATABASE_URL`, `CLIENT_DOCUMENT_STORAGE_PATH` и S3-переменными. На отдельной резервной копии сначала проверьте перенос, затем целостность и скачивание документов; legacy-том до этого сохраняйте. Команда из контейнера уже настроенного локального проекта:

```sh
docker compose --env-file .env -f deploy/docker-compose.yml run --rm --no-deps \
  -e CLIENT_DATABASE_URL -e CLIENT_DOCUMENT_STORAGE_PATH=/var/lib/smart-credit/documents \
  -v smart-credit_client_documents:/var/lib/smart-credit/documents:ro document-storage-init migrate
```

Для этой команды `CLIENT_DATABASE_URL` должен быть экспортирован с адресом БД, доступным из Compose-сети (`postgres:5432`), а имя тома заменено на фактическое `<project>_client_documents`.

## Проверка

```bash
make infra-ps
make gateway-logs
make gateway-smoke-test
make infra-logs
```

`make gateway-smoke-test` поднимает временный стенд без бизнес-БД и проверяет реальные nginx: границы акторов, внутренние маршруты, auth/JWKS, заголовки/cookie и прокси web. После проверки стенд удаляется. Проверка Vite входит в `npm --prefix web test`.

Для проверки трёх Gateway nginx после изменения конфигурации — `make gateway-reload`; для остановки контейнеров с сохранением данных — `make infra-down`; `make demo-reset` останавливает стек и удаляет его тома (БД, ключ auth, документы). Исходники бизнес-сервисов и их самостоятельные команды описаны в README соответствующих каталогов.

[Наблюдаемость](observability/README.md) описывает запуск метрик, трейсов, логов и проверку через Grafana.

## Анализ документов и актуальные маршруты

Compose запускает `document-extractor` (Apache Tika, внутренний `9998`) и передаёт его URL клиентскому сервису. `CLIENT_DOCUMENT_ANALYSIS_MODE` по умолчанию `on` в Compose; `DOCUMENT_PARSE_CONCURRENCY` задаёт 1–2 одновременно обрабатываемых текстовых фрагмента. PDF/сканы используют текстовую и визуальную модели по [README assistant](../ml/assistant/README.md). Оригиналы остаются приватными, отчёты не заменяют анкету автоматически.

Assistant не публикует бизнес-gRPC в общую сеть: банк использует `unix:/run/smart-credit-assistant/bank/rpc.sock`, клиент — `unix:/run/smart-credit-assistant/client/rpc.sock`. Каждому владельцу монтируется только его каталог. Сам assistant подключён к сети inference для Ollama.

`kafka-topics` создаёт 14 топиков, включая четыре `partner.counteroffer.*`, до старта зависимых workers. Базовый PostgreSQL имеет четыре БД; текущие миграции перечислены в README сервисов.

Для `/client-access` нужен публичный `POST /api/auth/client-handoff`: текущий `client.conf` требует добавить его к auth allowlist при настройке стенда. Банковский `/api/backoffice/agent-representations` маршрутизируется в client-service. Агентские чтения/команды коллекции и связанной заявки также могут принадлежать клиентскому сервису, хотя входят через агентский gateway; сверяйте точные location в конфигурации.

[Публичный стенд](https://212.113.117.16/login) · [Grafana](https://212.113.117.16/grafana/) · [Финальное развёртывание](server/README.final.md) · [Пример PDF-комплекта](../demo/agent-test-data/README.md).
