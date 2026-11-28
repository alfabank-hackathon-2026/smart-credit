# Обновление документации проекта

Срез документации: `824e1eb` от 28 ноября 2026 года. Сохранены прежние точки входа — корневой README, README сервисов, архитектура, модель данных, тестовые сценарии и PlantUML/SVG. Изменения этого прохода затрагивают документацию и описательные метаданные OpenAPI; бизнес-код, paths/schemas/security контрактов не меняются.

## Откуда начинается проверка

Последняя полная сверка README/диаграмм — `00ef1b6` (`docs: align READMEs with the current code and demo scenario`, 26 октября 2026 года). Ей предшествовала перерисовка PlantUML в `b828d5f`. Позднее `5b9ad11` точечно обновил gateway в `ARCHITECTURE.md`, а несколько feature-коммитов дополнили отдельные README; это не было полным проходом проекта.

Диапазон `00ef1b6..824e1eb` содержит **186 коммитов: 107 обычных и 79 merge-коммитов**. Совокупный diff — 1453 файлов. История сопоставлена с текущими сервисами, миграциями, HTTP/gRPC/event-контрактами, frontend, Compose/CI и проверочными скриптами. Ниже сохранён полный реестр коммитов, чтобы следующую сверку начинать с определённого среза. Сообщения приведены в исходном виде; merge-коммиты выделены отдельно, чтобы не считать одну feature дважды.

## Что изменилось и где описано

| Область | Изменения после прежней документации | Актуальная документация |
|---|---|---|
| Архитектура | Три gateway, agent-service/agent_db, четыре Kafka-топика, сервисный internal API, S3. | [Архитектура](ARCHITECTURE.md), [диаграммы](diagrams/README.md). |
| Auth и агент | Роль AGENT без org_id/can_submit, личный и отдельный сервисный JWT, consent/grants; durable queue, слоты, activation retry/timeouts, повтор назначения после decline/expiry. | [Auth](../services/auth/README.md), [agent-service](../services/agent-service/README.md). |
| Клиентское сопровождение | Потребности, рекомендации продуктов, подтверждаемые пакеты, дозапрос/проверка PDF, перенос к новой заявке, история и подтверждённые milestones/монеты 60+40. | [Workflow](AGENT_WORKFLOW.md), [client-service](../services/client-service/README.md). |
| Контракты | Дополнения client/bank-credit, client-assistance/internal, agent, assistance-workflow/shared; события AssistanceEvent и кредитные команды/снимки, generated Go/TS/Python. | [Реестр API](../api/README.md). |
| Кредиты | SINGLE/NON_REVOLVING_LINE, обеспечение, атомарное открытие/выдача/погашение, дифференцированный график, ACT/365, резервы, неизменяемые проводки и отдельная client_loans проекция. | [Bank](../services/bank-service/README.md), [модель данных](DATA_MODEL.md). |
| Документы | Приватный MinIO/S3, explicit legacy migration, object registry/cleanup, документы сопровождения до заявки, PDF preview. | [Client](../services/client-service/README.md), [deploy](../deploy/README.md). |
| Профиль и оценка | Согласование налоговых полей ИП/ООО, financial reply/mock источники, расширенные условия финансирования, актуальность вариантов и сравнение предложений. | [Assessment v2](ASSESSMENT_V2.md), [аудит источников](SOURCE_FIRST_AUDIT.md). |
| Assistant и web | Три live-кабинета, история и монеты, чат/ограниченная история, help-compose-v1 и повторная валидация фактов, Guide/покрытие покупки, бюджеты 60/70/90/95s, loan-term UI до 36 мес. | [Web](../web/README.md), [assistant](../ml/assistant/README.md), [runbook](ASSESSMENT_RUNBOOK.md). |
| Телеметрия | OTLP traces/metrics/logs, Go/Python instrumentation, Kafka/SQL/workers/agent, Collector→Prometheus/Jaeger/Loki, Grafana dashboards/alerts, recovery при сбое экспортёра. | [Наблюдаемость](../deploy/observability/README.md). |
| Нагрузка и качество | HTTP/gRPC/Kafka/credit journey, профили smoke/normal/step/spike/soak, отчёты и fault/recovery, UI browser CI. | [Q1](../scripts/quality/README.md), [сценарии проверок](TEST_SCENARIOS.md). |
| Эксплуатация и CI | Pinned MinIO build, восстановленные сервисные CI workflow, self-hosted deploy после CI main, проверка SHA перед deploy, server overlays/backup ограничения, комментарии таблиц и reconciliation старых migrations. | [Финальный сервер](../deploy/server/README.final.md), migration READMEs четырёх сервисов. |
| Дополнения свежего main | Реализованные партнёрские досье/приватные документы и рублёвые расчёты, общий календарный график BANK-01, привязка подписи к оферте, 12 подписанных demo-профилей, реестр кредитов аналитика и локальный runner проверок. | [API](../api/README.md), [assessment](ASSESSMENT_V2.md), [профили](SERVICING_DEMO.md). |

## Диаграммы

Пересобраны 10 существовавших схем. Добавлены 8: `agent-flow`, `agent-db`, `agent-context` (C4 L1), `agent-containers` (C4 L2), `assistance-db`, `loan-servicing`, `loan-db`, `observability`. Все 18 имеют `.puml` и `.svg`; [каталог](diagrams/README.md) объясняет назначение и сборку. Обе C4-схемы, путь сопровождения и модель agent_db встроены в README агента. Показаны реальные владельцы данных и FK, отдельные публичные/сервисные JWT, подтверждение клиента и продолжение сценария после выдачи.

## Границы сверки и известные ограничения

Это описание текущего кода, а не новый отчёт о состоянии публичного сервера или производительности. При обновлении не выполнялись production deploy, нагрузочный прогон, генерация настоящей моделью и полный Docker E2E. Синтетические источники, отсутствие OCR/реальных переводов и юридической подписи остаются границами MVP.

Выявленные расхождения сохранены явно:

- `q1-load-http` и runner `--k6-flow` ещё используют DNS `gateway`, удалённый при разделении входов; [Q1 README](../scripts/quality/README.md) даёт рабочий прямой запуск через web.
- Локальный demo-overlay автоматически не включает OTLP environment агента; final-overlay включает. [Инструкция](../deploy/observability/README.md) показывает различие и проверку.
- Финальный сервер требует отдельной подготовки identity/слотов агента и проверки loan-event flags; deploy smoke не является полным агентским E2E. Автоматический backup не включает S3 volume — [ограничения](../deploy/server/README.final.md).
- Runtime поддерживает `sme-profile-v2`, но enum общей OpenAPI-схемы ещё содержит только v1. Это исходный schema-разрыв, зафиксированный в [аудите](SOURCE_FIRST_AUDIT.md); описательные правки не расширяют wire contract.
- Старый PostgreSQL volume не создаст agent_db автоматически; нужен отдельный upgrade новой роли/БД перед миграциями. Нельзя повторно запускать полный init-скрипт поверх заполненных трёх БД.


## Выполненные проверки этого обновления

- Все локальные ссылки, якоря и code fences изменённых Markdown проверены; `git diff --check` проходит.
- PlantUML `1.2026.8` принимает все 18 исходников; SVG пересобраны. Повторная сборка во временный каталог совпала побайтно; новые схемы и общие карты просмотрены после растеризации.
- Прочитаны все 15 OpenAPI/schema-файлов, разрешены 1555 локальных `$ref`. В пяти изменённых спецификациях различается только `info`; генерация TypeScript для них дала файлы, совпадающие с сохранёнными типами.
- `docker compose --env-file .env.example -f deploy/docker-compose.yml -f deploy/compose.agent-demo.yml -f deploy/compose.observability.yml config --quiet` проходит без чтения локального `.env` и без запуска стенда.
- `python3 -B -m unittest discover -s deploy/server -p 'test_*.py' -v`: на свежем main прошли 11 тестов.
- После слияния main прошли `go test ./pkg/creditcalc ./pkg/assessment`: календарные графики и assessment согласованы с новой финансовой политикой.

На предыдущем срезе `5df6895` был запущен `make all-test` (в новом main runner уже удалён откатом), но полный прогон не завершился: Docker недоступен, а загрузка golangci-lint упёрлась в DNS/network среды. Нагрузка, настоящая модель, полный Docker E2E и удалённый стенд этим набором проверок не подтверждаются. Удаление старого `AGENT_ASSIGNMENT_INTEGRATION_PLAN.md` из main сохранено; актуальные ссылки ведут на workflow и тестовые сценарии.

После слияния `824e1eb` сохранены обновлённые архитектура, runbook и тестовые сценарии ветки документации; удалённые в main старые review-отчёты/логи не восстановлены. Grafana дополнительно сверена с работающим сервером: шесть provisioned-дашбордов совпадают с файлами ветки. Перенесена конфигурация публичного HTTPS-маршрута `/grafana/`, включая root URL, обработку подпапки и WebSocket-прокси; прямой порт 3001 остаётся на loopback. Публичный health, страница входа, JavaScript и обязательная авторизация проверяются `scripts/grafana_public_smoke.py`. Установленные файлы deployer и отдельного публичного edge описаны в инструкции финального сервера.

## Реестр обычных коммитов

| Коммит | Дата | Исходное сообщение | Области изменения |
|---|---|---|---|
| `ac122d7` | 2026-10-26 | feat: finalize user-facing demo and publish sample documents | `.gitignore`, `README.md`, `demo`, `deploy/docker`, `docs` и др. |
| `565f3c0` | 2026-11-23 | docs: add draft TZ2 | `TZ2.md` |
| `c58fc53` | 2026-11-23 | docs: clarify agent scope and product selection | `TZ2.md` |
| `baae2c4` | 2026-11-24 | fix: fixed symbol limits + ui components bugs | `api`, `services/bank-service`, `services/client-service`, `web` |
| `c0efdd4` | 2026-11-23 | fix: resolve Go lint violations | `.golangci.yml`, `cmd`, `pkg`, `services/auth`, `services/bank-service` и др. |
| `8577a68` | 2026-11-23 | tz review | `docs` |
| `d3b0a9b` | 2026-11-23 | docs: incorporate TZ2 review and implementation tasks | `TZ2.md` |
| `4b649b4` | 2026-11-24 | feat(contracts): add agent assignment APIs and generated types | `Makefile`, `api`, `pkg`, `proto/assistance`, `proto/gen` и др. |
| `7c9f515` | 2026-11-24 | fix(auth): wait for gateway upstream readiness in docker smoke | `services/auth` |
| `ca71c4a` | 2026-11-24 | feat(agent-service): add database schema and migrations | `.env.example`, `Makefile`, `deploy/docker-compose.yml`, `deploy/postgres`, `services/agent-service` |
| `43f56d9` | 2026-11-24 | feat(auth): add AGENT role to database schema | `services/auth` |
| `2ad4a44` | 2026-11-24 | feat(auth): support AGENT access tokens | `services/auth` |
| `e92880c` | 2026-11-24 | test(auth): cover AGENT session lifecycle and /auth/me | `services/auth` |
| `98055a6` | 2026-11-24 | feat(contracts): add AGENT role to auth OpenAPI schema | `api`, `pkg`, `services/auth`, `web` |
| `90ecfb9` | 2026-11-24 | feat(agent-service): consume assistance events and persist request queue | `.env.example`, `Makefile`, `api`, `go.mod`, `go.sum` и др. |
| `be06545` | 2026-11-24 | test(auth): cover AGENT in Docker smoke test and verify seed after migration | `services/auth` |
| `b2b73fd` | 2026-11-24 | feat(observability): add O1 telemetry and Grafana dashboards | `Makefile`, `deploy/README.md`, `deploy/compose.observability.yml`, `deploy/docker`, `deploy/observability` и др. |
| `52871ec` | 2026-11-24 | fix: make lint error | `services/agent-service` |
| `2a061c2` | 2026-11-24 | fix | `.env.example`, `.github`, `.gitignore`, `.golangci.yml`, `Makefile` и др. |
| `6c40b9e` | 2026-11-24 | fix: final fix all conficts to merge | `go.mod`, `go.sum` |
| `4cd99ef` | 2026-11-24 | feat: update contracts and add new tz | `Makefile`, `api`, `pkg`, `proto/common`, `proto/events` и др. |
| `5b9ad11` | 2026-11-24 | feat: decompose Gateway client and bank | `.env.example`, `.github`, `Makefile`, `README.md`, `api` и др. |
| `df69355` | 2026-11-24 | feat(client-service): add credit needs and assistance requests | `api`, `services/client-service`, `web` |
| `c9fcb4d` | 2026-11-24 | docs: new tz | `TZ_Pravki.md` |
| `b70bcac` | 2026-11-24 | feat: add agent assistance workflows | `web` |
| `842886a` | 2026-11-26 | feat: add s3 object storage seaweedfs/bugfixes and improvement at web | `.env.example`, `.gitignore`, `Makefile`, `README.md`, `THIRD_PARTY_NOTICES.md` и др. |
| `029c947` | 2026-11-26 | fix: fixed ui bugs at 320px, fixed save history after reload | `.github`, `web` |
| `992b543` | 2026-11-24 | feat(client-service): support financing modes, collateral, and offer terms | `services/client-service` |
| `48d947c` | 2026-11-24 | feat(client-service): add loan projection and read API | `services/client-service` |
| `7d649ea` | 2026-11-24 | feat(agent): add JWT authorization and CI | `.env.example`, `.github`, `Makefile`, `services/agent-service` |
| `99aa1ce` | 2026-11-24 | feat(agent): add queue dispatch worker and slot reservation | `.env.example`, `Makefile`, `services/agent-service` |
| `29a49cb` | 2026-11-25 | feat(client-service): add loan tranche and repayment requests | `services/client-service` |
| `65183d2` | 2026-11-25 | feat(client-service): add assistance grant access check | `services/client-service` |
| `83ae89b` | 2026-11-25 | feat(qa): add Q1 load tests and dashboards | `Makefile`, `README.md`, `deploy/observability`, `scripts/profile_v2_docker_smoke.py`, `scripts/quality` и др. |
| `202f079` | 2026-11-25 | fix: rename migration | `services/client-service` |
| `c5a31ad` | 2026-11-25 | feat(client-service): activate assistance grants and sync assignment events | `services/client-service` |
| `6a32e59` | 2026-11-25 | feat(agent): implement assignment list and get endpoints | `.env.example`, `Makefile`, `deploy/docker-compose.yml`, `deploy/nginx`, `scripts/gateway_docker_smoke.py` и др. |
| `31f59ea` | 2026-11-25 | fix(client): resolve duplicate migration version | `services/client-service` |
| `c1d0da6` | 2026-11-25 | fix(ci): wait for gateway upstream readiness | `scripts/gateway_docker_smoke.py` |
| `262716b` | 2026-11-25 | Add GitHub Actions deployment for the final server | `.github`, `deploy/server` |
| `9902f50` | 2026-11-25 | Make legacy server deployment manual | `.github`, `deploy/server` |
| `fad6918` | 2026-11-25 | fix(client-service): restore unique migration versions | `services/client-service` |
| `80b237e` | 2026-11-25 | feat(agent): add assignment responses and offer expiration | `Makefile`, `services/agent-service` |
| `acc0315` | 2026-11-25 | feat(agent): add assignment responses and offer expiration | `=`, `services/agent-service` |
| `f78c2a9` | 2026-11-25 | feat: add finace in catalog | `services/bank-service` |
| `3201857` | 2026-11-25 | feat(agent): add outbox relay for assignment events | `Makefile`, `services/agent-service` |
| `25b45c4` | 2026-11-25 | feat(agent-service): implement assignment activation worker | `Makefile`, `services/agent-service` |
| `8cfdf1e` | 2026-11-25 | feat(agent-service): implement assignment activation worker | `services/agent-service` |
| `a01e3f3` | 2026-11-25 | feat(agent): обработать grant-события и завершение сопровождения | `services/agent-service` |
| `8353f5f` | 2026-11-25 | feat(assistant): add credit guidance for borrowers and analysts | `api`, `ml/assistant`, `pkg`, `proto/assistant`, `proto/gen` и др. |
| `9a3fb43` | 2026-11-26 | fix(observability): restore Jaeger trace ingestion | `deploy/compose.observability.yml` |
| `ebaefbf` | 2026-11-26 | Delete = | `=` |
| `95bcc65` | 2026-11-26 | feat(bank): implement the full loan servicing lifecycle | `pkg`, `services/bank-service` |
| `dd9d53f` | 2026-11-26 | feat(agent): support filtering revoked assignments | `api`, `services/agent-service` |
| `2d63e7b` | 2026-11-26 | Run Smart Credit CI on the VPS runner | `.github` |
| `38767b4` | 2026-11-26 | Deploy verified main from the VPS runner | `.github`, `deploy/server` |
| `a7feebb` | 2026-11-26 | fix(ci): sync generated types for agent assignments | `web` |
| `31c79c5` | 2026-11-26 | feat: complete client lending and agent-assisted workflows | `.env.example`, `Makefile`, `api`, `deploy/docker-compose.yml`, `deploy/docker` и др. |
| `eb825a9` | 2026-11-26 | fix: build MinIO from pinned source for Docker smoke tests | `deploy/docker-compose.yml`, `deploy/docker`, `scripts/auth_docker_smoke.py` |
| `367a068` | 2026-11-26 | Fix release build and startup for document storage | `deploy/docker-compose.yml`, `deploy/server` |
| `e87bdb4` | 2026-11-26 | Remove unused AWS SDK dependencies | `go.mod`, `go.sum` |
| `b8884d9` | 2026-11-26 | feat: add client assistance history and agent coin ledger, redesign loan cards | `.github`, `.impeccable`, `Makefile`, `api`, `deploy/docker-compose.yml` и др. |
| `dd5a2df` | 2026-11-26 | Run browser CI on the VPS and fix header reflow | `.github`, `web` |
| `a6b16b8` | 2026-11-26 | Restore agent assignment routing and backend delegation | `deploy/nginx`, `deploy/server`, `docs`, `scripts/agent_assignment_acceptance.py` |
| `2245c36` | 2026-11-26 | feat(client-service): validate product recommendations before publication | `.data`, `services/client-service` |
| `98e6cab` | 2026-11-26 | Fix bank intake for v2 profiles on legacy products | `services/bank-service` |
| `cec4fd7` | 2026-11-26 | Split bank intake integration test assertions | `services/bank-service` |
| `63f7fdc` | 2026-11-26 | fix: atomicity of loan disbursement and repayment | `services/bank-service` |
| `474fb10` | 2026-11-26 | fix lint | `services/bank-service` |
| `e49a861` | 2026-11-26 | feat(observability): instrument agent service and verify recovery | `deploy/observability`, `deploy/server`, `docs`, `pkg`, `scripts/agent_telemetry_smoke.py` и др. |
| `4db74fc` | 2026-11-26 | docs: remove internal agent telemetry work plan | `docs` |
| `04af326` | 2026-11-26 | feat: integrate client, agent and bank workspaces with backend services | `.env.example`, `.gitignore`, `Makefile`, `README.md`, `api` и др. |
| `e7c223d` | 2026-11-26 | feat: redesign loan catalog banner and empty application list | `web` |
| `d515e2b` | 2026-11-27 | feat: add local demo sign-in and stabilize browser CI | `.github`, `Makefile`, `deploy/compose.agent-demo.yml`, `deploy/docker`, `deploy/nginx` и др. |
| `03233ff` | 2026-11-27 | feat: add assistant chat and redesign file picker and risk summary | `web` |
| `2412f8b` | 2026-11-27 | fix(observability): raise Jaeger memory limit to 1 GiB | `deploy/compose.observability.yml`, `deploy/observability` |
| `6ea63b5` | 2026-11-27 | ci: validate observability compose changes before deployment | `.github` |
| `14170e7` | 2026-11-27 | fix(agent-service): retry assignments after declined or expired offers | `docs`, `services/agent-service` |
| `d438724` | 2026-11-27 | feat(agent): move coin balance to header and open history in a dialog | `web` |
| `cb18ba2` | 2026-11-27 | feat: add agent document requests and PDF preview | `api`, `pkg`, `services/agent-service`, `services/bank-service`, `services/client-service` и др. |
| `4decd7e` | 2026-11-27 | fix(client): correct document request test fixtures and resolve lint issues | `services/client-service` |
| `85a3cf8` | 2026-11-27 | fix: update PDF browser regression and resolve bank and agent lint issues | `services/agent-service`, `services/bank-service`, `web` |
| `94a331c` | 2026-11-28 | fix: use mock financial data and let clients upload documents requested by agents | `docs`, `pkg`, `scripts/agent_document_journey.py`, `services/bank-service`, `services/client-service` и др. |
| `954b119` | 2026-11-27 | docs(db): add missing table comments | `services/agent-service`, `services/bank-service` |
| `56a72b3` | 2026-11-27 | feat: ai-assistent almost ready | `.env.example`, `api`, `deploy/docker-compose.yml`, `deploy/docker`, `deploy/nginx` и др. |
| `dd8f487` | 2026-11-28 | fix: upgrade for assistant | `.github`, `deploy/observability`, `ml/assistant`, `pkg`, `scripts/assistant_help_eval.py` |
| `d1857b0` | 2026-11-28 | fix: reduce bank assessment worker complexity | `services/bank-service` |
| `9ea9df9` | 2026-11-28 | feat(client): improve agent loan comparison and selection | `web` |
| `79955ec` | 2026-11-28 | fix(agent): handle activation response timeouts | `services/agent-service` |
| `25fa51d` | 2026-11-28 | fix(client): cap loan term input at 36 months | `web` |
| `54ced16` | 2026-11-28 | Update README.md | `README.md` |
| `abae79c` | 2026-11-28 | style(client): redesign company details in loan drafts | `web` |
| `d7c26ac` | 2026-11-28 | docs(review): record the Smart Credit audit and defense plan | `docs` |
| `4935f99` | 2026-11-28 | feat(servicing): add tranche and repayment flows with signed demo profiles | `.gitignore`, `Makefile`, `README.md`, `deploy/docker`, `deploy/nginx` и др. |
| `ef0f7b8` | 2026-11-28 | fix(bank): align contractual payment schedules and resolve lint issues | `api`, `docs`, `pkg`, `proto/common`, `proto/gen` и др. |
| `764683f` | 2026-11-28 | feat(web): dock the analyst assistant and simplify the case view | `web` |
| `86c65e6` | 2026-11-28 | fix(web): hide internal scoring details and redesign analyst case attachments | `web` |
| `1e0bd14` | 2026-11-28 | feat: define partner origination and settlement contracts | `Makefile`, `api`, `deploy/docker-compose.yml`, `docs`, `pkg` и др. |
| `c6d44a1` | 2026-11-28 | fix: clear docs | `docs` |
| `d245f08` | 2026-11-28 | feat(assistant): add grounded role-aware guidance and document review | `.env.example`, `Makefile`, `README.md`, `THIRD_PARTY_NOTICES.md`, `api` и др. |
| `bdf5cf1` | 2026-11-28 | docs: remove retired project documentation and review artifacts | `docs` |
| `592eaa5` | 2026-11-28 | fix(client): show company cards on applications under review | `web` |
| `9251d31` | 2026-11-28 | feat(web): add a paginated loan registry for analysts | `web` |
| `4c3ce03` | 2026-11-28 | chore(ci): move checks to make all-test and deploy on main pushes | `.github`, `Makefile`, `README.md`, `deploy/server`, `scripts/all_test.py` и др. |
| `2c29c09` | 2026-11-28 | Revert "chore(ci): move checks to make all-test and deploy on main pushes" | `.github`, `Makefile`, `README.md`, `deploy/server`, `scripts/all_test.py` и др. |
| `511f79d` | 2026-11-28 | feat: implement agency commission wallet and payouts | `deploy/nginx`, `pkg`, `scripts/partner_settlements_smoke.py`, `services/agent-service`, `services/bank-service` и др. |
| `67dacaa` | 2026-11-28 | feat: integrate agent origination with private document collection and commission wallet | `.gitignore`, `Makefile`, `api`, `deploy/compose.agent-demo.yml`, `deploy/nginx` и др. |

## Merge-коммиты диапазона

<details>
<summary>Полный список слияний (79)</summary>

| Коммит | Дата | Исходное сообщение |
|---|---|---|
| `3dd97d5` | 2026-11-23 | docs: add draft TZ2 |
| `a421a1d` | 2026-11-23 | docs: clarify agent scope and product selection |
| `20f93c0` | 2026-11-23 | Merge pull request #101 from alfabank-hackathon-2026/chore/update-go-linter |
| `f469095` | 2026-11-23 | docs: incorporate TZ2 review and implementation tasks |
| `0529e56` | 2026-11-24 | feat(contracts): add agent assignment APIs and generated types |
| `a7aae59` | 2026-11-24 | feat(agent-service) |
| `70b37dd` | 2026-11-24 | Merge pull request #105 from alfabank-hackathon-2026/dev/auth-service |
| `04a4600` | 2026-11-24 | Merge pull request #106 from alfabank-hackathon-2026/dev/auth-service |
| `2475953` | 2026-11-24 | Merge pull request #107 from alfabank-hackathon-2026/dev/auth-service |
| `57a643c` | 2026-11-24 | Merge pull request #108 from alfabank-hackathon-2026/dev/auth-service |
| `462c2e9` | 2026-11-24 | Merge pull request #111 from alfabank-hackathon-2026/dev/auth-service |
| `f3e8ccc` | 2026-11-24 | feat(observability): add O1 telemetry and Grafana dashboards |
| `9a39a98` | 2026-11-24 | Merge remote-tracking branch 'origin/main' into feat/agent-assistance-queue |
| `46f3964` | 2026-11-24 | feat(agent-service): consume assistance events and persist request queue |
| `1c26159` | 2026-11-24 | feat: update contracts and add new tz |
| `e101d33` | 2026-11-24 | feat: decompose Gateway client and bank |
| `837de76` | 2026-11-24 | Merge main into frontend and resolve conflicts |
| `f39d3a9` | 2026-11-24 | Merge pull request #117 from alfabank-hackathon-2026/frontend |
| `5063cbf` | 2026-11-24 | Merge pull request #118 from alfabank-hackathon-2026/dev/client-service |
| `2d2c149` | 2026-11-24 | Merge pull request #119 from alfabank-hackathon-2026/feat/tz_pravki |
| `c69238d` | 2026-11-24 | Merge pull request #121 from alfabank-hackathon-2026/dev/client-service |
| `ff031f3` | 2026-11-24 | Merge pull request #122 from alfabank-hackathon-2026/dev/client-service |
| `e69f2ed` | 2026-11-24 | feat(agent): add JWT authorization and CI |
| `bff4319` | 2026-11-24 | feat: add agent assistance workflows |
| `05d428a` | 2026-11-24 | Merge pull request #124 from alfabank-hackathon-2026/feat/agent-dispatch |
| `7597693` | 2026-11-25 | Merge pull request #125 from alfabank-hackathon-2026/dev/client-service |
| `cad6918` | 2026-11-25 | Merge pull request #127 from alfabank-hackathon-2026/dev/client-service |
| `3e2fb29` | 2026-11-25 | Merge pull request #126 from alfabank-hackathon-2026/features/q1-quality-checks |
| `e06a771` | 2026-11-25 | feat(agent): implement assignment list and get endpoints |
| `52fda8b` | 2026-11-25 | Merge pull request #129 from alfabank-hackathon-2026/feat/final-server-autodeploy |
| `28b5c70` | 2026-11-25 | Merge pull request #130 from alfabank-hackathon-2026/feat/final-server-autodeploy |
| `b050d93` | 2026-11-25 | Merge branch 'main' into dev/client-service |
| `6a079c7` | 2026-11-25 | Merge pull request #131 from alfabank-hackathon-2026/dev/client-service |
| `eb1d842` | 2026-11-25 | Merge pull request #132 from alfabank-hackathon-2026/feat/agent-accept-decline |
| `e94322e` | 2026-11-25 | Merge pull request #133 from alfabank-hackathon-2026/bank-service-tz-pravki |
| `0dd2e52` | 2026-11-25 | feat(agent): add outbox relay for assignment events |
| `d5d75a4` | 2026-11-25 | Merge pull request #135 from alfabank-hackathon-2026/feat/agent-activation-worker |
| `25241a3` | 2026-11-25 | Merge pull request #137 from alfabank-hackathon-2026/feat/agent-grant-events |
| `77e2c18` | 2026-11-26 | Merge pull request #136 from alfabank-hackathon-2026/features/ai-credit-assistant |
| `70f0906` | 2026-11-26 | Merge pull request #138 from alfabank-hackathon-2026/features/fix-jaeger |
| `7ca0317` | 2026-11-26 | Merge pull request #139 from alfabank-hackathon-2026/feature/bank-credit-servicing |
| `e30c624` | 2026-11-26 | Merge remote-tracking branch 'origin/main' into codex/agent-work-queue |
| `bf5e10b` | 2026-11-26 | Merge remote-tracking branch 'origin/main' into feat/client-completion |
| `24686e9` | 2026-11-26 | Merge pull request #142 from alfabank-hackathon-2026/feat/client-completion |
| `10fce85` | 2026-11-26 | Merge main into codex/agent-work-queue |
| `4f31f76` | 2026-11-26 | Merge pull request #144 from alfabank-hackathon-2026/codex/agent-work-queue |
| `206d04c` | 2026-11-26 | Merge pull request #145 from alfabank-hackathon-2026/features/fix-final-deploy-storage |
| `f1dec6d` | 2026-11-26 | Merge origin/main into frontend |
| `53991fb` | 2026-11-26 | Merge pull request #147 from alfabank-hackathon-2026/features/fix-web-browser-ci |
| `42fd104` | 2026-11-26 | Merge pull request #146 from alfabank-hackathon-2026/frontend |
| `64fdaf0` | 2026-11-26 | Merge pull request #148 from alfabank-hackathon-2026/dev/client-service |
| `82ec914` | 2026-11-26 | Merge pull request #150 from alfabank-hackathon-2026/fix/bank-submission-profile-v2 |
| `6058684` | 2026-11-26 | Merge pull request #151 from alfabank-hackathon-2026/feat/bank-loan-operation-atomicity |
| `2184f6e` | 2026-11-26 | Merge pull request #152 from alfabank-hackathon-2026/features/agent-telemetry |
| `665f73e` | 2026-11-26 | chore: merge main into frontend |
| `7b8112f` | 2026-11-26 | Merge pull request #153 from alfabank-hackathon-2026/frontend |
| `4e2ef43` | 2026-11-26 | chore: merge main into frontend |
| `6296dfe` | 2026-11-27 | Merge pull request #154 from alfabank-hackathon-2026/frontend |
| `872c9be` | 2026-11-27 | fix(agent-service): retry assignments after declined or expired offers |
| `28e915e` | 2026-11-27 | Merge pull request #156 from alfabank-hackathon-2026/frontend |
| `f708c7e` | 2026-11-27 | feat: add agent document requests and PDF preview |
| `c46ba86` | 2026-11-28 | Merge pull request #158 from alfabank-hackathon-2026/codex/db-table-comments |
| `44a0608` | 2026-11-28 | Merge pull request #159 from alfabank-hackathon-2026/features/assistant-response-experience |
| `0fb28a3` | 2026-11-28 | Merge remote-tracking branch 'origin/main' into fix/company-tax-field-alignment |
| `9e1327e` | 2026-11-28 | Merge pull request #160 from alfabank-hackathon-2026/fix/company-tax-field-alignment |
| `72f6854` | 2026-11-28 | Merge pull request #161 from alfabank-hackathon-2026/frontend |
| `4548c2a` | 2026-11-28 | Merge pull request #162 from alfabank-hackathon-2026/fix/agent-activation-timeout |
| `5ca099c` | 2026-11-28 | Merge pull request #163 from alfabank-hackathon-2026/frontend |
| `58eb737` | 2026-11-28 | Merge pull request #164 from alfabank-hackathon-2026/frontend |
| `9729d48` | 2026-11-28 | Merge pull request #165 from alfabank-hackathon-2026/fix/bank-01-contract-payment-limit |
| `7d17f76` | 2026-11-28 | Merge pull request #166 from alfabank-hackathon-2026/frontend/analyst |
| `0586194` | 2026-11-28 | Merge pull request #167 from alfabank-hackathon-2026/feat/agent-channel-contracts |
| `cc36659` | 2026-11-28 | Merge pull request #168 from alfabank-hackathon-2026/frontend/client&analyst |
| `5df6895` | 2026-11-28 | Merge pull request #169 from alfabank-hackathon-2026/codex/local-checks-deploy-only |
| `9a21db0` | 2026-11-28 | Merge pull request #171 from alfabank-hackathon-2026/revert-169-codex/local-checks-deploy-only |
| `ce0d34b` | 2026-11-28 | feat: implement agency commission wallet and payouts |
| `debddb1` | 2026-11-28 | feat: integrate agent origination with private document collection an… |
| `3ec4867` | 2026-11-28 | Merge remote-tracking branch 'origin/main' into frontend |
| `824e1eb` | 2026-11-28 | Merge pull request #174 from alfabank-hackathon-2026/frontend |

</details>
