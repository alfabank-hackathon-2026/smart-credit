# Third-party notices

Перечень сторонних компонентов, моделей, данных, сервисов и смоделированных интеграций проекта «Умный кредитный кабинет». Точные версии закреплены в `go.mod`/`go.sum`, `web/package-lock.json`, `ml/*/uv.lock`, `Makefile`, `scripts/proto-tools.json`, `deploy/docker-compose.yml`, `deploy/compose.observability.yml`, серверных overlays и `deploy/docker/*.Dockerfile`. Лицензии сторонних дистрибутивов действуют в их исходной редакции.

Платные API и внешние облачные сервисы не используются. Языковая модель — открытые веса, запускается через Ollama: локально на хосте вне Docker, на публичном стенде — контейнером `ollama/ollama` (`deploy/server/compose.server.yml`). Все данные синтетические.

## Qwen2.5 7B через Ollama

- Модель: `qwen2.5:7b` (`OLLAMA_MODEL` в `.env.example` и `deploy/docker-compose.yml`; открытые веса хранятся на сервере Ollama и не включены в Docker-образы проекта).
- Правообладатель весов: Alibaba Cloud.
- Лицензия тега `qwen2.5:7b`: **Apache License 2.0**; см. [карточку модели](https://ollama.com/library/qwen2.5%3A7b).
- Полный текст лицензии установленной модели: `ollama show qwen2.5:7b --license`.
- Модель не принимает и не меняет кредитные решения: она только формулирует тексты по фактам backend, а при недоступности используется детерминированный шаблон.

Перед заменой тега модели проверьте лицензию новой версии тем же способом и обновите этот файл.

## Ollama

| Компонент | Лицензия | Назначение |
|---|---|---|
| Ollama | MIT | Runtime модели (`OLLAMA_URL`, по умолчанию `http://host.docker.internal:11434`). Локально работает на хосте и не входит в `deploy/docker-compose.yml`; на публичном стенде — образ `ollama/ollama` в `deploy/server/compose.server.yml`. |

Настройка `LLM_PROVIDER=openai` в `ml/assistant/server.py` предназначена только для OpenAI-совместимого сервера, запущенного локально (`LLM_BASE_URL`); в поставке не используется. Ключи платных API проект не требует.

## Веб-интерфейс (`web/`)

Точные версии закреплены в `web/package-lock.json`.

| Компонент | Версия | Лицензия | Назначение |
|---|---|---|---|
| React, React DOM | 19.3.1 | MIT | UI |
| React Router | 7.18.4 | MIT | маршруты ролей |
| openapi-fetch | 0.17.0 | MIT | типизированные HTTP-вызовы |
| PDF.js (pdfjs-dist) | 5.4.624 | Apache-2.0 | чтение PDF в браузере |
| fflate | 0.8.3 | MIT | распаковка документов DOCX и XLSX |
| Tesseract.js, tesseract.js-core | 7.0.0 | Apache-2.0 | локальное распознавание текста изображений |
| @tesseract.js-data/rus и @tesseract.js-data/eng | 1.0.0 | MIT (npm-пакеты) | языковые данные для русского и английского текста |
| Golos Text (Paratype), через @fontsource | 5.3.0 | SIL OFL 1.1 | основной шрифт, хранится в сборке |
| Unbounded (NaN), через @fontsource | 5.3.0 | SIL OFL 1.1 | шрифт сумм и заголовков, хранится в сборке |
| Vite, @vitejs/plugin-react | 8.3.5, 6.1.2 | MIT | сборка (только разработка) |
| openapi-typescript | 7.13.0 | MIT | генерация TS-типов из OpenAPI (только разработка) |
| @playwright/test | 1.65.1 | Apache-2.0 | браузерные E2E (только разработка) |
| TypeScript | 5.9.3 | Apache-2.0 | проверка типов (только разработка) |
| nginx (образ `nginx:1.30.6-alpine`) | 1.30.6 | BSD-2-Clause | раздача статики и прокси `/api` |

Демо-режим web (`VITE_API_MOCK=true`) моделирует auth, client-service и bank-service
в браузере на синтетических данных; в production-сборку не входит.

## Go-модули

Прямые зависимости из `go.mod`; лицензии сверены с файлами `LICENSE` в кеше модулей. Транзитивные модули перечислены в `go.sum` и сохраняют свои лицензии.

| Модуль | Версия | Лицензия | Назначение |
|---|---|---|---|
| github.com/Masterminds/squirrel | v1.5.4 | MIT | построение SQL-запросов |
| github.com/gabriel-vasile/mimetype | v1.4.15 | MIT | проверка содержимого загружаемых файлов |
| github.com/go-chi/chi/v5 | v5.5.0 | MIT | HTTP-маршрутизация |
| github.com/go-playground/validator/v10 | v10.30.5 | MIT | валидация конфигурации и DTO |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | UUID |
| github.com/ilyakaznacheev/cleanenv | v1.5.0 | MIT | конфигурация из переменных окружения |
| github.com/jackc/pgx/v5 | v5.11.0 | MIT | драйвер PostgreSQL |
| github.com/minio/minio-go/v7 | v7.4.1 | Apache-2.0 | клиент приватного S3-хранилища |
| github.com/oapi-codegen/runtime | v1.7.0 | Apache-2.0 | runtime сгенерированного OpenAPI-кода |
| github.com/twmb/franz-go | v1.22.2 | BSD-3-Clause | клиент Kafka |
| go.opentelemetry.io/otel, metric, trace, sdk, sdk/metric | v1.38.0 | Apache-2.0 | трассы и метрики Go |
| go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc, otlptrace/otlptracegrpc | v1.38.0 | Apache-2.0 | OTLP/gRPC экспорт метрик и трасс |
| go.opentelemetry.io/otel/sdk/log, exporters/otlp/otlplog/otlploggrpc | v0.14.0 | Apache-2.0 | структурированные логи OTLP |
| go.opentelemetry.io/contrib/bridges/otelslog | v0.13.0 | Apache-2.0 | мост slog → OpenTelemetry |
| go.opentelemetry.io/contrib/instrumentation/runtime | v0.63.0 | Apache-2.0 | метрики Go runtime |
| golang.org/x/sys | v0.48.0 | BSD-3-Clause | системные вызовы |
| golang.org/x/crypto | v0.57.0 | BSD-3-Clause | Argon2id |
| google.golang.org/grpc | v1.78.0 | Apache-2.0 | gRPC-клиенты и сервер bureau-mocks |
| google.golang.org/protobuf | v1.36.12 | BSD-3-Clause | protobuf |
| gopkg.in/yaml.v3 | v3.0.1 | MIT и Apache-2.0 | чтение `seed/personas.yaml` |

## Инструменты разработки

Запускаются через `go run`/`uv` с закреплёнными версиями и в сборку сервисов не входят.

| Инструмент | Версия | Лицензия | Где используется |
|---|---|---|---|
| Go toolchain | 1.27.1 | BSD-3-Clause | сборка и тесты |
| goose (`github.com/pressly/goose/v3`) | v3.24.1 | MIT | миграции (`Makefile`, `GOOSE`) |
| oapi-codegen (`github.com/oapi-codegen/oapi-codegen/v2`) | v2.8.0 | Apache-2.0 | генерация Go из OpenAPI (`make gen-openapi`) |
| golangci-lint (`github.com/golangci/golangci-lint/v2`) | v2.15.0 | GPL-3.0 | линтеры (`make lint`); исполняется отдельно, не линкуется в код проекта |
| grpcio-tools (включает protoc) | 1.78.0 | Apache-2.0 | генерация protobuf (`scripts/generate_proto.py`) |
| protoc-gen-go | v1.36.11 | BSD-3-Clause | генерация Go protobuf |
| protoc-gen-go-grpc | v1.5.1 | Apache-2.0 | генерация Go gRPC |
| uv | 0.12.3 | MIT OR Apache-2.0 | окружения Python и образы ML-сервисов |
| Hatchling | 1.27.0 | MIT | сборка пакета scoring |
| pytest | 8.4.2 | MIT | тесты scoring |
| Hypothesis | 6.140.3 | MPL-2.0 | property-тесты scoring |
| Ruff | 0.14.0 | MIT | линтер Python |
| GitHub Actions: checkout, setup-go, setup-node, setup-uv, golangci-lint-action | v4–v7 | MIT | CI (`.github/workflows`) |

Buf в проекте не используется.

## Python-пакеты (`ml/`)

Версии и транзитивные пакеты закреплены в `ml/scoring/uv.lock` и `ml/assistant/uv.lock`.

| Пакет | Версия | Лицензия | Сервис |
|---|---|---|---|
| grpcio | 1.78.0 | Apache-2.0 | scoring, assistant |
| grpcio-health-checking | 1.78.0 | Apache-2.0 | scoring |
| protobuf | 6.33.5 | BSD-3-Clause | scoring, assistant |
| opentelemetry-sdk, opentelemetry-api | 1.39.1 | Apache-2.0 | общий пакет `ml/telemetry`, scoring и assistant |
| opentelemetry-exporter-otlp-proto-grpc, opentelemetry-exporter-otlp-proto-common, opentelemetry-proto | 1.39.1 | Apache-2.0 | OTLP/gRPC экспорт |
| opentelemetry-semantic-conventions | 0.60b1 | Apache-2.0 | соглашения атрибутов телеметрии |
| typing-extensions (транзитивно) | 4.16.0 | PSF-2.0 | scoring, assistant |

Транзитивные dev-пакеты scoring: attrs (MIT), colorama (BSD-3-Clause), iniconfig (MIT), packaging (Apache-2.0 OR BSD-2-Clause), pluggy (MIT), Pygments (BSD-2-Clause), setuptools (MIT), sortedcontainers (Apache-2.0). Лицензии указаны по метаданным проектов; в `uv.lock` они не хранятся.

## Образы контейнеров

| Образ | Лицензия основного ПО | Где |
|---|---|---|
| `postgres:16.15` | PostgreSQL License | compose, CI |
| `apache/kafka:3.9.2` | Apache-2.0 | compose |
| `nginx:1.30.6-alpine` | BSD-2-Clause | три gateway, `web` |
| `docker.swagger.io/swaggerapi/swagger-ui:v5.33.1` | Apache-2.0 | `swagger-ui` |
| MinIO (source revision pinned in `deploy/docker/minio.Dockerfile`) | AGPL-3.0-only | private document storage |
| `golang:1.27.1-alpine` | BSD-3-Clause | стадия сборки Go-сервисов |
| `alpine:3.22` | пакеты под собственными лицензиями (BusyBox — GPL-2.0, ca-certificates — MPL-2.0) | runtime Go-сервисов |
| `node:22.12.0-alpine` | MIT | стадия сборки web |
| `python:3.12.12-slim-bookworm` | PSF-2.0; пакеты Debian под собственными лицензиями | runtime scoring и assistant |
| `ghcr.io/astral-sh/uv:0.12.3` | MIT OR Apache-2.0 | копирование `uv` в образы scoring и assistant |
| `ollama/ollama` (закреплён digest) | MIT | runtime модели на публичном стенде (`deploy/server/compose.server.yml`) |
| `certbot/certbot:v5.8.0` | Apache-2.0 | TLS-сертификаты публичного стенда (`deploy/server/compose.server.yml`) |


### Наблюдаемость и нагрузочное тестирование

Дополнительные образы закреплены в `deploy/compose.observability.yml` и Makefile. Полные лицензии и notices входят в соответствующие upstream-дистрибутивы; таблица фиксирует используемые версии и назначение.

| Образ | Назначение |
|---|---|
| `otel/opentelemetry-collector-contrib:0.165.0` | Приём OTLP, Kafka/HTTP receivers и экспорт телеметрии. |
| `prom/prometheus:v3.9.1` | Метрики, exemplars и правила алертов. |
| `prom/alertmanager:v0.31.1` | Состояние и маршрутизация алертов. |
| `grafana/loki:3.6.7` | Хранение структурированных логов. |
| `jaegertracing/jaeger:2.18.0` | Хранение и просмотр распределённых трасс. |
| `grafana/grafana:12.4.5` | Dashboards и переходы между метриками, логами и трассами. |
| `grafana/k6:1.4.0` | HTTP/gRPC нагрузочные проверки; не входит в сервисный runtime. |

Версии Python OpenTelemetry и их лицензии сверены с установленными `METADATA`; версии Go — с `go.mod`, лицензии — с `LICENSE` кеша модулей. Телеметрия не является внешним источником финансовых данных; приватные ключи и JWT не должны попадать в её labels и логи. Топология и эксплуатация — [observability README](deploy/observability/README.md).

## Модели и данные

- Скоринг: `monotone-scorecard-v1` (`ml/scoring/models/scorecard-v1.json`) и экспертная скоркарта `expert-cashflow-scorecard-v2` (`pkg/assessment`) — оригинальные артефакты команды, детерминированные правила без обучения. Внешние датасеты и предобученные веса для скоринга не используются; отдельной лицензии на скоркарты нет, действует политика лицензирования репозитория.
- Внешние датасеты не используются. Все данные синтетические и созданы командой: персоны `seed/personas.yaml`, `seed/scoring/personas.json`, `seed/profile-requirements/*`, демо-продукты и дела `services/bank-service/seeds/demo.sql`, сценарии `ml/assistant/scenarios.json`, каталог и fixtures Help `pkg/assistanthelp/`, демо-выписки `docs/demo-bank-statement.txt`, `services/bank-service/internal/document/statement/testdata/example.txt` и `postman/fixtures/bank-statement.txt`, данные демо-режима `web/src/mock/`. ИНН, названия организаций, суммы и операции вымышлены.
- Единственные сторонние веса — Qwen2.5 (раздел выше), используются только для формулировки текстов.

## Смоделированные интеграции

Реальные государственные реестры, БКИ, банковские и платёжные системы не подключены. Все ответы детерминированы и помечены `is_mock=true`.

| Интеграция | Как смоделирована | Где в коде |
|---|---|---|
| Реестр компаний: ЕГРЮЛ/ЕГРИП, ФНС «Прозрачный бизнес» (статус, дата регистрации, ОКВЭД, руководитель, учредители) | gRPC `BureauService/GetCompanyProfile` по персонам | `services/bureau-mocks`, `proto/bureau/bureau.proto`, `seed/personas.yaml` |
| БКИ, кредитная история (долг, обязательства, просрочки за 12 месяцев) | gRPC `GetCreditHistory`; настроенные ошибки и таймауты для проверки деградации | `services/bureau-mocks` |
| Проверки допуска: банкротство, арбитражные дела, исполнительные производства (ФССП) | Источники `BANKRUPTCY`, `ARBITRATION`, `ENFORCEMENT` в `GetAssessmentSources` | `pkg/assessment/demo.go` |
| Связанные лица ООО (руководитель, владелец): банкротство и исполнительные производства | Источники с ролями `DIRECTOR`, `OWNER` | `pkg/assessment/demo.go` |
| ГИР БО (бухгалтерская отчётность ООО за прошлый год) | Сведение `demo-girbo:<ИНН>`, закрывающее требование `BUSINESS_RESULT` | `pkg/assessment/demo.go` |
| Банковские выписки и обороты по счёту | Для кредитной оценки используются 12 месяцев синтетического денежного потока `demo-bank-ledger:<ИНН>`. В чате клиент и аналитик могут отдельно проверить содержимое вложений своей заявки и сверить выписки в браузере. | `pkg/assessment/demo.go`, `services/client-service`, `web/src/assistant` |
| Электронная подпись договора | Кнопка «Подписать» отправляет событие `ContractSigned`; удостоверяющий центр и ЭП не используются | `services/client-service`, `services/bank-service/internal/repository/receive/signing.go` |
| Выдача и обслуживание кредита | Демо-worker переводит дело в DISBURSED после проверок; SINGLE/линия, обеспечение, транши, ежедневные проценты и погашения ведутся во внутреннем учёте без платёжных систем | `services/bank-service/internal/repository/disbursement`, `services/bank-service/internal/domain/loan` |
| Backend в браузере | Демо-режим web `VITE_API_MOCK=true` | `web/src/mock/` |
| Сервисы ФНС для клиента: ЛК ИП (`lkip2.nalog.ru`), ЛК юрлица (`lkul.nalog.ru`), ГИР БО (`bo.nalog.gov.ru`), выписка ЕГРЮЛ/ЕГРИП (`egrul.nalog.ru`), «Прозрачный бизнес» (`pb.nalog.ru`) | Только ссылки, открываются в новой вкладке; API этих сервисов не вызываются | `web/src/lib/external.ts` |

## PDF заявок на выплату партнёрского вознаграждения

- `github.com/go-pdf/fpdf v0.9.0` — MIT; генерация PDF внутри agent-service.
- `golang.org/x/image v0.43.0` — BSD-3-Clause; Go Regular встроен в PDF для кириллицы. Шрифт не загружается во время работы сервиса.

### go-pdf/fpdf — MIT

```text
MIT License

Copyright (c) 2021 The Go-PDF authors
Copyright (c) 2020 David Barnes
Copyright (c) 2017 Kurt Jung and contributors acknowledged in the documentation

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### Go Regular — Bigelow & Holmes

```text
These fonts were created by the Bigelow & Holmes foundry specifically for the
Go project. See https://blog.golang.org/go-fonts for details.

They are licensed under the same open source license as the rest of the Go
project's software:

Copyright (c) 2016 Bigelow & Holmes Inc.. All rights reserved.

Distribution of this font is governed by the following license. If you do not
agree to this license, including the disclaimer, do not distribute or modify
this font.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are met:

	* Redistributions of source code must retain the above copyright notice,
	  this list of conditions and the following disclaimer.

	* Redistributions in binary form must reproduce the above copyright notice,
	  this list of conditions and the following disclaimer in the documentation
	  and/or other materials provided with the distribution.

	* Neither the name of Google Inc. nor the names of its contributors may be
	  used to endorse or promote products derived from this software without
	  specific prior written permission.

DISCLAIMER: THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO,
THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE
ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS BE LIABLE
FOR ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL
DAMAGES (INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR
SERVICES; LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER
CAUSED AND ON ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY,
OR TORT (INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```
