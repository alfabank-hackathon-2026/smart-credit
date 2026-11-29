# Прежний сервер 185.149.147.246

Эта конфигурация использует Docker Compose в `/opt/smart-credit` и сохраняет БД, ключи JWT, документы, Kafka и Ollama в томах/общем каталоге. Помощник использует Qwen2.5 7B на CPU. Основная актуальная схема развёртывания описана в [инструкции финального стенда](README.final.md).

## GitHub Actions

[Deploy legacy server](../../.github/workflows/deploy.yml) запускается вручную (`workflow_dispatch`) для основной версии проекта, на `ubuntu-latest`. В репозитории нужен Actions secret `SERVER_SSH_KEY`; адрес и закреплённый публичный ключ хоста находятся в workflow. Используйте отдельный ключ деплоя.

Соответствующий `authorized_keys` сервера должен ограничивать ключ через `restrict` и принудительную команду `/usr/bin/python3 /opt/smart-credit/deployer/receive.py`. Приёмник допускает только `deploy <идентификатор Git-ревизии>` с Git-архивом на stdin, без интерактивной оболочки, forwarding или произвольных SSH-команд. Workflow должен быть опубликован в основной конфигурации проекта.

## Последовательность релиза

1. Приёмник ограничивает архив 100 MiB и проверяет вложенную Git-ревизию. Деплой берёт эксклюзивную блокировку и распаковывает релиз с безопасным tar filter.
2. Применяются локальные CPU compatibility patches из `shared/qwen-patches`, если их ещё нет в исходниках. Конфликт останавливает подготовку.
3. Новые значения по умолчанию из `.env.example` дополняют постоянный `runtime.env`; существующие значения имеют приоритет. Проверяются пароли БД/учёток, secure refresh-cookie и `qwen2.5:7b`.
4. Выполняется Compose validation, проверяется минимум 12 ГиБ свободного диска, собираются образы, проверяются Python imports от непривилегированных пользователей образов.
5. Сохраняются три БД (`auth_db`, `client_db`, `bank_db`) с проверкой `pg_restore --list` и runtime-конфигурация; применяются forward migrations.
6. `compose up --wait` переключает сервисы. Зависимости client-service запускают MinIO и одноразовое создание bucket до готовности клиента. Возможен короткий перерыв.
7. Smoke проверяет HTTPS login, роль, protected API, secure/HttpOnly/SameSite refresh-cookie, refresh и logout пяти демо-учёток. Проверяется установленная модель Qwen.
8. Только после проверок обновляются `current` и состояние релиза. Неизменившийся успешный target пропускается; неудачный target удерживается до новой версии или ручного `--retry`.

При ошибке после переключения возвращаются прежние образы. Миграции автоматически не откатываются. Несовместимая схема требует отдельной процедуры; возврат образа её не отменяет. Локальные backup не заменяют внешнюю резервную копию.

## Gateway и агент

Серверный overlay снимает host-публикации client/backoffice Gateway, web, Swagger и базовых HTTP/gRPC-сервисов; внешний edge принимает 80/443 и направляет в web. Gateway-конфиги и web рендерятся в `.server/`, сохраняют HTTPS-заголовки и получают таймауты 95 секунд для долгих ответов помощника.

Базовый Compose теперь содержит также agent-gateway на loopback 8002. Прежний `compose.server.yml` не добавляет контейнер agent-service и не заменяет его upstream `host.docker.internal:8084`. Полная агентская схема, четвёртая БД и наблюдаемость реализованы в `compose.final.yml`; не считайте прежний деплой эквивалентом финального.

При переходе со старого единого `gateway` остановите/удалите его контейнер без удаления томов. Установленные `deploy.py` и `compose.server.yml` обновляются явно в каталоге `deployer`; изменение исходников релиза не меняет их автоматически.

## S3 и сохранность данных

При стандартном `CLIENT_S3_ENDPOINT=http://minio:9000` скрипт генерирует отдельные MinIO credentials в `runtime.env`, только если оба S3-ключа ещё отсутствуют. Уже заданная полная пара сохраняется. Неполная пара и значения из `.env.example` отклоняются; `document-storage-init` создаёт приватный bucket. В текущем Compose используется MinIO из закреплённых исходников. Адрес, bucket, region и ключи задаются `CLIENT_S3_ENDPOINT`, `CLIENT_S3_BUCKET`, `CLIENT_S3_REGION`, `CLIENT_S3_ACCESS_KEY`, `CLIENT_S3_SECRET_KEY`. Для внешнего S3 заранее задайте оба ключа: `CLIENT_S3_ACCESS_KEY` и `CLIENT_S3_SECRET_KEY`. Без них деплой останавливается.

Перенос legacy-файлов выполняется отдельной командой `document-storage migrate` с `CLIENT_DATABASE_URL`, `CLIENT_DOCUMENT_STORAGE_PATH` и S3-настройками. Мигратор сверяет объекты и сохраняет исходные файлы. [Локальная схема и пример](../README.md#хранилища).

Автоматический backup прежнего деплоя сохраняет только три БД и runtime env. Тома `client_s3`, legacy documents и ключ auth в этот backup не включены; обеспечьте отдельное согласованное резервирование объектов и ключей. Не удаляйте тома и не применяйте `down -v` до проверки переноса и восстановления.

## Постоянные файлы и проверка

| Путь | Назначение |
|---|---|
| `/opt/smart-credit/shared/runtime.env` | Конфигурация и пароли, root-only `0600`; не заменять `.env.example` |
| `/opt/smart-credit/shared/access.txt` | Локальные credentials, root-only |
| `/opt/smart-credit/shared/qwen-patches/` | Локальные CPU patches |
| `/opt/smart-credit/current` | Последний проверенный исходный релиз |
| `/opt/smart-credit/compose` | Wrapper с точным набором Compose-файлов релиза |
| `/opt/smart-credit/deploy-state.json` | Версия релиза, статус, backup и результат rollback |
| `/opt/smart-credit/deploy-logs/` | Закрытые журналы, известные секреты редактируются |
| `/opt/smart-credit/backups/` | Резервные копии перед обновлением |
| `/opt/smart-credit/deployer/` | Явно установленные скрипты и overlay |

Серверные учётки: `client@smart-credit.test` — клиент, `analyst@smart-credit.test` — аналитик, `admin@smart-credit.test` — администратор банковского кабинета. Роль `ADMIN` допускается к банковским API вместе с `ANALYST`; отдельного интерфейса администрирования пользователей нет. Учётки `ip@smart-credit.test` и `closing@smart-credit.test` используют клиентский пароль и синтетические компании. Полный агентский стенд использует одну учётку `agent@smart-credit.test`, демопароль `agent`; для него нужен финальный overlay. Обновление не сбрасывает пароли и не перезапускает разрушительную инициализацию сценариев.

Раздел «Попробовать сценарий» использует штатный вход и API подготовки черновика. Нужны серверные учётные записи, опубликованный продукт и подготовленные данные. Агентские сценарии, анализ документов и новые полномочия требуют актуальной конфигурации финального стенда. [Учебные заявки](../../docs/DEMO_JOURNEYS.md).

На сервере, без вывода секретов:

```sh
cat /opt/smart-credit/deploy-state.json
/opt/smart-credit/compose ps
python3 /opt/smart-credit/deployer/smoke.py
systemctl status smart-credit-certificate.timer
```

Локально проверка безопасности архивов и прав:

```sh
python3 -m unittest discover -s deploy/server -p 'test_*.py' -v
```

Обновление сертификатов выполняет существующий `smart-credit-certificate.timer`. SSH-доступ, TLS, постоянные пароли и файлы модели сохраняются между релизами.
