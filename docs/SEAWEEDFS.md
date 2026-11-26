# SeaweedFS: документы Smart Credit

Community SeaweedFS 4.55 (Apache-2.0), один узел `weed mini`. Один и тот же Compose локально и на сервере. Синтетические документы; это не HA и не production-хранилище реальных банковских данных. Существующий AWS SDK Go v2 остаётся в client-service. HTTP multipart API и Gateway не меняются. Приватный S3 на `http://object-storage:8333`, отдельная internal Docker network `documents`, порты S3/filer/admin не опубликованы. Том `object_storage_data:/data` сохраняется после `down` и при смене релиза. Mini создаёт bucket и начальные credentials из переменных окружения. Это bootstrap-учётка выделенного хранилища демо, не многопользовательская IAM-модель. Для реального пилота — отдельный ключ с ограничением на bucket, TLS, шифрование диска и резервные копии.

## Локально (macOS/Linux)

Новый стенд: `cp .env.example .env`. При обновлении **не перезаписывать** существующий `.env`: перенести недостающие `CLIENT_S3_*` из `.env.example`. Демо-ключи из примера допустимы только локально. `CLIENT_S3_ENDPOINT=http://object-storage:8333` разрешается внутри Compose, не на хосте.

```sh
make storage-smoke
make demo-up
make storage-logs
```

`storage-smoke` собирает client-service вместе с `/usr/local/bin/storage-maintenance` и проверяет HeadBucket, PUT, GET, SHA-256, анонимный GET (отказ для bundled SeaweedFS), DELETE, отсутствие объекта после удаления. Использует отдельный случайный ключ `_health/…` без данных клиента. Не заменяет полный E2E тест банковского сценария.

## Выделенный сервер

Автодеплой использует прежний `-p smart-credit` и новый Compose. Администратор должен установить актуальный `deploy/server/deploy.py` в `/opt/smart-credit/deployer/deploy.py` до отправки main. Сделать резервную копию старого скрипта; не заменять runtime.env. Ключи S3 при первом деплое генерируются случайно и сохраняются в `/opt/smart-credit/shared/runtime.env` (0600), при повторных используются существующие. Не менять их простым редактированием env после создания хранилища: SeaweedFS bootstrap не является механизмом ротации ключей. Сохранить имя bucket и volume неизменными между релизами. Деплой выполняет storage smoke и блокирует переключение при legacy-строках.

После успешного деплоя:

```sh
/opt/smart-credit/compose ps
/opt/smart-credit/compose logs --tail=100 object-storage
/opt/smart-credit/compose run --rm --no-deps -T --entrypoint /usr/local/bin/storage-maintenance client-service -mode smoke
```

### Переход со старого файлового тома

Если документов нет, шаг не нужен. Если есть, выполнить отдельное окно обслуживания **до открытия нового стенда**. Автодеплой с legacy-строками намеренно остановится; в логах указана проверка. Использовать Compose wrapper именно подготовленного нового релиза (`/opt/smart-credit/releases/<новый-релиз>/.server/compose`), где собран новый client-service и применена миграция 00008; не wrapper старого `current`. Локально вместо `"$C"` ниже используйте `docker compose --env-file .env -f deploy/docker-compose.yml`.

1. Остановить всех писателей документов (включая client-service и его worker), закрыть доступ пользователей на время операции. Сохранить резервную копию БД и старого тома. Убедиться, что миграция 00008 применена. Если локально — `make client-db-up` и сборка `client-service` до выполнения команд. Не запускать автоматический деплой параллельно.
2. Уточнить настоящее имя старого volume (на сервере ожидается `smart-credit_client_documents`, локально зависит от имени Compose project). Не создавать новый пустой том вместо существующего.

```sh
C="/opt/smart-credit/releases/REPLACE_WITH_RELEASE_NAME/.server/compose"
"$C" stop client-service
"$C" up -d --wait object-storage
# Указать реальное имя старого тома после docker volume inspect.
LEGACY_VOLUME=smart-credit_client_documents
docker volume inspect "$LEGACY_VOLUME" >/dev/null
```

3. Проверить исходники, затем перенести и перепроверить SHA-256 каждого объекта. Монтирование read-only, только в одноразовый контейнер (никогда в runtime). Для чтения старых файлов использовать UID штатного пользователя; если права не позволяют, согласовать read-only доступ у администратора.

```sh
"$C" run --rm --no-deps -T -v "$LEGACY_VOLUME:/legacy:ro" \
  -e CLIENT_DOCUMENT_STORAGE_PATH=/legacy \
  --entrypoint /usr/local/bin/storage-maintenance client-service -mode migrate
"$C" run --rm --no-deps -T -v "$LEGACY_VOLUME:/legacy:ro" \
  -e CLIENT_DOCUMENT_STORAGE_PATH=/legacy \
  --entrypoint /usr/local/bin/storage-maintenance client-service -mode migrate -apply
"$C" run --rm --no-deps -T --entrypoint /usr/local/bin/storage-maintenance client-service -mode legacy-check
```

4. Повторить автодеплой с `--retry` по штатной процедуре администратора (или локально `make demo-up`), не запускать старый файловый client-service после переноса. Проверить загрузку, скачивание банком, удаление черновика и перезапуск. Старый volume оставить до проверки и резервного копирования. Не выполнять `down -v`, `make demo-reset` или откат на старый disk-based сервис: автоматический rollback образов не переносит документы обратно и не откатывает БД.

## Очистка сирот

Обычный worker обрабатывает очередь удаления. Отдельный offline reconcile требует остановки всех писателей, делает dry run по умолчанию. Прежде чем применять, проверить список и наличие резервных копий. Не запускать автоматический destructive reconcile по расписанию на работающем сервисе.

```sh
/opt/smart-credit/compose stop client-service
/opt/smart-credit/compose run --rm --no-deps -T --entrypoint /usr/local/bin/storage-maintenance client-service -mode reconcile
# Только после проверки: повторить с -apply
/opt/smart-credit/compose up -d --wait client-service
```

## Проверка после запуска

- Загрузить синтетический PDF/CSV/TXT через клиентское приложение, проверить получение оригинала через банк.
- Проверить отказ на файле >5 MiB и запрет доступа чужой роли.
- Остановить `object-storage`, проверить ошибку загрузки/чтения без локального fallback, затем запустить его и повторить. Убедиться в сохранении ранее загруженного файла.
- Удалить черновик, проверить выполнение очереди удаления после восстановления S3.
- Согласованно резервировать БД и том SeaweedFS при остановленных писателях; штатный pg_dump не копирует объекты. Проверить восстановление отдельно.

Адаптер сохраняет совместимость с другими S3 endpoint через `CLIENT_S3_*`; переход на внешнее хранилище требует отдельной настройки bucket/IAM/TLS и переноса объектов. Базовый Compose намеренно рассчитан на локальный SeaweedFS; внешняя инфраструктура не проверена.

Источники: [SeaweedFS Quick Start](https://github.com/seaweedfs/seaweedfs/wiki/Quick-Start-with-weed-mini), [release 4.55](https://github.com/seaweedfs/seaweedfs/releases/tag/4.55), [entrypoint 4.55](https://github.com/seaweedfs/seaweedfs/blob/4.55/docker/entrypoint.sh), [AWS checksum](https://docs.aws.amazon.com/AmazonS3/latest/userguide/checking-object-integrity-upload.html). Исходное исследование: [S3_RESEARCH.md](S3_RESEARCH.md).
