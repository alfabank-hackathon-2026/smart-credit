# Хранение документов в приватном S3/MinIO: исследование и рекомендации

Дата: 26.11.2026. Область: `client-service` (загрузка/выдача оригиналов), `bank-service` (внутреннее чтение), инфраструктура Compose.
Статус: исследование, код не реализован. Все существенные утверждения снабжены ссылкой на источник; вторичные источники помечены явно.

---

## 1. Контекст и требования

Требования к хранилищу зафиксированы в [TZ_Pravki.md §8](../TZ_Pravki.md) [1]. Кратко, с привязкой к текущему коду репозитория:

| Требование ТЗ §8 | Текущее состояние в репозитории |
|---|---|
| Контракт загрузки — multipart, скачивания — авторизованный поток байтов; presigned-потоков нет | `POST /applications/{id}/documents` (`api/client.yaml`), выдача `GET /internal/client/.../content`; presigned не используется |
| `client-service` пишет/читает через S3-совместимый adapter, локальный fallback запрещён | `Repository.storageDir` пишет в volume `CLIENT_DOCUMENT_STORAGE_PATH=.data/client-documents` (`internal/repository/application/document.go`, `repo.go`) |
| Нет временных файлов: потоковый reader + ограниченный буфер | oapi-codegen отдаёт `*multipart.Reader`, `parseMultipart` читает `io.ReadAll(io.LimitReader(part, MaxDocumentSize+1))` — временных файлов нет, буфер ограничен |
| `object_key` генерирует backend, не из имени файла | ключ уже генерируется как `{application_id}/{document_id}`, имя файла хранится отдельно — хорошая основа |
| В БД bucket/key, SHA-256, MIME, размер, связь с заявкой/организацией | есть `storage_key`, `sha256`, `size_bytes`, `application_id`; нет `bucket`, `object_key`, `content_type`; организация выводится через `applications.org_id` |
| В публичных API/Kafka — только `DocumentMetadata` без bucket/key | `DocumentMetadata` в [api/common.yaml](../api/common.yaml) уже без ключей; нужно не добавить их в JSON при передаче в Kafka |
| Метаданные публикуются только после успешной загрузки | отдельной публикации при загрузке нет: `documentMetadataProto` собирается из строк БД при submit заявки (`submit.go`). После перехода на S3 порядок «сначала подтверждённая запись объекта, затем строка БД, затем событие» сохраняется |
| Ошибка БД → компенсация удалением объекта; сирот чистит задача | есть `defer os.Remove` и worker `documentcleanup` (удаляет каталог черновика целиком) |
| Удаление черновика атомарно помечает документы, worker идемпотентно удаляет с повторами | `deleted_drafts` + worker без счётчика попыток и backoff |
| Банк читает через внутренний GET; gateway не публикует `/internal` | реализовано: `GET /internal/client/.../content`, `deny-prefixes: [/internal/, ...]` |
| Недоступность S3 → 503, без локального сохранения и потери метаданных | нет классификации ошибок хранилища |
| Существующие файлы переносятся отдельной проверяемой миграцией со сверкой размера/SHA-256 | нет |

Ключевой вывод: контракты и большая часть потока уже совместимы с требованием. Работа — это замена `os`-реализации на S3-adapter, добавление полей БД, очереди удаления и миграции, а не переделка API.

---

## 2. Рекомендации

### 2.1. Выбор Go-клиента: `aws-sdk-go-v2/service/s3` против `minio-go/v7`

**Рекомендация: `github.com/aws/aws-sdk-go-v2/service/s3` + `config.LoadDefaultConfig` со статическими кредами из env.**

Почему:

1. Клиент официальный и поддерживает ровно тот набор, который нужен: произвольный `BaseEndpoint`, принудительный path-style (`UsePathStyle`), настраиваемые retry/timeout, отмена по `context.Context` [2][3]. Опция `UsePathStyle` документирована явно: по умолчанию SDK использует virtual-hosted addressing (`BUCKET.s3.amazonaws.com/KEY`), а path-style — `s3.amazonaws.com/BUCKET/KEY` [2].
2. `PutObject` принимает `Body io.Reader` и **необязательный** `ContentLength *int64` [3]; это позволяет отдать и буфер в памяти, и поток.
3. `minio-go/v7` тоже полностью рабочий вариант: `PutObject(ctx, bucket, object, reader, size, opts)` c `size = -1` для потока неизвестной длины [11][12]. Но:
   - при `size < 0` клиент делает multipart-загрузку, буферизуя части в памяти, и в документации прямо предупреждает: «Passing down '-1' will use memory … pass the size always» [11];
   - поддержка checksum требует клиента, созданного с `TrailingHeaders: true`, и недоступна при V2-подписи и на GCS-эндпоинтах [11];
   - клиент по умолчанию добавляет CRC32C-чексумму, если сервер объявил поддержку trailing headers [11] — то есть поведение тоже зависит от возможностей конкретного S3.
4. Для задачи организаторы выдают «S3-совместимое хранилище», вероятно AWS-совместимое; официальный SDK даёт меньше сюрпризов при переходе на SSE-KMS, Object Lock, versioning.

Компромиссы и ограничения, которые нужно закрыть конфигурацией:

- **Path-style обязателен для MinIO и большинства приватных endpoint'ов**: без него SDK пойдёт на `bucket.host`, что не резолвится. Включать по env, значение по умолчанию — `true` для локального окружения.
- **Отключение проверки TLS** в SDK не является отдельной опцией: это делается только подменой `HTTPClient`/`http.Transport` с `TLSClientConfig.InsecureSkipVerify` [29]. Допустимо лишь для локального MinIO по `http://` или самоподписанного сертификата, включается отдельным env-флагом, логируется на старте и запрещено в реквизитах таска. Практичнее для локального окружения использовать обычный `http://`, а не отключать проверку TLS.
- **Креды**: `config.LoadDefaultConfig` по умолчанию читает цепочку (`AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, файлы, роли) [14]. В репозитории конфигурация задаётся через `cleanenv` и префикс `CLIENT_`; явная статическая пара из env + `credentials.NewStaticCredentialsProvider` проще для Compose и не тянет домашние файлы разработчика. Секреты не коммитим.

### 2.2. Потоковая загрузка без временных файлов

**Рекомендация: один проход — чтение part в ограниченный буфер (≤ 5 MiB + 1 байт), SHA-256 и MIME считаются по этому же буферу, затем `PutObject` с `ContentLength = int64(len(buf))` и `bytes.NewReader(buf)`.**

Обоснование:

1. `multipart.Reader` — потоковый API; `Request.ParseMultipartForm` разбирает тело целиком и **складывает остаток на диск во временные файлы**, поэтому его использовать нельзя [17]. Текущий код уже идёт через `*multipart.Reader` — это надо сохранить.
2. `ContentLength` в `PutObject` документирован как «Size of the body in bytes. This parameter is useful when the size of the body cannot be determined automatically» [3][4]. Если длина неизвестна и тело не `io.Seeker`, SDK не может проставить `Content-Length`; в трекере SDK это описано как причина 5xx при потоковых операциях [27] (вторичный источник — issue-трекер, ответ мейнтейнера). Избегать этого просто: у нас всё равно есть лимит 5 MiB, значит длина всегда известна.
3. При известной длине `PutObject` — это одиночный `PUT` (S3 принимает до 5 GB за один запрос [5]); multipart-загрузка не нужна, а значит нет ни `AbortMultipartUpload`, ни «осиротевших» частей.
4. Буфер в памяти ≤ 5 MiB на один параллельный запрос — приемлемая цена. Ограничить число одновременных загрузок на инстанс (семафор/`MaxConns`) и держать `CLIENT_DOCUMENT_MAX_BYTES` в конфиге.
5. **Не читать дважды**: SHA-256 считается по тем же байтам, что уйдут в S3. Либо `h := sha256.New(); io.Copy(h, io.TeeReader(part, &buf))` [22], либо (проще, так как буфер и так в памяти) прочитать в `buf`, затем `h.Write(buf)`. Второй проход по S3-объекту для проверки хеша — только в миграции и в фоновом scrub, не в горячем пути.
6. Буферизованное тело — `io.Seeker`, поэтому SDK может перемотать его при retry. С `io.Pipe` (вариант для будущего увеличения лимита) ретрай потребовал бы повторного чтения исходного запроса, которого уже нет.

Псевдокод (один проход, без временных файлов):

```
part := nextPart("file")
buf := make([]byte, 0, min(partSizeHint, maxBytes))
limited := io.LimitReader(part, maxBytes+1)
buf, err = io.ReadAll(limited)              // ≤ maxBytes+1
if len(buf) > maxBytes { return ErrTooLarge }
shaHex := hex(sha256(buf))
mime := detectMIME(buf)                     // первые N байт
validate(mime, ext, buf)                    // allowlist
put(ctx, key, bytes.NewReader(buf), len(buf), mime, base64(sha256(buf)))
```

### 2.3. Контроль целостности

**Рекомендация: SHA-256 считает сервис, он же уходит в S3 как `x-amz-checksum-sha256` (base64), а в БД хранится hex. ETag никогда не используется как хеш документа.**

Что важно из первоисточников:

- S3 поддерживает алгоритмы `CRC64NVME`, `CRC32`, `CRC32C`, `SHA1`, `SHA256`, `MD5` и другие; при несовпадении присланного и вычисленного значения запрос отклоняется с `BadDigest` [5].
- `PutObject` (одиночный PUT) всегда даёт **full-object** checksum, тип указывать не нужно [5].
- Для `SHA256` в multipart доступен только composite-тип, full-object — нет [5]. Нам это неважно: у нас всегда одиночный PUT.
- `Content-MD5` — base64 от MD5 по RFC 1864; S3 сравнивает и отклоняет при несовпадении [4][21]. Это самый совместимый со сторонними S3 вариант, но MD5 слабее и не заменяет SHA-256 в БД.
- **ETag ≠ SHA-256.** ETag равен MD5 только для объектов, созданных `PutObject`/`PostObject`/`CopyObject` и не зашифрованных SSE-C/SSE-KMS; для multipart ETag — MD5 от конкатенации MD5 частей с суффиксом `-N`; для SSE-KMS/SSE-C это вообще не MD5 [5]. Поэтому сверять `sha256` в БД с ETag нельзя — это классическая ошибка.
- `x-amz-sdk-checksum-algorithm` — заголовок «для SDK»; при работе через REST рекомендуют algorithm-specific заголовок (`x-amz-checksum-sha256`) [5]. Практический вывод: **задавать `ChecksumSHA256` (готовое base64-значение), а не `ChecksumAlgorithm`**, чтобы SDK не переключался на trailing/`aws-chunked`-режим, который поддерживают не все S3-совместимые серверы. Trailing-checksum требует `Content-Encoding: aws-chunked`, `x-amz-decoded-content-length`, `x-amz-trailer` [5] — лишняя поверхность отказа для произвольного endpoint'а.
- Одного явного `ChecksumSHA256` недостаточно, чтобы SDK не добавил свою: с января 2025 Go SDK v2 по умолчанию считает CRC32 для `PutObject` [31]. Поэтому параллельно выставляем `RequestChecksumCalculation=when_required` [16]; иначе на стороннем S3 возможны 400 из-за неподдерживаемого `x-amz-checksum-crc32`.
- MinIO: собственный Go-клиент по умолчанию включает CRC32C, если сервер поддерживает trailing headers [11], а `mc put --checksum` документирован как требующий поддержки trailing headers на сервере (документация MinIO AIStor) [28]. Это указывает на поддержку в экосистеме MinIO, но **наличие поддержки на конкретном выданном S3 — и в MinIO CE — нужно проверять пробой на старте**, а не предполагать.
- Если хранилище не принимает `x-amz-checksum-sha256` (400/`InvalidRequest`/`NotImplemented`), стратегия деградации: (1) `Content-MD5`; (2) checksum не отправлять, но сразу после `PutObject` сделать `HeadObject` и сверить `ContentLength` и `ChecksumSHA256`, если сервер его вернул; (3) для миграции и фонового scrub — `GetObject` с пересчётом SHA-256. Ни в одном из вариантов SHA-256 в БД не перестаёт быть обязательным.

Дополнительно: не отправлять одновременно `ContentMD5` и `x-amz-checksum-sha256` без необходимости — лишний риск несовместимости с конкретным S3; по умолчанию только SHA-256, MD5 — как fallback-режим конфигурации.

### 2.4. Дизайн ключей, приватность, шифрование, версионирование, lifecycle

**Ключ:**

```
org/{org_id}/applications/{application_id}/documents/{document_id}
```

- `document_id` — UUID; `org_id`/`application_id` — тоже UUID. В ключе только `[0-9a-f-]` и `/`-разделители, то есть безопасные символы из рекомендаций AWS по именам ключей; там же — предупреждение избегать `.`/`..`-сегментов, пробелов, `#`, `?`, `%` и не-ASCII [7].
- Имя файла в ключ **не входит**. Оно хранится в БД и используется только для `Content-Disposition` при выдаче. Это снимает: коллизии, path traversal, утечку ПДн через листинг бакета, проблемы с кириллицей и длиной ключа (лимит 1024 байта UTF-8) [7].
- Ключ неизменяем и никогда не переиспользуется. Это важное свойство для идемпотентного удаления (см. 2.5): удаление по точному ключу не может задеть новый документ.
- `org/`-префикс даёт возможность per-tenant политик, инвентаризации и (при необходимости) отдельных lifecycle-правил.

**Приватность:**

- Bucket приватный; включить все четыре настройки Block Public Access (`BlockPublicAcls`, `IgnorePublicAcls`, `BlockPublicPolicy`, `RestrictPublicBuckets`). AWS рекомендует включать все четыре на уровне аккаунта и бакета; настройки перекрывают политики и ACL [8].
- ACL не использовать: `PutObject` без `ACL`, Object Ownership = bucket owner enforced (ACL отключены) [4].
- Политика IAM/бакета — минимальная: `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject` на префикс `org/*`; `s3:ListBucket` нужен worker'у сверки (и он же меняет поведение 403/404 для отсутствующих ключей — см. п. 4.10).
- Приватность не должна зависеть от сетевой изоляции: даже внутри VPC бакет закрыт.

**Шифрование:**

- По умолчанию S3 шифрует объекты SSE-S3; можно указать SSE-KMS (`aws:kms` + ключ) [4]. Для ПДн клиентов рекомендую **SSE-KMS с ключом организаторов, если он выдан**, иначе SSE-S3 (bucket default encryption). Важно: при SSE-KMS ETag перестаёт быть MD5 [5] — ещё одна причина не смотреть на ETag.
- `x-amz-server-side-encryption` в запросе не задавать, если настроено default encryption бакета: так меньше расхождений между окружениями.

**Версионирование (компромисс, требует решения):**

- Плюс: защита от случайного `DeleteObject`/перезаписи — удаление лишь ставит delete marker, объект восстановим [6][25].
- Минус: «удалённые» ПДн физически остаются, а worker, считающий, что объект удалён, ошибается; для запросов на удаление данных это плохо. Плюс стоимость хранения неактуальных версий.
- Рекомендация: **версионирование выключено** для бакета документов (ключи неизменяемы, перезаписи не бывает), а защита от случайного удаления обеспечивается состоянием в БД и правом `s3:DeleteObject` только у сервисной роли. Если организаторы включают versioning принудительно — worker должен удалять и версии (`DeleteObject` с `versionId`, право `s3:DeleteObjectVersion`), иначе «удаление» не удаляет [6], а lifecycle должен истекать noncurrent-версии.

**Lifecycle:**

- Правило `AbortIncompleteMultipartUpload` через 1 день — защита на будущее, если лимит вырастет и появится multipart; сейчас не срабатывает.
- Правило `Expiration` для технического префикса (например, `tmp/`), если он появится, — через 1 день. Lifecycle удаляет по префиксу и возрасту и **не знает состояния БД**, поэтому для основных объектов `org/...` expiration-правило использовать нельзя: оно удалит и нужные документы. Lifecycle применяется к новым и существующим объектам сразу после добавления правила [9].
- Отдельно: lifecycle нельзя использовать как «уборщик сирот» — он не умеет «удалить только те, которых нет в БД».

### 2.5. Компенсация, сироты и удаление

**Порядок загрузки (важно: объект раньше БД, но в БД — только после подтверждённой записи объекта):**

1. Валидация (размер, MIME, SHA-256) — до любого I/O в S3.
2. `PutObject` с `ChecksumSHA256`. Ошибка → 503 (`ErrUnavailable`) или 502 (`ErrRejected`), в БД ничего не записано.
3. В одной транзакции: `INSERT` документа (`bucket`, `object_key`, `sha256`, `size_bytes`, `content_type`, `upload_state='CONFIRMED'`) + обновление версии заявки + запись idempotency-ответа + outbox-событие (если метаданные публикуются).
4. `COMMIT` не удался → компенсация: `DeleteObject` с ограниченным числом попыток; если удаление не удалось — поставить задачу в очередь удаления **вне упавшей транзакции** и вернуть 5xx. Метаданные в API/Kafka не публикуются, пока `COMMIT` не прошёл.

Почему delete-on-error недостаточно: процесс может умереть между `PutObject` и `COMMIT`, `DeleteObject` может упасть, сеть может отвалиться. Нужны два независимых механизма:

- **Очередь удаления** (`document_delete_jobs`): ключ, bucket, причина, `attempts`, `next_attempt_at`, `last_error`, `completed_at`. Worker берёт `FOR UPDATE SKIP LOCKED`, вызывает `DeleteObject`, при ошибке увеличивает `attempts` и откладывает с экспоненциальным backoff и jitter; после N попыток — статус `FAILED` + алерт (не бесконечный цикл).
- **Сверка (reconciliation)** — редкая операция/ручная команда: `ListObjectsV2` по префиксу `org/{org}/applications/{app}/` [24] и сравнение с БД. Удаляет только объекты, для которых в БД нет строки и которые старше grace-периода (например, 24 ч), чтобы не удалить объект, загруженный секунду назад параллельным запросом, ещё не закоммитившим строку. Это ключевая защита от гонки «upload и reconcile одновременно».
- **Soft delete в БД**: `documents.deleted_at` + `upload_state='DELETE_PENDING'`. Worker удаляет объект только для строк в этом состоянии. Пока строка `CONFIRMED`, объект не удаляется ни при каких обстоятельствах. Повторное удаление идемпотентно: после успешного `DeleteObject` строка помечается `deleted`, задача закрывается.

**Не удалить нужный объект**: ключи уникальны и не переиспользуются; удаление идёт по точному `bucket/key` из строки, а не по префиксу; состояние в БД — единственный источник правды; перед удалением worker перечитывает строку и убеждается, что `object_key` не изменился и `upload_state='DELETE_PENDING'`. Для условного удаления при версионировании можно использовать `If-Match` [6], но при отключённом versioning и неизменяемых ключах это не требуется.

**Удаление черновика**: в одной транзакции — пометка черновика удалённым (`deleted_drafts`), `UPDATE` документов в `DELETE_PENDING`/`deleted_at`, вставка задач в очередь; после `COMMIT` worker удаляет объекты. Текущая реализация удаляет каталог `storageDir/{application_id}` целиком и пишет `documents_cleaned_at` — при переходе на S3 её нужно заменить на поштучное удаление по `object_key` с повторами.

**Outbox**: если метаданные документа публикуются в Kafka, событие пишется в ту же транзакцию, что и строка документа, и публикуется после `COMMIT` (transactional outbox). Паттерн известен; первоисточником считаю описания паттерна у Криса Ричардсона [26] — **вторичный источник**, использован только как ссылка на название и схему.

### 2.6. Отдача файлов: проксирование против presigned URL

**Рекомендация: только проксирование байтов через `client-service` с проверкой прав до обращения к S3.** Presigned запрещены ТЗ [1], и это правильно:

- Presigned URL — **bearer token**: «presigned URLs are bearer tokens that grant access to those who possess them» [10]. Кто получил ссылку (логи прокси, история браузера, referer, скриншот), тот читает документ до истечения срока; время жизни — до 7 дней при SigV4 [10].
- Проверка прав при проксировании происходит **до** чтения объекта: роль, `org_id`, принадлежность документа заявке, статус заявки (`submitted_at IS NOT NULL`, не `DRAFT`) — всё это уже реализовано в SQL-запросе `GetDocumentContent`. Presigned URL такую проверку в момент чтения не делает.
- Проксирование позволяет не отдавать наружу `bucket`/`key`, ставить `Content-Disposition`, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`, вести аудит.

Детали потоковой выдачи:

- `GetObject` возвращает `io.ReadCloser`; `Content-Length` берём из метаданных БД и **сверяем** с `resp.ContentLength`; при расхождении — 500/502 и запись в лог (не отдавать обрезанный файл молча).
- Заголовки: `Content-Type` — сохранённый при загрузке MIME; `Content-Disposition: attachment; filename="fallback.ext"; filename*=UTF-8''<percent-encoded>` по RFC 6266 (раздел 4.1, `filename*` — RFC 5987) [20]; `Content-Length` — размер; `X-Content-Type-Options: nosniff`.
- `Range`: для файлов ≤ 5 MiB MVP может игнорировать заголовок и отвечать 200 — это допустимо, клиент получает полный объект [19]. Если Range нужен (докачка, просмотр PDF), пробрасывать `Range` в `GetObjectInput.Range`, отвечать 206 и корректным `Content-Range` [19][30]; не забыть `Accept-Ranges: bytes`.
- Таймауты и отмена: контекст запроса прокидывается в `GetObject`, при обрыве клиента чтение из S3 прекращается. Таймаут `BANK_CLIENT_DOCUMENT_TIMEOUT` в `bank-service` (сейчас 5 s) должен покрывать «время до первого байта + передачу»; для 5 MiB в локальной сети это нормально, но при медленном S3 лучше увеличить и сделать отдельным от общего HTTP-таймаута.
- Не держать транзакцию БД открытой, пока идёт передача байтов: авторизационный запрос завершается, затем стриминг.
- Не буферизовать ответ целиком (`io.ReadAll`) — сейчас так и происходит; для 5 MiB терпимо, но противоречит «потоку байтов» из ТЗ и мешает будущему Range.

### 2.7. Обработка недоступности S3

**Классификация ошибок (минимально необходимая):**

| Класс | Примеры | Действие |
|---|---|---|
| `ErrNotFound` | `NoSuchKey`, 404 на `GetObject`/`HeadObject` | для чтения — 404; для удаления — считать успехом (объекта уже нет) |
| `ErrUnavailable` | сетевые ошибки, таймауты, 500/502/503/504, `SlowDown`/throttling | retry внутри SDK; после исчерпания — 503 + `Retry-After`, метрика |
| `ErrRejected` | 400 `BadDigest`, `InvalidRequest`, checksum mismatch, 403 `AccessDenied` | не ретраить; 502/500 и алерт (это баг конфигурации или данных) |
| `ErrTooLarge` | превышение лимита | 413/422 до обращения к S3 |

- SDK v2 имеет собственный retryer с `RetryMaxAttempts`/`RetryMode` [2]; базовое поведение AWS SDK — экспоненциальный backoff с full jitter, базовая задержка 50 ms для transient и 1000 ms для throttling, максимум 20 s на задержку, по умолчанию 3 попытки [15]. Go v2 в таблице совместимости отмечен как «см. tracking issue» [15], поэтому не полагаемся на детали, а задаём `RetryMaxAttempts` явно и оборачиваем операцию собственным таймаутом.
- Таймауты: per-attempt — через `http.Client.Timeout` или контекст; общий бюджет запроса — контекст хендлера. Для загрузки 5 MiB разумно 10–15 s, для `DeleteObject` — 3–5 s.
- **Не ретраить** `BadDigest` и 403: повтор не поможет, а 403 обычно означает неверные креды/политику и превращается в шторм.
- Circuit breaker: для демо достаточно «предохранителя» на уровне адаптера (последовательные ошибки → быстрый отказ N секунд). Главное — не делать бесконечных ретраев в HTTP-хендлере.
- **Readiness не должен падать из-за S3.** Иначе orchestrator начнёт рестартовать сервис во время аварии хранилища, и вместо предсказуемых 503 мы получим цикл рестартов и потерю возможности отдавать ранее загруженные документы из кэша соединений. Readiness = «БД доступна + конфигурация S3 валидна»; доступность S3 — отдельный индикатор `/healthz` (или detail-поле) с коротким `HeadBucket` таймаутом, метрика и лог. Это моё архитектурное решение; ТЗ требует 503 на операциях, а не снятия инстанса с балансировки.
- **Локального fallback нет.** При `ErrUnavailable` — 503, ни файла на диск, ни строки в БД. Явно проверить, что при ошибке S3 не остаётся «полузагруженного» состояния: `PutObject` либо завершён, либо объекта нет — S3 «never adds partial objects» [4].

### 2.8. Тестирование

- **Unit**: адаптер за интерфейсом + фейк в памяти (ошибки, задержки, «объект уже есть»); хендлеры — с фейком, возвращающим `ErrUnavailable`/`ErrNotFound`; валидаторы размера/MIME/хеша — табличные тесты, включая границы 5 MiB и 5 MiB+1.
- **Интеграционные — MinIO в Testcontainers** (`github.com/testcontainers/testcontainers-go/modules/minio`, образ `quay.io/minio/minio:...`, опции `WithUsername`/`WithPassword`) [13]. Проверять: `PutObject` → `HeadObject` (размер, checksum) → `GetObject` (байты, SHA-256), `DeleteObject` и повторный `DeleteObject`, `UsePathStyle=true`, создание бакета в setup, поведение при остановленном контейнере (503), неверный checksum (`BadDigest`).
- **Фейки** (`gofakes3`, `s3test`, `localstack`): годятся для быстрых unit-тестов, но у них неполная поддержка checksum/Range/versioning/lifecycle, поэтому контрактные тесты — только на MinIO. Это практический вывод, не утверждение из документации конкретной библиотеки.
- **Contract-проба для выданного S3** (одноразовый скрипт/тест с build-tag `s3contract`): `HeadBucket`; `PutObject` 1 байта с `ChecksumSHA256`; `HeadObject` и проверка, что checksum вернулся; `GetObject` с `Range: bytes=0-0`; `DeleteObject`; `PutObject` с заведомо неверным checksum — ожидается ошибка. Результат фиксируется в отчёте и определяет `CLIENT_S3_CHECKSUM_MODE`.
- **Failure injection**: остановка контейнера MinIO, «зависший» TCP (toxiproxy), таймаут, 500 от прокси. Проверять: нет локальных файлов, нет строк в БД, ответ 503, метрика инкрементирована, readiness не «красный».
- **Миграция**: тест на копии каталога с заранее испорченным файлом (несовпадение SHA-256) — миграция обязана остановиться и не удалить оригинал.

### 2.9. Миграция существующих файлов с диска в S3

Безопасный порядок (идемпотентный, с откатом):

1. **Схема**: добавить nullable `bucket`, `object_key`, `content_type`, `storage_backend`; `storage_key` (локальный путь) оставить как `legacy_storage_key` до конца миграции. Ничего не удалять.
2. **Режим только чтение для старых файлов**: заморозить запись в volume (deploy с флагом), чтобы миграция не гонялась с новыми загрузками. Новые загрузки уже идут в S3.
3. **Копирование по одному документу**:
   - прочитать локальный файл потоком, одновременно считая SHA-256 и размер;
   - сверить с `application_documents.sha256` и `size_bytes`; при расхождении — **не мигрировать**, записать в отчёт, оставить локальный файл;
   - `PutObject` c `ChecksumSHA256` (ключ детерминирован: `org/{org}/applications/{app}/documents/{doc}`);
   - `HeadObject`: сверить `ContentLength` и (если вернулся) `ChecksumSHA256` с ожидаемыми [23];
   - при повторном запуске: если объект уже есть и checksum совпадает — пропустить (идемпотентность).
4. **Переключение указателя** в одной транзакции: `bucket`/`object_key` заполнены, `storage_backend='s3'`, `legacy_storage_key` сохранён. До этого шага чтение идёт из локального файла, после — из S3.
5. **Верификация чтения**: выборочно (или для всех) пройти путём API: `GetObject` → SHA-256 → сравнить с БД. Отчёт: всего/мигрировано/пропущено/ошибок/несовпадений.
6. **Удаление старого volume — только после** успешной верификации всех документов и выдержанного grace-периода (например, 7 дней), в течение которого возможен откат. Удаление — отдельная команда/задача, а не часть копирования.
7. **Откат**: флаг `CLIENT_STORAGE_READ_BACKEND=local|s3` (или поле в БД); пока `legacy_storage_key` не удалён, откат — это переключение чтения обратно. После приёмки — отдельная миграция на удаление legacy-колонок.

Критично: **никогда не удалять локальный файл до сверки и размера, и SHA-256**, и не запускать миграцию параллельно с записью в volume. Сверка только по размеру недостаточна (файл мог быть обрезан/подменён).

### 2.10. Лимит 5 MiB и валидация MIME по содержимому

- Лимит применять **к part'у**, а не только к телу запроса: `MaxBytesReader` на всё тело ограничит и multipart-границы, и метаданные, что даст неверную границу. Читать part через `io.LimitReader(part, maxBytes+1)`; `len > maxBytes` → 413 `DOCUMENT_TOO_LARGE`. Сейчас в коде используется `MaxDocumentSize+1`, но ответ маппится в 422 — семантически корректнее 413 [19]; это изменение контракта, его надо согласовать с OpenAPI.
- MIME определять **по содержимому**, а не по `Content-Type` клиента и не по расширению: `mimetype.Detect(head)` / `DetectReader` — библиотека читает только заголовок файла и не грузит весь файл в память [18]. Учесть, что у части форматов (старые Office) подпись ближе к концу — для `.doc`/`.xls` библиотека уже используется в `validateFile`, лимит `SetLimit` менять глобально в сервере нельзя (глобальное состояние).
- Валидация остаётся двухуровневой, как сейчас: расширение из allowlist + проверка сигнатуры/структуры (PDF `%PDF-`…`%%EOF`, ZIP-части для docx/xlsx, декодирование PNG/JPEG, UTF-8 для txt/csv).
- **Не потерять первые байты и не читать дважды**: сначала читаем весь part в буфер (≤ 5 MiB + 1), затем `mimetype.Detect(buf[:min(len, N)])` по срезу — ничего не теряется. Если когда-нибудь понадобится потоковая обработка без полного буфера, схема такая: прочитать `head` (N байт) через `io.ReadFull`, определить MIME, затем `io.MultiReader(bytes.NewReader(head), rest)` — и обязательно считать SHA-256 по объединённому потоку, а не по `head`.
- `content_type` в БД — **проверенный** MIME, он же отдаётся в `Content-Type` при скачивании. `Content-Type` из multipart-заголовка не сохранять и не использовать.

---

## 3. Рекомендуемая архитектура для этого репозитория

Решения ниже опираются на источники из §2; ссылки на первоисточники указаны в соответствующих пунктах рекомендаций.

### 3.1. Интерфейс storage adapter

Пакет `internal/storage` (в `client-service`), без утечки S3-типов наружу:

```go
type Ref struct {
    Bucket string
    Key    string
}

type Object struct {
    Ref         Ref
    Body        io.Reader
    Size        int64
    ContentType string
    SHA256Hex   string // для checksum и последующей сверки
}

type Info struct {
    Size        int64
    ContentType string
    SHA256Hex   string // пусто, если хранилище не вернуло checksum
}

type Store interface {
    Put(ctx context.Context, obj Object) (Info, error)
    Open(ctx context.Context, ref Ref, byteRange *ByteRange) (io.ReadCloser, Info, error)
    Stat(ctx context.Context, ref Ref) (Info, error)
    Delete(ctx context.Context, ref Ref) error
    Health(ctx context.Context) error
}

// Ошибки уровня домена хранилища:
var (
    ErrUnavailable = errors.New("storage unavailable")
    ErrNotFound    = errors.New("storage object not found")
    ErrRejected    = errors.New("storage rejected object")
)
```

Правила: адаптер не знает про HTTP, БД и домен; хендлер/репозиторий маппят `ErrUnavailable` → 503, `ErrNotFound` → 404. В тестах — `fakeStore` в памяти; в `bank-service` интерфейс не нужен (он ходит по HTTP во внутренний endpoint).

### 3.2. Конфигурация (env-driven)

| Переменная | Пример | Назначение |
|---|---|---|
| `CLIENT_STORAGE_BACKEND` | `s3` | единственное допустимое значение в runtime; `local` — только для тестов/миграции и выключен в prod-сборке |
| `CLIENT_S3_ENDPOINT` | `http://minio:9000` / выданный endpoint | `BaseEndpoint` [2] |
| `CLIENT_S3_REGION` | `us-east-1` | требуется SigV4; для MinIO — любое значение |
| `CLIENT_S3_BUCKET` | `smart-credit-documents` | имя бакета |
| `CLIENT_S3_ACCESS_KEY` / `CLIENT_S3_SECRET_KEY` | из секрета | статические креды; не коммитить |
| `CLIENT_S3_USE_PATH_STYLE` | `true` | обязательно для MinIO [2] |
| `CLIENT_S3_INSECURE_SKIP_VERIFY` | `false` | только локально; логировать предупреждение [29] |
| `CLIENT_S3_TIMEOUT` | `10s` | таймаут операции |
| `CLIENT_S3_MAX_ATTEMPTS` | `3` | `RetryMaxAttempts` [2][15] |
| `CLIENT_S3_CHECKSUM_MODE` | `sha256` / `md5` / `off` | деградация под конкретный S3 |
| `CLIENT_DOCUMENT_MAX_BYTES` | `5242880` | лимит |
| `CLIENT_STORAGE_READ_BACKEND` | `s3` / `local` | переключатель на время миграции |

`CLIENT_DOCUMENT_STORAGE_PATH` убрать из prod-конфига (или оставить только для миграции с явным deprecation-логом).

### 3.3. Схема БД

```sql
-- application_documents: добавить
ALTER TABLE application_documents
    ADD COLUMN bucket text,
    ADD COLUMN object_key text,
    ADD COLUMN content_type text,
    ADD COLUMN storage_backend text NOT NULL DEFAULT 's3'
        CHECK (storage_backend IN ('s3','local')),
    ADD COLUMN upload_state text NOT NULL DEFAULT 'CONFIRMED'
        CHECK (upload_state IN ('CONFIRMED','DELETE_PENDING','DELETED')),
    ADD COLUMN deleted_at timestamptz,
    ADD COLUMN legacy_storage_key text;
CREATE UNIQUE INDEX application_documents_object_uidx
    ON application_documents (bucket, object_key)
    WHERE bucket IS NOT NULL AND object_key IS NOT NULL;

-- очередь удаления (идемпотентная, с backoff)
CREATE TABLE document_delete_jobs (
    id uuid PRIMARY KEY,
    document_id uuid REFERENCES application_documents(id),
    bucket text NOT NULL,
    object_key text NOT NULL,
    reason text NOT NULL,               -- 'db_failure' | 'draft_deleted' | 'orphan'
    attempts int NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error text,
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX document_delete_jobs_due_idx
    ON document_delete_jobs (next_attempt_at) WHERE completed_at IS NULL;
```

Замечания: `deleted_drafts` остаётся, но `documents_cleaned_at` теперь означает «все задачи по черновику закрыты». `sha256` (hex) и `size_bytes` уже есть и остаются источником истины; `content_type` — проверенный MIME. Ключи в публичные схемы не попадают (`DocumentMetadata` не меняется).

Связь с организацией: `org_id` берётся из `applications` тем же запросом, что и при загрузке (он уже участвует в авторизации), поэтому отдельная колонка не обязательна. Если хочется защиты от рассинхронизации префикса ключа и владельца, можно денормализовать `org_id` в `application_documents` с `CHECK`/триггером — это дешевле, чем сверка ключей в hot path.

### 3.4. Порядок операций

**Загрузка:**

```
1. authz + idempotency reserve (существующий механизм)
2. read bounded part → sha256 → mime → validate → size
3. key := org/{org}/applications/{app}/documents/{doc}
4. store.Put(...)            // ChecksumSHA256; ошибка → 503/502, БД не трогаем
5. BEGIN; INSERT document(upload_state='CONFIRMED') + application.version++
        + idempotency response + outbox; COMMIT
6. если COMMIT упал:
      store.Delete (best effort, 1–2 попытки)
      при неудаче → INSERT document_delete_jobs(reason='db_failure') в новой транзакции
      ответ 5xx; метаданные никуда не публикуются
```

**Удаление черновика:**

```
BEGIN;
  INSERT deleted_drafts(application_id)
  UPDATE application_documents SET upload_state='DELETE_PENDING', deleted_at=now()
    WHERE application_id=$1
  INSERT document_delete_jobs(document_id, bucket, object_key, reason='draft_deleted')
    SELECT ... FROM application_documents WHERE application_id=$1
COMMIT;   // атомарная пометка
```

Worker: `SELECT ... WHERE completed_at IS NULL AND next_attempt_at<=now() FOR UPDATE SKIP LOCKED LIMIT 50` → `store.Delete` → `UPDATE job SET completed_at=now()` (или `attempts++, next_attempt_at=now()+backoff`); при `ErrNotFound` — считать успехом. После закрытия всех задач черновика — `documents_cleaned_at`.

**Чтение (внутренний GET):**

```
1. SELECT document JOIN application WHERE doc/application/org/submitted — без транзакции на время стриминга
2. проверка роли (ANALYZER/ADMIN) — существующий middleware
3. store.Open(bucket, key) → Content-Type, Content-Length (сверить с size_bytes), Content-Disposition
4. io.Copy(w, body); context отменяет чтение из S3 при обрыве
5. ErrNotFound → 404; ErrUnavailable → 503 (без локального fallback)
```

**Фоновая очистка:** `documentcleanup` (очередь + backoff) + отдельная команда `storage-reconcile` (ListObjectsV2 против БД, только объекты старше 24 ч). Метрики: `storage_delete_jobs_pending`, `storage_delete_jobs_failed`, `storage_operations_total{op,result}`, `storage_unavailable_total`.

### 3.5. Коды ошибок

| Ситуация | HTTP | Код (`Problem.code`) |
|---|---|---|
| S3 недоступен/таймаут после retry | 503 + `Retry-After` | `STORAGE_UNAVAILABLE` |
| Объект отсутствует, документ есть в БД | 500 + алерт | `DOCUMENT_CONTENT_MISSING` |
| Нет документа/чужая заявка/черновик | 404 | `DOCUMENT_NOT_FOUND` |
| Размер > 5 MiB | 413 (было 422) | `DOCUMENT_TOO_LARGE` |
| MIME/расширение не прошли | 422 | `INVALID_DOCUMENT` |
| S3 отверг объект (checksum/400/403) | 502 | `STORAGE_REJECTED` |
| Внутренняя ошибка БД | 500 | `INTERNAL_ERROR` |

---

## 4. Подводные камни

1. **`ParseMultipartForm` создаёт временные файлы.** Он парсит тело целиком и складывает остаток на диск; требование «без временных файлов» выполняется только через `Request.MultipartReader()` [17]. В текущем коде это уже так — не «оптимизировать» обратно.
2. **Virtual-host style против MinIO.** По умолчанию SDK обращается к `BUCKET.endpoint`, что для `minio:9000` не резолвится; нужен `UsePathStyle=true` [2]. Симптом — `no such host`, а не внятная ошибка S3.
3. **Неизвестный `ContentLength`.** Без длины SDK не может проставить `Content-Length`; для не-seekable тела это приводит к ошибкам потоковых операций [3][27]. Лечится известной длиной из буфера; `io.Pipe` без длины — плохой выбор для S3.
4. **ETag как SHA-256.** Для multipart ETag — `MD5(parts)-N`, для SSE-KMS/SSE-C — не MD5 вовсе [5]. Сравнение `sha256` c ETag даст ложные «повреждения» после смены способа шифрования.
5. **Дефолтные flexible checksums SDK.** С января 2025 Go SDK v2 для `PutObject` по умолчанию считает и отправляет CRC32 (`RequestChecksumCalculationWhenSupported`) [31]; сторонние S3 могут отвечать 400. Поведение управляется `config.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired)` [16]; плюс мы задаём `ChecksumSHA256` явно.
6. **Hex против base64.** В БД — hex (`^[0-9a-f]{64}$`), в заголовке S3 — base64. Перепутать легко; ошибка проявляется как `BadDigest` при внешне «правильном» хеше [4][5].
7. **Trailing checksum и `aws-chunked`.** Если выставить `ChecksumAlgorithm`, SDK может уйти в chunked-режим с `x-amz-decoded-content-length` и `x-amz-trailer` [5]; не все S3-совместимые серверы это принимают. Предпочтительно передавать готовое значение `x-amz-checksum-sha256` [5].
8. **Компенсация внутри упавшей транзакции.** Запись задачи удаления в той же транзакции, которая откатилась, исчезнет вместе с ней. Задачу ставить в **новой** транзакции; удаление — best effort сразу + очередь.
9. **Versioning делает `DeleteObject` «мягким».** В версионированном бакете DELETE создаёт delete marker, объект остаётся [6]; worker будет считать задачу выполненной, а ПДн — на месте. Либо versioning off, либо удалять версии с `versionId` [6][25].
10. **403 вместо 404.** Если у роли нет `s3:ListBucket`, S3 может отвечать 403 на отсутствующий ключ вместо 404; наивный маппинг «403 → 404» скроет проблему прав, а «403 → 500» — сломает нормальный сценарий. Нужен явный тест на реальном хранилище и различение `NoSuchKey`/`AccessDenied` по коду ошибки.
11. **Долгая транзакция на время стриминга.** Держать открытую транзакцию/соединение БД, пока 5 MiB уходят в сеть, — путь к исчерпанию пула. Авторизация → закрыть, потом стримить.
12. **`Content-Length` из БД не совпал с объектом.** Отдадите обрезанный файл или зависший ответ. Всегда сверять с `GetObject`/`HeadObject` [30][23] и логировать расхождение как инцидент.
13. **`Content-Disposition` с кириллицей/CRLF.** Простое `filename="..."` ломается или позволяет инъекцию заголовка; нужен `filename*=UTF-8''...` по RFC 6266/5987 [20] и санитайз имени.
14. **Лимит на всё тело вместо part'а.** `MaxBytesReader` на тело учитывает multipart-границы и метаданные — граница «5 MiB ровно» начнёт срабатывать на 5 MiB минус overhead. Ограничивать part [17].
15. **Readiness, падающий при недоступности S3.** Оркестратор начнёт рестартовать сервис, и вместо 503 получим цикл падений. 503 — на операциях; readiness — про БД/конфиг.
16. **Presigned URL в логах.** Даже если бы они были разрешены, URL — bearer token [10]; в логах прокси/приложения он превращается в утечку. Проксирование такой проблемы не создаёт.

---

## 5. План проверки

**Unit (без Docker):**

- Табличные тесты лимита: 0, 1, 5 MiB−1, 5 MiB, 5 MiB+1 (ожидание 413).
- MIME: подмена расширения (pdf→exe), пустой файл, битый ZIP/docx, UTF-8/BOM для txt/csv.
- SHA-256: совпадение с эталоном, hex-формат в БД.
- Хендлеры с `fakeStore`: `ErrUnavailable`→503, `ErrNotFound`→404, `ErrRejected`→502; проверка, что при ошибке S3 нет вставки в БД и нет локального файла.
- Worker: backoff растёт, jitter в пределах, после N попыток — `FAILED`; `DeleteObject` не вызывается для `CONFIRMED`.
- Идемпотентность: повторный POST с тем же `Idempotency-Key` возвращает тот же документ и не создаёт второй объект.

**Интеграционные (Testcontainers MinIO) [13]:**

- `PutObject`/`HeadObject`/`GetObject`/`DeleteObject`; повторный `DeleteObject` не ломает worker.
- `UsePathStyle=true` (иначе тест просто не подключится — это и есть проверка).
- Неверный `ChecksumSHA256` → ошибка от сервера, объект не создан.
- Остановка контейнера → `ErrUnavailable` → 503; после старта — восстановление.
- Черновик: удаление помечает документы и задачи, worker удаляет объекты, `documents_cleaned_at` ставится один раз.
- Миграция: каталог с 3 файлами (валидный, с неверным sha, с неверным размером) → мигрирован только валидный, остальные в отчёте, локальные файлы не тронуты.

**На выданном S3 таска (contract, после получения endpoint/ключей):**

- `HeadBucket`; `PutObject` 1 байта с `x-amz-checksum-sha256`; `HeadObject` — вернулся ли checksum; `GetObject` с `Range`; `DeleteObject`.
- Проверить, принимает ли хранилище `ChecksumAlgorithm`-trailing; по результату выбрать `CLIENT_S3_CHECKSUM_MODE`.
- Проверить поведение при отсутствующем ключе (404 vs 403) и при неверных кредах (403) — от этого зависит маппинг ошибок.
- Проверить, включён ли versioning; если да — согласовать с организаторами удаление версий.
- Прогнать 20 параллельных загрузок по 5 MiB: латентность, отсутствие таймаутов, потребление памяти.

**Сквозные (Compose + gateway):**

- `POST` документа клиентом → `GET` внутренним endpoint'ом bank-service → SHA-256 совпадает с метаданными.
- `/internal/...` недоступен с внешнего gateway; health/readiness не публикуются.
- Клиент не читает чужой документ (403/404), аналитик читает только свою заявку.
- Остановить MinIO → загрузка даёт 503, в `.data/client-documents` ничего не появляется, в БД нет строки; после старта — загрузка проходит.
- Удалить черновик → объект исчезает из бакета, задача закрыта.

**Критерии приёмки из [TZ_Pravki.md §11](../TZ_Pravki.md), которые это покрывает:** п.12 (загрузка/скачивание через S3 без диска, проверка размера и SHA-256, явная ошибка при сбое), п.13 (чужой файл не читается), п.14 (код собирается; runtime — после реализации).

---

## 6. Источники

1. `TZ_Pravki.md`, раздел 8 «S3 вместо файлов на диске» — [../TZ_Pravki.md](../TZ_Pravki.md) (первоисточник требований).
2. AWS SDK for Go v2, `service/s3` options (`BaseEndpoint`, `UsePathStyle`, `RetryMaxAttempts`, `RetryMode`, `EndpointResolverV2`) — <https://github.com/aws/aws-sdk-go-v2/blob/main/service/s3/options.go>.
3. AWS SDK for Go v2, `PutObjectInput` (`Body io.Reader`, `ContentLength *int64`, `ChecksumSHA256`, `ContentMD5`) — <https://github.com/aws/aws-sdk-go-v2/blob/main/service/s3/api_op_PutObject.go>.
4. Amazon S3 API Reference, `PutObject` (Content-Length, Content-MD5, checksum-заголовки, SSE по умолчанию, Object Lock) — <https://docs.aws.amazon.com/AmazonS3/latest/API/API_PutObject.html>.
5. Amazon S3 User Guide, «Checking object integrity for data uploads» (алгоритмы, full-object vs composite, `BadDigest`, `Content-MD5`, ETag ≠ MD5, trailing checksums/`aws-chunked`) — <https://docs.aws.amazon.com/AmazonS3/latest/userguide/checking-object-integrity-upload.html>.
6. Amazon S3 API Reference, `DeleteObject` (delete marker при versioning, `versionId`, права) — <https://docs.aws.amazon.com/AmazonS3/latest/API/API_DeleteObject.html>.
7. Amazon S3 User Guide, «Naming Amazon S3 objects» (1024 байта, safe characters, `.`/`..`, не-ASCII) — <https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-keys.html>.
8. Amazon S3 User Guide, «Blocking public access to your Amazon S3 storage» (четыре настройки, приоритет над политиками) — <https://docs.aws.amazon.com/AmazonS3/latest/userguide/access-control-block-public-access.html>.
9. Amazon S3 User Guide, «Managing the lifecycle of objects» (transition/expiration, применяется к существующим объектам) — <https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lifecycle-mgmt.html>.
10. Amazon S3 User Guide, «Download and upload objects with presigned URLs» (bearer tokens, срок до 7 дней) — <https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html>.
11. minio-go, исходный код `PutObject` (size=-1 → multipart с буферами, `SendContentMd5`, `AutoChecksum`/CRC32C, требование `TrailingHeaders`) — <https://github.com/minio/minio-go/blob/master/api-put-object.go>.
12. minio-go, документация пакета (`PutObject(ctx, bucket, object, reader, size, opts)`) — <https://pkg.go.dev/github.com/minio/minio-go/v7>.
13. Testcontainers for Go, модуль MinIO (образ, `WithUsername`/`WithPassword`) — <https://golang.testcontainers.org/modules/minio/>.
14. AWS SDK for Go v2, «Configure the SDK» (регион, цепочка кредов, `config.LoadDefaultConfig`) — <https://docs.aws.amazon.com/sdk-for-go/v2/developer-guide/configure-gosdk.html>.
15. AWS SDKs and Tools Reference, «Retry behavior» (классификация transient/throttling, base delay 50/1000 ms, full jitter, cap 20 s, 3 попытки по умолчанию) — <https://docs.aws.amazon.com/sdkref/latest/guide/feature-retry-behavior.html>.
16. AWS SDK for Go v2, `config.WithRequestChecksumCalculation` — <https://pkg.go.dev/github.com/aws/aws-sdk-go-v2/config#WithRequestChecksumCalculation>.
17. Go standard library, `net/http.Request` (`MultipartReader`, `ParseMultipartForm` с временными файлами, `MaxBytesReader`) — <https://pkg.go.dev/net/http#Request>.
18. `gabriel-vasile/mimetype`, README (детект по magic numbers, чтение только заголовка, `SetLimit`) — <https://github.com/gabriel-vasile/mimetype>.
19. RFC 9110, HTTP Semantics (`Content-Length`, `Range`, 206/Content-Range, 413, 503) — <https://www.rfc-editor.org/rfc/rfc9110.html>.
20. RFC 6266, «Use of the Content-Disposition Header Field in HTTP» (`filename*`, RFC 5987) — <https://www.rfc-editor.org/rfc/rfc6266>.
21. RFC 1864, «The Content-MD5 Header Field» — <https://www.rfc-editor.org/rfc/rfc1864>.
22. Go standard library, `io.TeeReader` — <https://pkg.go.dev/io#TeeReader>.
23. Amazon S3 API Reference, `HeadObject` (размер, ETag, checksum-заголовки) — <https://docs.aws.amazon.com/AmazonS3/latest/API/API_HeadObject.html>.
24. Amazon S3 API Reference, `ListObjectsV2` (постраничный листинг по префиксу) — <https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectsV2.html>.
25. Amazon S3 User Guide, «Using versioning in S3 buckets» — <https://docs.aws.amazon.com/AmazonS3/latest/userguide/Versioning.html>.
26. C. Richardson, «Pattern: Transactional outbox» — <https://microservices.io/patterns/data/transactional-outbox.html> — **вторичный источник**, использован только для названия и схемы паттерна.
27. aws-sdk-go-v2, issue #2683 «non-`io.Seeker` body … content-length … 5xx» — <https://github.com/aws/aws-sdk-go-v2/issues/2683> — **вторичный источник** (issue-трекер, ответ мейнтейнера), использован только как подтверждение практического ограничения, а не как спецификация.
28. MinIO AIStor, `mc put` (`--checksum` требует поддержки trailing headers сервером) — <https://docs.min.io/aistor/reference/cli/mc-put/> — документация MinIO AIStor; для MinIO CE применимость проверять пробой.
29. Go standard library, `crypto/tls.Config` (`InsecureSkipVerify`) — <https://pkg.go.dev/crypto/tls#Config>.
30. Amazon S3 API Reference, `GetObject` (`Range`, `ContentLength`, checksum-заголовки) — <https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html>.
31. AWS SDK for Go v2, release notes 2025-01-15: «S3 client behavior is updated to always calculate a checksum by default … default now becomes CRC32» — <https://github.com/aws/aws-sdk-go-v2/releases/tag/release-2025-01-15>.
