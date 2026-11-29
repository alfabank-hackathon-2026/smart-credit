# Регрессии банковского запроса данных

Legacy-запрос может содержать только документы или только поля. На границе хранения
`nil` нормализуется через `COALESCE($n::text[], '{}')` в обоих INSERT: ручного и
автоматического решения. Существующая нормализация репозитория validation сохранена.
Ограничения NOT NULL, запрет пустого запроса и разделение legacy/v2 сохраняются.

## Быстрые проверки

Из корня: `make check-go`.

На отдельной временной БД со всеми миграциями банка:

```sh
make bank-decision-test BANK_DATABASE_URL="$BANK_DATABASE_URL"
go test ./services/bank-service/internal/repository/validation \
  ./services/bank-service/internal/repository/outbox ./pkg/telemetry -count=1
```

`TestInfoRequestHTTPPostgres` проходит через сгенерированный HTTP router/decoder,
обработчик, use case, менеджер транзакций и настоящий PostgreSQL. Фикстуры изолированы
внешней транзакцией, запросы используют реальные savepoint commit/rollback. Проверяются
BUSINESS_PLAN, BANK_STATEMENT, только поле, поле и документ, пустой запрос, смешивание
форматов, replay, полный откат и повтор после ошибки INSERT. V2-тест также использует
полный HTTP-путь. Автоматическая запись проверяется отдельно.

## Доставка в клиентский HTTP API

Нужны **отдельные временные PostgreSQL и Kafka**, пустой топик `bank.events` с одной
партицией. Брокер должен рекламировать адрес, доступный Go-процессам с хоста.
Не используйте рабочие БД/топики. Тесты не очищают Kafka и не сбрасывают offsets.

Переменные `BANK_DATABASE_URL` и `CLIENT_TEST_DATABASE_URL` указывают только на
временную PostgreSQL. Клиентские фикстуры сами создают и удаляют отдельные схемы.
`INFO_REQUEST_E2E_BROKERS` — адрес временной Kafka. Выполнить последовательно один раз
для пустого топика:

```sh
INFO_REQUEST_E2E_BROKERS="$INFO_REQUEST_E2E_BROKERS" \
  go test ./services/bank-service/internal/repository/case \
  -run '^TestInfoRequestHTTPPostgres$' -count=1 -v
INFO_REQUEST_E2E_BROKERS="$INFO_REQUEST_E2E_BROKERS" \
  go test ./services/client-service/internal/http \
  -run '^TestBankInfoRequestKafkaToClientHTTP$' -count=1 -v
```

Первый тест сохраняет пять успешных решений, проверяет ошибку доставки в недоступную
Kafka и сохранность HTTP 200/replay, затем отправляет события штатным банковским
outbox worker/publisher. Дополнительно каждый envelope отправляется повторно.
Второй тест создаёт соответствующие синтетические клиентские заявки, обрабатывает
все десять записей штатным consumer/projection, проверяет пять запросов и записей
inbox, затем читает клиентский HTTP API и сверяет статус, ID запроса и типы документов.
Это проверка API; Playwright и браузерное отображение не входят в неё.

Для повторного прогона нужен новый пустой временный брокер/топик. Отдельные
partner_event_outbox тесты используют уникальные топики и изолированные схемы:

```sh
PARTNER_TEST_KAFKA_BROKERS="$INFO_REQUEST_E2E_BROKERS" \
  go test ./pkg/partnerevents -count=1 -v
```

Проверяются begin/read/publish/mark/commit, сохранность pending после ошибки,
повторная публикация и дедупликация применения. Kafka допускает повтор физической
записи после ошибки отметки/commit; экономический факт защищён inbox.

## Диагностика

`partner outbox failed` получает `operation=partner.outbox.begin|read|publish|mark|commit`,
технические `event_id`/`topic` после чтения записи, тип причины, SQLSTATE или Kafka-код,
а для отмены/таймаута — фиксированный `code`.

При неожиданной ошибке решения логируются `case_id`, формат запроса и количества
требований. Для partnerstream различаются validate/apply/commit. Сообщения ошибок,
SQL-параметры и payload не выводятся. Тесты проверяют фильтрацию JSON и OTLP.
Новые поля появятся на опубликованном стенде только после обновления сервисов.
