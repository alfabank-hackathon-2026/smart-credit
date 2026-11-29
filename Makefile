.DEFAULT_GOAL := help

ENV_FILE ?= .env
ifneq (,$(wildcard $(ENV_FILE)))
include $(ENV_FILE)
export
endif

WITH_OBSERVABILITY ?= 0
OBSERVABILITY_COMPOSE := -f deploy/compose.observability.yml
OBSERVABILITY_SERVICES := otel-collector prometheus alertmanager loki jaeger grafana
AGENT_DEMO_DIR := .data/demo-agent-identity
# Keep subsequent local web/gateway rebuilds on the same upstream after demo-up.
AGENT_COMPOSE = $(if $(wildcard $(AGENT_DEMO_DIR)/private.pem),-f deploy/compose.agent-demo.yml)
COMPOSE = docker compose --env-file $(ENV_FILE) -f deploy/docker-compose.yml $(AGENT_COMPOSE) $(if $(filter 1,$(WITH_OBSERVABILITY)),$(OBSERVABILITY_COMPOSE))
POSTGRES_PORT ?= 5432
SCORING_PORT ?= 50051
BUREAU_PORT ?= 50053
OLLAMA_MODEL ?= qwen2.5:7b
SWAGGER_PORT ?= 8081
CLIENT_GATEWAY_PORT ?= $(or $(GATEWAY_PORT),8000)
BACKOFFICE_GATEWAY_PORT ?= 8001
AGENT_GATEWAY_PORT ?= 8002
AUTH_DATABASE_URL ?= postgres://auth_user:$(AUTH_DB_PASSWORD)@127.0.0.1:$(POSTGRES_PORT)/auth_db?sslmode=disable
WEB_PORT ?= 3000
BANK_DATABASE_URL ?= postgres://bank_user:$(BANK_DB_PASSWORD)@127.0.0.1:$(POSTGRES_PORT)/bank_db?sslmode=disable
CLIENT_DATABASE_URL ?= postgres://client_user:$(CLIENT_DB_PASSWORD)@127.0.0.1:$(POSTGRES_PORT)/client_db?sslmode=disable
GOOSE := go run github.com/pressly/goose/v3/cmd/goose@v3.24.1
AUTH_MIGRATIONS := services/auth/migrations
BANK_MIGRATIONS := services/bank-service/migrations
BANK_DEMO_SEED := services/bank-service/seeds/demo.sql
CLIENT_MIGRATIONS := services/client-service/migrations
AGENT_DATABASE_URL ?= postgres://agent_user:$(AGENT_DB_PASSWORD)@127.0.0.1:$(POSTGRES_PORT)/agent_db?sslmode=disable
AGENT_MIGRATIONS := services/agent-service/migrations
CONTRACT_GO_TOOLCHAIN ?= go1.27.1
OAPI_CODEGEN := GOTOOLCHAIN=$(CONTRACT_GO_TOOLCHAIN) go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.0
GOLANGCI_LINT := GOTOOLCHAIN=$(CONTRACT_GO_TOOLCHAIN) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
OPENAPI_OUTPUT_DIRS := \
	pkg/api/common \
	services/auth/internal/generated \
	services/client-service/internal/generated \
	services/bank-service/internal/generated \
	pkg/api/assistance \
	services/agent-service/internal/generated \
	services/client-service/internal/generated/assistance \
	services/client-service/internal/generated/assistanceinternal

.PHONY: help require-env gen gen-openapi lint docs-up docs-down docs-logs gateway-up gateway-down gateway-reload gateway-logs demo-up demo-reset infra-up infra-down infra-ps infra-logs bank-run bank-up bank-down bank-logs bank-db-up bank-db-down bank-db-status bank-demo-seed bank-submitted-smoke bank-info-smoke bank-outbox-test bank-decision-test bank-audit-test bank-catalog-test bank-offer-test bank-cancel-test bank-signing-test bank-offer-expiry-test
.PHONY: web-install web-gen web-dev web-mock web-build web-up web-down web-logs
.PHONY: client-up client-down client-logs client-test assistant-up assistant-down assistant-logs assistant-smoke bureau-up bureau-down bureau-logs bureau-smoke

.PHONY: auth-up auth-down auth-logs auth-keygen auth-dev-seed auth-dev-seed-test auth-db-up auth-db-down auth-db-status auth-db-test auth-test auth-smoke-test

.PHONY: agent-db-up agent-db-down agent-db-status agent-db-test agent-test agent-run agent-mocks
Q1_LOAD_PROFILE ?= smoke
Q1_NETWORK ?= $(or $(COMPOSE_PROJECT_NAME),smart-credit)_default
Q1_RECOVERY_DEPENDENCY ?= postgres

.PHONY: q1-smoke q1-recovery q1-load-http q1-load-credit q1-load-contract q1-load-grpc q1-load-kafka
.PHONY: check-go check-agent check-auth check-bank check-client check-scoring check-assistant check-web web-gen-check

# The local Go checks also run when a developer has an active Compose stack.
LOCAL_GO_TEST := env -u AGENT_TEST_DATABASE_URL -u AGENT_TEST_KAFKA_BROKERS \
	-u AUTH_TEST_DATABASE_URL -u AUTH_DOCKER_TEST_URL \
	-u BANK_DATABASE_URL -u BANK_TEST_KAFKA_BROKERS -u BANK_SCORING_TARGET \
	-u CLIENT_TEST_DATABASE_URL -u CLIENT_TEST_KAFKA_BROKERS go test -short

help:
	@echo 'make check-agent / check-auth / check-bank / check-client  Быстрые тесты выбранного Go-сервиса'
	@echo 'make check-go         Быстрые Go-тесты всего репозитория'
	@echo 'make check-scoring / check-assistant  Локальные проверки Python-сервиса'
	@echo 'make check-web        Проверить TS-контракты, сборку и unit-тесты web'
	@echo 'make web-gen-check    Сверить сгенерированные TS-типы с текущими OpenAPI'
	@echo 'Сначала: cp .env.example .env'
	@echo 'make WITH_OBSERVABILITY=1 demo-up  Запустить демо с наблюдаемостью'
	@echo 'make agent-db-up     Применить миграции agent-service'
	@echo 'make agent-db-test   Проверить схему на отдельной AGENT_TEST_DATABASE_URL'
	@echo 'make agent-test      Проверить agent-service на отдельной тестовой PostgreSQL'
	@echo 'make agent-run       Запустить agent-service локально'
	@echo 'make profile-seed-check Проверить профильные сиды и их связь с моками'
	@echo 'make gen              Сгенерировать код из всех контрактов'
	@echo 'make gen-openapi      Сгенерировать Go-код из OpenAPI'
	@echo 'make gen-proto        Сгенерировать Go/Python из protobuf'
	@echo 'make scoring-sync     Установить Python-окружение scoring'
	@echo 'make scoring-test     Проверить модель и gRPC'
	@echo 'make scoring-up       Собрать и запустить scoring в Docker'
	@echo 'make scoring-smoke    Проверить scoring из Python'
	@echo 'make assistant-up     Собрать и запустить assistant в Docker'
	@echo 'make assistant-smoke  Проверить оба gRPC-метода assistant'
	@echo 'make assistant-down   Остановить assistant'
	@echo 'make bureau-up        Собрать и запустить локальные моки БКИ'
	@echo 'make bureau-smoke     Проверить gRPC health и сценарии моков'
	@echo 'make bureau-down      Остановить моки БКИ'
	@echo 'make scoring-smoke-go Проверить scoring из Go'
	@echo 'make bank-scoring-smoke Проверить банковский adapter со scoring'
	@echo 'make bank-scoring-run CASE_ID=<uuid> Оценить подготовленное дело в bank_db'
	@echo 'make lint             Проверить Go-код линтерами и форматтерами'
	@echo 'make docs-up          Запустить Swagger UI для всех API'
	@echo 'make docs-down        Остановить и удалить Swagger UI'
	@echo 'make docs-logs        Показать логи Swagger UI'
	@echo 'make gateway-up       Запустить Gateway клиента/банка и Swagger UI'
	@echo 'make demo-up          Запустить полный демо-стенд: web, API, Swagger и сиды'
	@echo 'make demo-partner-up      Поднять стенд для передачи папки в банк'
	@echo 'make demo-partner-check   Пройти передачу папки и проверку доступа через три шлюза'
	@echo 'make demo-partner-loan    Оформить разовый кредит и платёж для APPLICATION_ID'
	@echo 'make demo-partner-browser Проверить кабинеты трёх ролей в Chrome'
	@echo 'make demo-servicing   Подготовить подписанные демодоговоры для показа'
	@echo 'make demo-servicing-verify   Сверить договоры, остатки и стартовые состояния'
	@echo 'make gateway-down     Остановить Gateway клиента/банка'
	@echo 'make gateway-smoke-test Проверить nginx и границы Gateway в отдельном стенде'
	@echo 'make gateway-reload   Проверить и перечитать конфигурацию nginx'
	@echo 'make gateway-logs     Показать логи gateway'
	@echo 'make infra-up         Запустить Postgres и Kafka, создать топики'
	@echo 'make infra-ps         Показать состояние контейнеров'
	@echo 'make infra-logs       Показать логи инфраструктуры'
	@echo 'make bank-run         Запустить bank-service локально'
	@echo 'make bank-up          Собрать и запустить bank-service в Docker'
	@echo 'make bank-down        Остановить и удалить контейнер bank-service'
	@echo 'make bank-logs        Показать логи bank-service'
	@echo 'make auth-db-up       Применить миграции auth_db'
	@echo 'make auth-up          Создать ключ, применить миграции и запустить auth в Docker'
	@echo 'make auth-dev-seed    Создать локальные учётки ANALYST, ADMIN и CLIENT в auth_db'
	@echo 'make auth-dev-seed-test Проверить seed в отдельной схеме auth_db'
	@echo 'make auth-down        Остановить auth, сохранив ключ и сессии'
	@echo 'make auth-logs        Показать логи auth'
	@echo 'make auth-keygen      Создать постоянный RSA-ключ в Docker volume'
	@echo 'make auth-db-down     Откатить миграцию auth_db'
	@echo 'make auth-db-status   Показать состояние миграций auth_db'
	@echo 'make auth-db-test     Проверить миграции в изолированной схеме auth_db'
	@echo 'make auth-test        Unit/SQL-тесты auth с race detector; нужен AUTH_TEST_DATABASE_URL'
	@echo 'make auth-smoke-test  Docker smoke auth/client/gateway в отдельном временном проекте'
	@echo 'make q1-smoke        Проверить доступ, восстановление, комментарии в БД и k6 smoke на изолированном стенде'
	@echo 'make q1-recovery     Проверить восстановление PostgreSQL или bureau на изолированном стенде'
	@echo 'make q1-load-http    Нагрузить HTTP API работающего Compose-стенда'
	@echo 'make q1-load-credit Нагрузить кредитный конвейер на изолированном стенде'
	@echo 'make q1-load-contract Проверить путь до подписания и демовыдачи'
	@echo 'make q1-load-grpc   Нагрузить gRPC scoring, bureau и assistant'
	@echo 'make q1-load-kafka  Проверить запись и чтение отдельного топика Kafka'
	@echo 'make bank-db-up       Применить миграции bank_db'
	@echo 'make bank-db-down     Откатить миграцию bank_db'
	@echo 'make bank-db-status   Показать состояние миграций bank_db'
	@echo 'make bank-demo-seed   Загрузить демоданные в bank_db'
	@echo 'make bank-submitted-smoke Отправить тестовое ApplicationSubmitted в client.events'
	@echo 'make bank-info-smoke APPLICATION_ID=<uuid> REQUEST_ID=<uuid> Ответить на запрос банка через client.events'
	@echo 'make bank-outbox-test Проверить порядок и повторы outbox на bank_db'
	@echo 'make bank-decision-test Проверить ручное и автоматическое решение на bank_db'
	@echo 'make bank-audit-test Проверить порядок и пагинацию истории дела на bank_db'
	@echo 'make bank-catalog-test Проверить версии и полный снимок каталога банка'
	@echo 'make bank-offer-test   Проверить ответы на оферты и дедупликацию'
	@echo 'make bank-cancel-test  Проверить отзыв заявки и дедупликацию'
	@echo 'make bank-signing-test Проверить подпись и демо-выдачу'
	@echo 'make bank-offer-expiry-test Проверить автоматическое истечение оферт'
	@echo 'make client-db-up     Применить миграции client_db'
	@echo 'make client-up        Собрать и запустить client-service в Docker'
	@echo 'make client-down      Остановить и удалить контейнер client-service'
	@echo 'make client-logs      Показать логи client-service'
	@echo 'make client-test      Все тесты client-service с PostgreSQL и race detector; нужен CLIENT_TEST_DATABASE_URL'
	@echo 'make client-db-down   Откатить миграцию client_db'
	@echo 'make client-db-status Показать состояние миграций client_db'
	@echo 'make infra-down       Остановить контейнеры, сохранив данные'
	@echo 'make demo-reset       Остановить стек и удалить его данные (тома БД, ключ, документы)'
	@echo 'make web-mock         Запустить web без backend (демо-данные в браузере)'
	@echo 'make web-dev          Запустить web с прокси /api на gateway'
	@echo 'make web-gen          Сгенерировать TS-типы web из OpenAPI'
	@echo 'make web-up           Собрать и запустить web (nginx) в Docker'

require-env:
	@test -f "$(ENV_FILE)" || { echo 'Создайте ENV_FILE по примеру .env.example' >&2; exit 1; }

check-go:
	$(LOCAL_GO_TEST) ./...

check-agent:
	$(LOCAL_GO_TEST) ./services/agent-service/...

check-auth:
	$(LOCAL_GO_TEST) ./services/auth/...

check-bank:
	$(LOCAL_GO_TEST) ./services/bank-service/... ./services/bureau-mocks/...

check-client:
	$(LOCAL_GO_TEST) ./services/client-service/...

check-scoring: scoring-lint scoring-test

check-assistant:
	PYTHONPATH=proto/gen/python uv run --project ml/assistant --locked python -m unittest discover -s ml/assistant/tests

check-web: web-gen-check web-build
	npm --prefix web test

gen: gen-openapi gen-proto

.PHONY: gen-proto gen-proto-check scoring-sync
scoring-sync:
	uv sync --project ml/scoring --locked

gen-proto:
	uv run --no-project --python 3.12.12 scripts/generate_proto.py

gen-proto-check:
	uv run --no-project --python 3.12.12 scripts/generate_proto.py --check

.PHONY: scoring-test scoring-lint scoring-run scoring-up scoring-down scoring-smoke scoring-smoke-go bank-scoring-smoke bank-scoring-run scoring-evaluate
SCORING_TARGET ?= 127.0.0.1:$(SCORING_PORT)
SCORING_PY := uv run --project ml/scoring --locked

scoring-test:
	$(SCORING_PY) pytest ml/scoring/tests

scoring-lint:
	$(SCORING_PY) ruff check --config ml/scoring/pyproject.toml ml/scoring/src ml/scoring/tests scripts/generate_proto.py scripts/scoring_smoke.py scripts/evaluate_scoring.py
	$(SCORING_PY) ruff format --check --config ml/scoring/pyproject.toml ml/scoring/src ml/scoring/tests scripts/generate_proto.py scripts/scoring_smoke.py scripts/evaluate_scoring.py

scoring-run:
	PYTHONPATH=proto/gen/python $(SCORING_PY) smart-credit-scoring

scoring-up: require-env
	$(COMPOSE) up -d --build --wait scoring

scoring-down: require-env
	$(COMPOSE) rm -sf scoring

scoring-smoke:
	PYTHONPATH=proto/gen/python $(SCORING_PY) python scripts/scoring_smoke.py --target $(SCORING_TARGET)

scoring-smoke-go:
	go run ./cmd/scoring-smoke --target $(SCORING_TARGET)

bank-scoring-smoke:
	BANK_SCORING_TARGET=$(SCORING_TARGET) go test ./services/bank-service/internal/client/scoring -run '^TestLiveScoringAdapter$$' -count=1 -v

bank-scoring-run: require-env
	@test -n "$(CASE_ID)" || { echo 'Укажите CASE_ID=<uuid>' >&2; exit 1; }
	BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go run ./services/bank-service/cmd/scoring-stage -case-id "$(CASE_ID)" -scoring-target "$(SCORING_TARGET)"

bank-submitted-smoke:
	go run ./services/bank-service/cmd/publish-submitted -brokers "$(or $(BANK_KAFKA_BROKERS),127.0.0.1:9092)" $(if $(APPLICATION_ID),-application-id "$(APPLICATION_ID)") $(if $(EVENT_ID),-event-id "$(EVENT_ID)") $(if $(filter 1 true,$(MISSING_DATA)),-missing-data)

bank-info-smoke:
	@test -n "$(APPLICATION_ID)" && test -n "$(REQUEST_ID)" || { echo 'Укажите APPLICATION_ID=<uuid> REQUEST_ID=<uuid>' >&2; exit 1; }
	go run ./services/bank-service/cmd/publish-submitted -brokers "$(or $(BANK_KAFKA_BROKERS),127.0.0.1:9092)" -application-id "$(APPLICATION_ID)" -info-request-id "$(REQUEST_ID)" $(if $(EVENT_ID),-event-id "$(EVENT_ID)") $(if $(CLIENT_EVENT_VERSION),-aggregate-version "$(CLIENT_EVENT_VERSION)")

bank-outbox-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/outbox -run '^TestRelayClaimsInAggregateOrderAndRecoversLease$$' -count=1 -v

bank-decision-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/case ./services/bank-service/internal/repository/decision -run '^(TestDecidePersistsOfferAuditOutboxAndReplay|TestAutomaticDecisionPersistsOfferAuditAndEvent|TestInfoRequestHTTPPostgres|TestV2ManualRequestSelectsFreshRequirementsAndReplays|TestAutomaticInfoRequestNormalizesNilArrays|TestV2WorkerPublishesRequirementsOnce)$$' -count=1 -v

bank-audit-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/case -run '^TestListAuditOrdersTiesAndKeepsInternalDetailsPrivate$$' -count=1 -v

bank-catalog-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/catalog -run '^TestPublishesFullCatalogOnlyWhenChanged$$' -count=1 -v

bank-offer-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/receive -run '^TestApplyOfferResponsesAtomically$$' -count=1 -v

bank-cancel-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/receive -run '^TestApplyCancellationAtomically$$' -count=1 -v

bank-signing-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/receive -run '^TestContractSignedAndDemoDisbursement$$' -count=1 -v

bank-offer-expiry-test: require-env
	@BANK_DATABASE_URL="$(BANK_DATABASE_URL)" go test ./services/bank-service/internal/repository/offerexpiry -run '^(TestExpiresAvailableOffersAtomicallyAndOnlyOnce|TestClientResponsesWinBeforeExpiryWorker|TestExpiryWorkerSkipsCaseLockedByClientResponse)$$' -count=1 -v

assistant-up: require-env
	$(COMPOSE) up -d --build --wait assistant

assistant-down: require-env
	$(COMPOSE) rm -sf assistant

assistant-logs: require-env
	$(COMPOSE) logs -f assistant

assistant-smoke: require-env
	$(COMPOSE) exec -T assistant .venv/bin/python /app/scripts/assistant_smoke.py --target unix:/run/smart-credit-assistant/bank/rpc.sock --timeout 30 --expect-version $(if $(strip $(LLM_MODEL)),$(LLM_MODEL),$(OLLAMA_MODEL))

BUREAU_TARGET ?= 127.0.0.1:$(BUREAU_PORT)

bureau-up: require-env
	$(COMPOSE) up -d --build --wait bureau-mocks

bureau-down: require-env
	$(COMPOSE) rm -sf bureau-mocks

bureau-logs: require-env
	$(COMPOSE) logs -f bureau-mocks

bureau-smoke:
	go run ./services/bureau-mocks/cmd/smoke --target $(BUREAU_TARGET)

scoring-evaluate:
	PYTHONPATH=proto/gen/python $(SCORING_PY) python scripts/evaluate_scoring.py --target $(SCORING_TARGET) --output /tmp/smart-credit-scoring-evaluation.json

gen-openapi:
	@mkdir -p services/agent-service/internal/generated/counteroffer services/client-service/internal/generated/counteroffer services/bank-service/internal/generated/counteroffer
	@mkdir -p pkg/api/partner services/agent-service/internal/generated/origination \
		services/client-service/internal/generated/origination services/bank-service/internal/generated/origination services/agent-service/internal/generated/settlements
	@mkdir -p pkg/api/workflow
	@mkdir -p services/client-service/internal/generated/credit services/bank-service/internal/generated/credit
	@mkdir -p $(OPENAPI_OUTPUT_DIRS)
	$(OAPI_CODEGEN) -config api/codegen/common.yaml api/common.yaml
	$(OAPI_CODEGEN) -config api/codegen/auth.yaml api/auth.yaml
	$(OAPI_CODEGEN) -config api/codegen/client.yaml api/client.yaml
	$(OAPI_CODEGEN) -config api/codegen/bank.yaml api/bank.yaml
	$(OAPI_CODEGEN) -config api/codegen/client-credit.yaml api/client-credit.yaml
	$(OAPI_CODEGEN) -config api/codegen/bank-credit.yaml api/bank-credit.yaml
	$(OAPI_CODEGEN) -config api/codegen/assistance-common.yaml api/assistance-common.yaml
	$(OAPI_CODEGEN) -config api/codegen/agent.yaml api/agent.yaml
	$(OAPI_CODEGEN) -config api/codegen/client-assistance.yaml api/client-assistance.yaml
	$(OAPI_CODEGEN) -config api/codegen/client-assistance-internal.yaml api/client-assistance-internal.yaml
	$(OAPI_CODEGEN) -config api/codegen/assistance-workflow.yaml api/assistance-workflow.yaml
	$(OAPI_CODEGEN) -config api/codegen/partner-common.yaml api/partner-common.yaml
	$(OAPI_CODEGEN) -config api/codegen/agent-origination.yaml api/agent-origination.yaml
	$(OAPI_CODEGEN) -config api/codegen/client-origination.yaml api/agent-origination.yaml
	$(OAPI_CODEGEN) -config api/codegen/bank-origination.yaml api/agent-origination.yaml
	$(OAPI_CODEGEN) -config api/codegen/agent-counteroffer.yaml api/agent-origination.yaml
	$(OAPI_CODEGEN) -config api/codegen/client-counteroffer.yaml api/agent-origination.yaml
	$(OAPI_CODEGEN) -config api/codegen/bank-counteroffer.yaml api/agent-origination.yaml
	$(OAPI_CODEGEN) -config api/codegen/partner-settlements.yaml api/partner-settlements.yaml

lint:
	$(GOLANGCI_LINT) run ./...

q1-smoke:
	python3 scripts/profile_v2_docker_smoke.py --quality --k6-smoke $(Q1_SMOKE_ARGS)

q1-recovery:
	python3 scripts/profile_v2_docker_smoke.py --recovery "$(Q1_RECOVERY_DEPENDENCY)" $(Q1_SMOKE_ARGS)

q1-load-http: require-env
	@K6_CLIENT_PASSWORD="$${K6_CLIENT_PASSWORD:-$$AUTH_DEV_CLIENT_PASSWORD}" \
	K6_ANALYST_PASSWORD="$${K6_ANALYST_PASSWORD:-$$AUTH_DEV_ANALYST_PASSWORD}" \
	docker run --rm --network "$(Q1_NETWORK)" \
	  -e BASE_URL=http://gateway:8080 -e LOAD_PROFILE="$(Q1_LOAD_PROFILE)" \
	  -e K6_CLIENT_PASSWORD -e K6_ANALYST_PASSWORD -e K6_CLIENT_EMAILS -e K6_ANALYST_EMAIL \
	  -e K6_HTTP_TIMEOUT \
	  -e K6_ACTIVE_USERS -e Q1_LOAD_DURATION -e K6_THINK_TIME -e K6_HTTP_MODE -e K6_PRODUCT_ID -e K6_CREDIT_FLOW -e K6_CREDIT_FINISH -e K6_CREDIT_VUS \
	  -v "$(CURDIR)/scripts/quality:/qa:ro" grafana/k6:1.4.0 run /qa/client-load.js

q1-load-credit:
	python3 scripts/profile_v2_docker_smoke.py --k6-flow "$(Q1_LOAD_PROFILE)" $(Q1_SMOKE_ARGS)

q1-load-contract:
	python3 scripts/profile_v2_docker_smoke.py --k6-flow "$(Q1_LOAD_PROFILE)" --k6-contract $(Q1_SMOKE_ARGS)

K6_GRPC_SERVICE ?= all
q1-load-grpc:
ifneq ($(K6_GRPC_SERVICE),assistant)
	docker run --rm --network "$(Q1_NETWORK)" \
	  -e LOAD_PROFILE="$(Q1_LOAD_PROFILE)" -e K6_ACTIVE_USERS -e Q1_LOAD_DURATION -e K6_THINK_TIME \
	  -e K6_GRPC_SERVICE -e K6_GRPC_TIMEOUT -e K6_SCORING_ADDR -e K6_BUREAU_ADDR \
	  -v "$(CURDIR)/scripts/quality:/repo/scripts/quality:ro" -v "$(CURDIR)/proto:/repo/proto:ro" \
	  -v "$(CURDIR)/seed/scoring:/repo/seed/scoring:ro" \
	  grafana/k6:1.4.0 run /repo/scripts/quality/grpc-load.js
endif
ifneq ($(filter all assistant,$(K6_GRPC_SERVICE)),)
	$(COMPOSE) run --rm --no-deps -T \
	  -e K6_ASSISTANT_MODE -e K6_ACTIVE_USERS -e K6_THINK_TIME -e K6_GRPC_TIMEOUT \
	  -e LOAD_PROFILE="$(Q1_LOAD_PROFILE)" -e Q1_LOAD_DURATION \
	  -v "$(CURDIR)/scripts/quality/assistant_load.py:/qa/assistant_load.py:ro" \
	  -v "$(CURDIR)/ml/assistant/tests/fixtures/help-smoke.json:/qa/help-smoke.json:ro" \
	  assistant .venv/bin/python /qa/assistant_load.py
endif

q1-load-kafka:
	docker run --rm --network "$(Q1_NETWORK)" \
	  -e KAFKA_TOPIC=smart-credit-q1-$$(python3 -c 'import secrets; print(secrets.token_hex(8))') \
	  -e KAFKA_BROKERS -e KAFKA_VUS -e KAFKA_BATCHES -e KAFKA_BATCH_SIZE -e KAFKA_BATCH_PAUSE \
	  -e KAFKA_PARTITIONS -e KAFKA_PAYLOAD_BYTES \
	  -v "$(CURDIR)/scripts/quality:/qa:ro" mostafamoradian/xk6-kafka:2.2.0 run /qa/kafka-load.js

docs-up: require-env
	$(COMPOSE) up -d --wait swagger-ui
	@echo 'Swagger UI: http://localhost:$(SWAGGER_PORT)'

docs-down: require-env
	$(COMPOSE) rm -sf swagger-ui

docs-logs: require-env
	$(COMPOSE) logs -f swagger-ui

gateway-up: require-env
	$(COMPOSE) up -d --wait swagger-ui client-gateway backoffice-gateway agent-gateway
	@echo 'Client Gateway: http://localhost:$(CLIENT_GATEWAY_PORT)/api/client/'
	@echo 'Backoffice Gateway: http://localhost:$(BACKOFFICE_GATEWAY_PORT)/api/backoffice/'
	@echo 'Agent Gateway: http://localhost:$(AGENT_GATEWAY_PORT)/api/agent/'
	@echo 'Swagger UI: http://localhost:$(SWAGGER_PORT)'

gateway-down: require-env
	$(COMPOSE) rm -sf client-gateway backoffice-gateway agent-gateway

gateway-reload: require-env
	$(COMPOSE) exec client-gateway nginx -t
	$(COMPOSE) exec backoffice-gateway nginx -t
	$(COMPOSE) exec agent-gateway nginx -t
	$(COMPOSE) exec client-gateway nginx -s reload
	$(COMPOSE) exec backoffice-gateway nginx -s reload
	$(COMPOSE) exec agent-gateway nginx -s reload

gateway-logs: require-env
	$(COMPOSE) logs -f client-gateway backoffice-gateway agent-gateway

.PHONY: gateway-smoke-test
gateway-smoke-test:
	python3 scripts/gateway_docker_smoke.py

.PHONY: observability-config observability-up
observability-config:
	docker compose --env-file $(ENV_FILE) -f deploy/docker-compose.yml $(OBSERVABILITY_COMPOSE) config --quiet

observability-up:
	docker compose --env-file $(ENV_FILE) -f deploy/docker-compose.yml $(OBSERVABILITY_COMPOSE) up -d $(OBSERVABILITY_SERVICES)

.PHONY: demo-agent-identity demo-agent-up demo-partner-up demo-partner-check demo-partner-loan demo-partner-commission demo-partner-browser
.PHONY: demo-servicing demo-servicing-verify
demo-up demo-agent-up demo-partner-up: AGENT_COMPOSE := -f deploy/compose.agent-demo.yml
demo-agent-identity:
	@python3 -m scripts.demo_agent_identity "$(AGENT_DEMO_DIR)"

demo-agent-up: demo-agent-identity agent-db-up
	@AUTH_DEV_AGENT_PASSWORD="$${AUTH_DEV_AGENT_PASSWORD:-$$(cat "$(AGENT_DEMO_DIR)/password")}" go run ./services/auth/cmd/dev-seed
	@$(COMPOSE) exec -T postgres psql -X -v ON_ERROR_STOP=1 -U postgres -d auth_db < services/agent-service/seeds/demo.sql
	$(COMPOSE) up -d --build --wait agent-service

demo-up demo-partner-up: require-env demo-agent-identity
	$(if $(filter 1,$(WITH_OBSERVABILITY)),@$(MAKE) observability-up)
	@$(MAKE) infra-up
	@$(MAKE) client-up
	@$(MAKE) demo-agent-up
	@$(MAKE) scoring-up
	@$(MAKE) bureau-up
	@# Loan processing can start while the optional language model is warming up.
	@$(COMPOSE) up -d --build assistant
	@$(MAKE) bank-up
	@$(MAKE) bank-demo-seed
	@$(MAKE) gateway-up
	@$(MAKE) web-up
	$(if $(filter demo-up,$@),@$(MAKE) demo-servicing)
	@echo 'Swagger: http://localhost:$(SWAGGER_PORT)'

demo-partner-check: require-env
	@AUTH_DEV_AGENT_PASSWORD="$${AUTH_DEV_AGENT_PASSWORD:-$$(cat "$(AGENT_DEMO_DIR)/password")}" python3 -m scripts.partner_origination_journey

demo-partner-commission: require-env
	@AUTH_DEV_AGENT_PASSWORD="$${AUTH_DEV_AGENT_PASSWORD:-$$(cat "$(AGENT_DEMO_DIR)/password")}" python3 -m scripts.partner_commission_journey

demo-partner-loan: require-env
	@python3 -m scripts.partner_loan_journey "$${APPLICATION_ID:?Set APPLICATION_ID to the confirmed mixed application}" --state-dir .data/partner-loan-check

demo-partner-browser: require-env
	@AUTH_DEV_AGENT_PASSWORD="$${AUTH_DEV_AGENT_PASSWORD:-$$(cat "$(AGENT_DEMO_DIR)/password")}" E2E_PARTNER_LIVE=1 npm --prefix web run e2e -- --project=api live-partner-origination.spec.ts

demo-servicing: require-env
	@AUTH_DEV_SERVICING_PROFILES=1 go run ./services/auth/cmd/dev-seed
	@mkdir -p .data/servicing-demo
	@go build -o .data/servicing-demo/fixture ./services/bank-service/cmd/servicing-demo-fixture
	@python3 -m scripts.servicing_demo

demo-servicing-verify: require-env
	@python3 -m scripts.servicing_demo --verify

infra-up: require-env
	$(COMPOSE) up -d --wait postgres kafka
	$(COMPOSE) exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:19092 --create --if-not-exists --topic client.events --partitions 1 --replication-factor 1
	$(COMPOSE) exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:19092 --create --if-not-exists --topic bank.events --partitions 1 --replication-factor 1
	$(COMPOSE) exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:19092 --create --if-not-exists --topic client.assistance.events --partitions 1 --replication-factor 1
	$(COMPOSE) exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:19092 --create --if-not-exists --topic agent.events --partitions 1 --replication-factor 1
	@for topic in partner.origination.agent partner.origination.client partner.intake.bank partner.intake.client partner.settlements.bank partner.settlements.agent; do \
		$(COMPOSE) exec -T kafka /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:19092 --create --if-not-exists --topic $$topic --partitions 1 --replication-factor 1 || exit 1; \
	done

infra-down: require-env
	$(COMPOSE) down

demo-reset: require-env
	$(COMPOSE) down --volumes --remove-orphans

infra-ps: require-env
	$(COMPOSE) ps

infra-logs: require-env
	$(COMPOSE) logs -f postgres kafka

bank-run: require-env
	go run ./services/bank-service/cmd/service

bank-up: require-env
	$(COMPOSE) up -d --wait postgres
	$(GOOSE) -dir $(BANK_MIGRATIONS) postgres "$(BANK_DATABASE_URL)" up
	$(COMPOSE) up -d --build --wait bank-service

bank-down: require-env
	$(COMPOSE) rm -sf bank-service

bank-logs: require-env
	$(COMPOSE) logs -f bank-service

bank-db-up: require-env
	$(GOOSE) -dir $(BANK_MIGRATIONS) postgres "$(BANK_DATABASE_URL)" up

bank-db-down: require-env
	$(GOOSE) -dir $(BANK_MIGRATIONS) postgres "$(BANK_DATABASE_URL)" down

bank-db-status: require-env
	$(GOOSE) -dir $(BANK_MIGRATIONS) postgres "$(BANK_DATABASE_URL)" status

bank-demo-seed: bank-db-up
	$(COMPOSE) exec -T postgres sh -c 'PGPASSWORD="$$BANK_DB_PASSWORD" psql -h 127.0.0.1 -U bank_user -d bank_db -v ON_ERROR_STOP=1' < $(BANK_DEMO_SEED)

client-up: auth-up
	$(COMPOSE) up -d --wait postgres
	$(GOOSE) -dir $(CLIENT_MIGRATIONS) postgres "$(CLIENT_DATABASE_URL)" up
	$(COMPOSE) up -d --build --wait client-service

client-down: require-env
	$(COMPOSE) rm -sf client-service

client-logs: require-env
	$(COMPOSE) logs -f client-service

client-test:
	@test -n "$$CLIENT_TEST_DATABASE_URL" || { echo 'Задайте CLIENT_TEST_DATABASE_URL для отдельной тестовой PostgreSQL; полный прогон без БД запрещён.' >&2; exit 1; }
	go test -race -count=1 -timeout=5m ./services/client-service/...

client-db-up: require-env
	$(GOOSE) -dir $(CLIENT_MIGRATIONS) postgres "$(CLIENT_DATABASE_URL)" up

client-db-down: require-env
	$(GOOSE) -dir $(CLIENT_MIGRATIONS) postgres "$(CLIENT_DATABASE_URL)" down

client-db-status: require-env
	$(GOOSE) -dir $(CLIENT_MIGRATIONS) postgres "$(CLIENT_DATABASE_URL)" status

auth-db-up: require-env
	@$(GOOSE) -dir $(AUTH_MIGRATIONS) postgres "$(AUTH_DATABASE_URL)" up

auth-db-down: require-env
	@$(GOOSE) -dir $(AUTH_MIGRATIONS) postgres "$(AUTH_DATABASE_URL)" down

auth-db-status: require-env
	@$(GOOSE) -dir $(AUTH_MIGRATIONS) postgres "$(AUTH_DATABASE_URL)" status

auth-db-test: require-env
	@AUTH_TEST_DATABASE_URL="$(AUTH_DATABASE_URL)" go test -count=1 ./services/auth/migrations

auth-test:
	@test -n "$$AUTH_TEST_DATABASE_URL" || { echo 'Задайте AUTH_TEST_DATABASE_URL для отдельной тестовой PostgreSQL.' >&2; exit 1; }
	go test -race -count=1 -timeout=5m -skip '^TestDockerAuthClientIntegration$$' ./services/auth/...

auth-smoke-test:
	python3 scripts/auth_docker_smoke.py

auth-keygen: require-env
	$(COMPOSE) build auth
	$(COMPOSE) run --rm --no-deps --entrypoint sh auth -c 'if test -f "$$AUTH_JWT_PRIVATE_KEY_PATH"; then echo "Existing RSA signing key retained"; else exec /usr/local/bin/keygen -out "$$AUTH_JWT_PRIVATE_KEY_PATH"; fi'

auth-up: auth-keygen
	$(COMPOSE) up -d --wait postgres
	@$(GOOSE) -dir $(AUTH_MIGRATIONS) postgres "$(AUTH_DATABASE_URL)" up
	$(COMPOSE) up -d --wait auth

auth-dev-seed: require-env
	@go run ./services/auth/cmd/dev-seed

auth-dev-seed-test: require-env
	@AUTH_TEST_DATABASE_URL="$(AUTH_DATABASE_URL)" go test -count=1 ./services/auth/internal/devseed

auth-down: require-env
	$(COMPOSE) rm -sf auth

auth-logs: require-env
	$(COMPOSE) logs -f auth

web-install:
	npm --prefix web ci

web-gen:
	npm --prefix web run gen

web-gen-check:
	@test -x web/node_modules/.bin/openapi-typescript || { echo 'Установите зависимости командой make web-install' >&2; exit 1; }
	@set -eu; \
	tmp_dir=$$(mktemp -d "$${TMPDIR:-/tmp}/smart-credit-web-gen.XXXXXXXX"); \
	trap 'rm -rf "$$tmp_dir"' EXIT; \
	mkdir -p "$$tmp_dir/web/src/api/generated"; \
	cp web/package.json "$$tmp_dir/web/package.json"; \
	ln -s "$(CURDIR)/api" "$$tmp_dir/api"; \
	ln -s "$(CURDIR)/web/node_modules" "$$tmp_dir/web/node_modules"; \
	npm --prefix "$$tmp_dir/web" run gen; \
	diff -ru web/src/api/generated "$$tmp_dir/web/src/api/generated"

web-dev:
	npm --prefix web run dev

web-mock:
	npm --prefix web run dev:mock

web-build:
	npm --prefix web run build

web-up: require-env
	$(if $(AGENT_COMPOSE),@python3 -m scripts.demo_login_accounts)
	$(COMPOSE) up -d --build --wait web
	$(if $(AGENT_COMPOSE),@$(COMPOSE) exec -T web nginx -s reload)
	@echo 'Web: http://localhost:$(WEB_PORT)'

web-down: require-env
	$(COMPOSE) rm -sf web

web-logs: require-env
	$(COMPOSE) logs -f web

.PHONY: profile-seed-check
profile-seed-check:
	go test ./seed/profile-requirements ./services/bureau-mocks/internal/persona ./services/bureau-mocks/internal/grpcserver

agent-db-up: require-env
	@$(GOOSE) -dir $(AGENT_MIGRATIONS) postgres "$(AGENT_DATABASE_URL)" up

agent-db-down: require-env
	$(GOOSE) -dir $(AGENT_MIGRATIONS) postgres "$(AGENT_DATABASE_URL)" down

agent-db-status: require-env
	$(GOOSE) -dir $(AGENT_MIGRATIONS) postgres "$(AGENT_DATABASE_URL)" status

agent-db-test:
	@test -n "$$AGENT_TEST_DATABASE_URL" || { echo 'Задайте AGENT_TEST_DATABASE_URL для отдельной тестовой PostgreSQL.' >&2; exit 1; }
	go test -race -count=1 -timeout=2m ./services/agent-service/migrations

agent-test:
	@test -n "$$AGENT_TEST_DATABASE_URL" || { echo 'Задайте AGENT_TEST_DATABASE_URL для отдельной тестовой PostgreSQL.' >&2; exit 1; }
	go test -race -count=1 -timeout=2m ./services/agent-service/...

agent-run: require-env
	go run ./services/agent-service/cmd/service

agent-mocks:
	go generate ./services/agent-service/internal/repository/assistance ./services/agent-service/internal/usecase/assistance/receive ./services/agent-service/internal/consumer/clientassistance ./services/agent-service/internal/http/health ./services/agent-service/internal/http ./services/agent-service/internal/http/middleware/auth ./services/agent-service/internal/usecase/assignment/dispatch ./services/agent-service/internal/worker/dispatch ./services/agent-service/internal/usecase/assignment/read ./services/agent-service/internal/http/assignment ./services/agent-service/internal/client/clientservice ./services/agent-service/internal/usecase/assignment/respond ./services/agent-service/internal/usecase/assignment/expire ./services/agent-service/internal/worker/expiration ./services/agent-service/internal/worker/outbox ./services/agent-service/internal/infra/kafka ./services/agent-service/internal/usecase/assignment/activate ./services/agent-service/internal/worker/activation
