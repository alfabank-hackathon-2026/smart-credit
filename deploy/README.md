# Локальный Compose и gateway

[`docker-compose.yml`](docker-compose.yml) описывает полный демо-стек. `make demo-up` последовательно поднимает Postgres и Kafka, применяет миграции, создаёт локальные учётки, собирает сервисы, загружает демо-данные банка, запускает gateway со Swagger и `web` (кабинет на `http://localhost:3000`). Отдельно `web` можно перезапустить командой `make web-up`.

## Входы

- `client-gateway` — nginx на `127.0.0.1:${CLIENT_GATEWAY_PORT:-8000}`, пропускает `/api/client/*`. Конфигурация: [`nginx/client.conf`](nginx/client.conf). Прежний `GATEWAY_PORT` поддерживается как fallback, если `CLIENT_GATEWAY_PORT` не задан.
- `backoffice-gateway` — отдельный nginx на `127.0.0.1:${BACKOFFICE_GATEWAY_PORT:-8001}`, пропускает `/api/backoffice/*`. Конфигурация: [`nginx/backoffice.conf`](nginx/backoffice.conf).
- Оба Gateway пропускают четыре auth-маршрута (`login`, `refresh`, `logout`, `me`) и `/api/.well-known/jwks.json`. Чужой актор, `/internal/*`, health/readiness сервисов и неизвестные пути возвращают 404. `/gateway/healthz` проверяет сам nginx. JWT, роли и принадлежность данных проверяются backend.
- `swagger-ui` — отдельный контейнер на `127.0.0.1:${SWAGGER_PORT:-8081}`, читает `api/*.yaml` из read-only mount. `make docs-up` запускает его без полного стека.
- `web` — статика и nginx на `127.0.0.1:${WEB_PORT:-3000}`; направляет `/api/backoffice/*` в банковский Gateway, остальные разрешённые API — в клиентский. Прямого обхода Gateway к сервисам нет. Общий origin сохраняет HttpOnly refresh-cookie без CORS. Конфигурация: [`nginx/web.conf`](nginx/web.conf).

Nginx Swagger ([`nginx/swagger.conf`](nginx/swagger.conf)) раздаёт схемы и направляет Try it out через соответствующий Gateway; внутренние пути закрыты и там. `make docs-up` позволяет читать схемы без бизнес-сервисов; для выполнения запросов нужны Gateway и backend.

Swagger открыт отдельно на `http://localhost:8081`, не на `/docs/` Gateway. Банк скачивает документы напрямую из `client-service:8080/internal/client/...` в Compose-сети. На сервере оба Gateway доступны только в Compose-сети; внешний HTTPS edge направляет запросы в web.

При переходе остановите старый сервис `gateway` прежним Compose либо удалите именно его оставшийся контейнер. Он не входит в новый Compose; пока старый контейнер работает, прежние маршруты и порт остаются доступны. Не удаляйте тома. Затем используйте `make gateway-up` и пересоберите web командой `make web-up`.

Порты стенда перечислены в [корневом README](../README.md), их переопределения — в [`.env.example`](../.env.example); `bank-service` (8080), `auth` (8082) и `client-service` (8083) публикуются на фиксированных портах `127.0.0.1`. Ключи и пароли храните только в локальном `.env`.

## Хранилища

Postgres содержит три отдельные БД (`auth_db`, `client_db`, `bank_db`) и роли; первичная инициализация — [`postgres/init-dbs.sh`](postgres/init-dbs.sh). Kafka — один KRaft-брокер с топиками `client.events` и `bank.events`, которые создаёт `make infra-up`. Тома Compose сохраняют Postgres, ключ auth и объекты SeaweedFS после `make infra-down`.

SeaweedFS 4.55 (`object-storage`) хранит оригиналы документов в отдельном закрытом Docker network `documents` и томе `object_storage_data`. Порты хранилища не публикуются. Проверка: `make storage-smoke`. Перенос старого тома и деплой: [руководство](../docs/SEAWEEDFS.md).

## Проверка

```bash
make infra-ps
make gateway-logs
make gateway-smoke-test
make infra-logs
```

`make gateway-smoke-test` поднимает временный стенд без бизнес-БД и проверяет реальные nginx: границы акторов, внутренние маршруты, auth/JWKS, заголовки/cookie и прокси web. После проверки стенд удаляется. Проверка Vite входит в `npm --prefix web test`.

Для проверки обоих nginx после изменения конфигурации — `make gateway-reload`; для остановки контейнеров с сохранением данных — `make infra-down`; `make demo-reset` останавливает стек и удаляет его тома (БД, ключ auth, документы). Исходники бизнес-сервисов и их самостоятельные команды описаны в README соответствующих каталогов.

[Наблюдаемость](observability/README.md) описывает запуск метрик, трейсов, логов и проверку через Grafana.
