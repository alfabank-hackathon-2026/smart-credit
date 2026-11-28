# Финальный стенд Smart Credit

Публичный вход в решение: **[https://212.113.117.16/login](https://212.113.117.16/login)**.
На работающем стенде одна агентская учётка: `agent@smart-credit.test`,
демопароль — `agent`. Подготовка учётки при первом развёртывании описана ниже.

Первый запуск использует отдельный Compose-проект `smart-credit-final` и каталог `/opt/smart-credit-final`. Внутренний HTTPS-вход слушает `127.0.0.1:8443`, Grafana — `127.0.0.1:3001`. Публичный HTTPS-прокси сервера обслуживает маршрут `/grafana/`; Grafana доступна по [https://212.113.117.16/grafana/](https://212.113.117.16/grafana/). Авторизация Grafana сохранена, регистрация и анонимный доступ выключены. Прямой порт 3001 остаётся закрытым снаружи.

Путь `/grafana/` предусмотрен в `edge.final.conf`, Grafana формирует ссылки с этим префиксом. На работающем сервере отдельный контейнер `smart-credit-final-public-edge-1` направляет основные запросы прямо в `web`, поэтому маршрут также настроен в `shared/public-edge/tls/https.conf`, а WebSocket map — в `shared/public-edge/nginx.conf`. Изменение только внутреннего edge в такой топологии не публикует Grafana. Для другого домена задайте `OBS_GRAFANA_ROOT_URL=https://домен/grafana/` в серверном runtime.env. При обновлении уже установленного сервера перенесите новый `compose.final.yml` в deployer и обновите `shared/edge.final.conf`: bootstrap не перезаписывает существующий shared-файл. Проверьте `nginx -t`, пересоздайте только Grafana и перечитайте конфигурацию edge.

Проверка публичного входа без учётных данных:

```sh
python3 scripts/grafana_public_smoke.py --url https://212.113.117.16/grafana/
```

Если используется существующий самоподписанный сертификат демо, для этой проверки добавьте `--insecure`. Проверяются health, login, JavaScript через подпапку и 401 при запросе списка дашбордов без входа. Настройки подпапки соответствуют [официальному руководству Grafana](https://grafana.com/tutorials/run-grafana-behind-a-proxy/).

## Первый релиз

На сервере нужны Linux, рабочий Docker Engine с Compose 2.24.4 или новее и Buildx, Git, OpenSSL, Python с `tarfile.data_filter` и `flock`. Скрипт проверяет команды и выводит параметры CPU, памяти и диска. Деплой требует минимум 12 ГиБ свободного места до сборки. Для сборки и скачивания образов и модели серверу нужен исходящий интернет. [Установка Docker Engine](https://docs.docker.com/engine/install/)

Из корня локального репозитория запустите команду со своим путём к SSH-ключу. При первом подключении сверьте отпечаток хоста с выданным организаторами.

```sh
bash deploy/server/publish-final.sh root@212.113.117.16 /путь/к/ssh-ключу
```

На чистом Ubuntu или Debian добавьте `--install-docker` перед SSH-адресом. Скрипт установит Docker Engine, Compose и Buildx из официального APT-репозитория Docker и продолжит деплой. [Docker для Ubuntu](https://docs.docker.com/engine/install/ubuntu/) · [Docker для Debian](https://docs.docker.com/engine/install/debian/)

Команда использует одно SSH-соединение для проверки сервера, загрузки и запуска. Она передаёт содержимое текущего коммита `HEAD` через `git archive` и отдельно копирует файлы развёртывания из `deploy/server`. Сервер генерирует пароли в `/opt/smart-credit-final/shared/runtime.env` с правами `0600` и создаёт ключ подписи JWT. После запуска Postgres, Kafka и Ollama скрипт создаёт топики, скачивает `qwen2.5:7b`, применяет миграции четырёх БД, загружает синтетические данные и поднимает приложение с наблюдаемостью. Перед активацией он проверяет готовность контейнеров, наличие модели и вход в кабинет с клиентскими и банковскими учётками.

Перед каждым обновлением скрипт сохраняет четыре БД (`auth_db`, `client_db`, `bank_db`, `agent_db`), ключ auth, сервисную identity агента, legacy-каталог документов и runtime-конфигурацию. При первом запуске backup создаётся после успешной проверки. Объекты нового S3-тома `client_s3` этим кодом не архивируются: для них требуется отдельное резервирование вместе с метаданными БД. При повторной отправке той же версии успешный релиз пропускается. При ошибке после переключения скрипт возвращает прежние контейнеры. Миграции уже применены к базе, поэтому изменение с несовместимой схемой требует отдельной процедуры. Локальные копии хранятся в `backups/`, журналы релизов — в `deploy-logs/`.

## Автодеплой из GitHub

Workflow [Deploy final server](../../.github/workflows/deploy-final.yml) работает на self-hosted runner с меткой `smart-credit-ci` на VPS. Он запускается вручную из `main` или после успешного push CI при `FINAL_DEPLOY_ENABLED=true`. `workflow_run` отслеживает Agent service CI, Assistant, Auth service, Bank service CI, Client service, Scoring и Web. Параллельные деплои сериализованы (`cancel-in-progress=false`), лимит job — 65 минут.

Workflow передаёт идентификатор релиза и короткоживущий `github.token` через stdin команде `sudo -n /usr/local/sbin/smart-credit-deploy-main`. SSH secret `FINAL_DEPLOY_SSH_KEY`, known_hosts-переменная и GitHub environment не используются текущим workflow. Ручная публикация по SSH остаётся отдельной процедурой первого запуска и обновления установленных файлов.

На сервере необходимо отдельно установить [deploy-main.py](deploy-main.py) как root-owned исполняемый `/usr/local/sbin/smart-credit-deploy-main`, [receive.py](receive.py) как `/opt/smart-credit-final/deployer/receive.py` и настроить право пользователя runner запускать через sudo только этот entrypoint без пароля. `publish-final.sh` эти два файла и runner/sudoers не устанавливает. Пользователь runner не должен иметь права менять root-owned entrypoint и каталог deployer. CI проверяет rootless Docker; привилегированный deploy entrypoint работает с серверным окружением отдельно.

`deploy-main.py` проверяет текущую ревизию `main`, смотрит последние push-запуски семи известных CI workflow для этой ревизии и требует хотя бы один найденный запуск и успех каждого найденного workflow. Из-за path filters не требуется, чтобы все семь присутствовали для каждого коммита. При незавершённых/неуспешных проверках или более 100 запусках скрипт заканчивает работу без деплоя. Успех самого deploy job поэтому нужно сопоставлять с фактическим статусом и активной версией в `deploy-state.json`.

После проверок скрипт скачивает только текущий `main`, повторно сверяет ревизию, создаёт Git-архив и вызывает локальный приёмник `receive.py --final`. Токен не сохраняется в runtime.env. Уже активный healthy релиз пропускается. Автодеплой разрешается переменной репозитория `FINAL_DEPLOY_ENABLED=true` после успешного ручного запуска workflow и проверки фактического статуса.

Установленные `deployer/deploy.py`, `smoke.py`, `compose.server.yml`, `compose.final.yml`, `ops.Dockerfile` обновляйте через `publish-final.sh`, а `receive.py`/`deploy-main.py` — отдельно административно. Исходники приложения и конфиги наблюдаемости берутся из архива релиза, серверные overlays — из `deployer`. Одного изменения `compose.final.yml` в Git недостаточно.

## Сеть, хранилища и наблюдаемость

Порядок объединения: `deploy/docker-compose.yml`, `deploy/compose.observability.yml`, установленный `compose.server.yml`, установленный `compose.final.yml`. Пользуйтесь `/opt/smart-credit-final/compose`: он фиксирует проект, env, релиз и overlays. `compose.final.yml` запускает agent-service на внутреннем `8084`, заменяет upstream agent-gateway и подключает публичный/приватный ключ делегирования из `shared/agent-identity`.

Клиентский и банковский Gateway, web, auth/client/bank и бизнес-gRPC доступны в Compose-сети. Agent Gateway сохраняет публикацию `127.0.0.1:${AGENT_GATEWAY_PORT:-8002}` базового Compose; это не внешний edge. HTTPS edge опубликован только на `127.0.0.1:8443`. UI наблюдаемости доступны на loopback: Grafana 3001, Prometheus 9090, Alertmanager 9093, Jaeger 16686 (переопределяются `OBS_*_PORT`). OTLP, Loki и MinIO наружу не публикуются.

Сохраняются Postgres, Kafka, auth keys, legacy documents, S3, Ollama и данные наблюдаемости. MinIO хранит приватные оригиналы документов; при обновлении bucket создаётся init-сервисом. Для стандартного `CLIENT_S3_ENDPOINT=http://minio:9000` S3-ключи генерируются в `shared/runtime.env`, если оба отсутствуют. Полная заданная пара сохраняется; неполная пара и ключи из `.env.example` отклоняются. Для внешнего endpoint заранее задайте `CLIENT_S3_ACCESS_KEY` и `CLIENT_S3_SECRET_KEY`: без явной пары деплой останавливается. Остальные параметры — `CLIENT_S3_BUCKET` и `CLIENT_S3_REGION`. Автоматический backup не включает объекты `client_s3`; их нужно резервировать отдельно согласованно с БД. [Хранилища и миграция](../README.md#хранилища).

Агент получает OTLP-конфигурацию, а Collector объединяет `collector.yml` и `collector.agent.yml` для readyz-пробы. Версия телеметрии равна release tag, окружение — `final`, доля трейсов по умолчанию 0.1. [Дашборды, алерты и ограничения](../observability/README.md).

## Проверка через SSH-туннель

```sh
ssh -i /путь/к/ssh-ключу -o ExitOnForwardFailure=yes -N \
  -L 8443:127.0.0.1:8443 -L 3001:127.0.0.1:3001 root@212.113.117.16
```

Страница входа откроется на [localhost:8443/login](https://localhost:8443/login), Grafana — на [localhost:3001](http://localhost:3001). Кабинет предъявляет локальный сертификат. Публичную часть можно получить с сервера командой ниже и использовать для проверки TLS с `curl`. Для входа возьмите пароль своей демо-роли из `runtime.env` в личной SSH-сессии и передавайте его через согласованный закрытый канал.

```sh
ssh -i /путь/к/ssh-ключу root@212.113.117.16 \
  'cat /opt/smart-credit-final/shared/tls/cert.pem' > smart-credit-local.crt
curl --cacert smart-credit-local.crt -fsS https://localhost:8443/healthz
```

На сервере состояние релиза и контейнеров можно проверить так:

```sh
/opt/smart-credit-final/compose ps
python3 -c 'import json; s=json.load(open("/opt/smart-credit-final/deploy-state.json")); print(s["status"], s.get("log"))'
```

Для повторного auth-smoke на сервере:

```sh
DEPLOY_ROOT=/opt/smart-credit-final PUBLIC_URL=https://localhost:8443 \
  PUBLIC_CA_FILE=/opt/smart-credit-final/shared/tls/cert.pem \
  python3 /opt/smart-credit-final/deployer/smoke.py
```

Этот smoke проверяет пять клиентских/банковских сессий, HTML кабинета и ответ 401 агентского API без токена. Он не проверяет авторизованный бизнес-путь агента. Первый релиз через ops создаёт базовые клиентские и банковские учётки и данные банка. Для нового стенда отдельно подготовьте учётку `agent@smart-credit.test` с демопаролем `agent` и привязку к агентству по [README agent-service](../../services/agent-service/README.md): ops не передаёт пароль агента автоматически. На работающем публичном стенде эта учётка уже подготовлена. Также проверьте `CLIENT_LOAN_EVENTS_ENABLED=true` и `BANK_LOAN_EVENTS_ENABLED=true` в runtime: финальный overlay не включает эти флаги автоматически, а исходные defaults равны false.

Серверные роли: клиент подаёт и подписывает заявку; агент сопровождает клиента в пределах выданного доступа; аналитик рассматривает дело и публикует решение. Администратор `admin@smart-credit.test` имеет роль `ADMIN` и доступ к банковскому кабинету и API вместе с аналитиком; отдельного интерфейса управления пользователями нет. Клиентские и банковские пароли берите из `runtime.env`, агентский демопароль — `agent`.

Для показа без серверных учётных данных выберите готовый сценарий в «Попробовать сценарий» на `/login`. Он включает браузерный mock server, хранит данные в `localStorage` и позволяет переключать участников одного примера. Коллега в сценарии «Передача дела коллеге» — участник мока, отдельная серверная учётка для него не нужна. Эти сценарии не проверяют API, Kafka, S3, Ollama и серверную авторизацию; для приёмки интеграций используйте обычный вход.

Для приёмки создайте тестовое сопровождение и войдите клиентом в другом браузере.
Запрос должен появиться в разделе «Сопровождение». Примите назначение под агентом,
подтвердите его рекомендацию или пакет под клиентом и отправьте заявку в банк.
Новые условные монеты не начисляются: `/agent/coins` показывает исторический
журнал. Для текущих расчётов проверьте партнёрский сценарий выдачи и рублёвый
кошелёк по [workflow агента](../../docs/AGENT_WORKFLOW.md); история монет и
денежные комиссии — разные механизмы.

Перед выдачей стенда жюри согласуйте домен или закрытую сеть, установите доверенный TLS-сертификат для выбранного адреса и повторите проверки через этот адрес.


## Проверка доступности Grafana

Финальный деплой включает `deploy/compose.observability.yml`. Прямой порт
`127.0.0.1:${OBS_GRAFANA_PORT:-3001}:3000` доступен только на сервере или через
SSH-туннель; внешний вход работает через HTTPS-прокси по `/grafana/`.

На сервере проверьте контейнер и health с настроенным префиксом:

```sh
/opt/smart-credit-final/compose ps grafana
curl -fsS http://127.0.0.1:3001/grafana/api/health
```

Если локальный health отвечает, а публичный URL — нет, проверьте маршрут
`/grafana/` в реально обслуживающем порт 443 прокси, `GF_SERVER_ROOT_URL` и
`GF_SERVER_SERVE_FROM_SUB_PATH`. Страница приложения по этому пути означает,
что запрос попал в общий `location /`, а не в Grafana. При недоступном
локальном health проверьте `compose logs --tail=100 grafana`.
Обновление репозитория само по себе не меняет установленные файлы deployer
и shared-конфигурацию публичного edge; порядок обновления приведён выше.
