# Карта возможностей и документации

Этот справочник связывает функции Smart Credit с инструкциями, контрактами и моделью данных. Для запуска и демонстрационного пути начните с [корневого README](../README.md).

| Область | Возможности и устройство | Актуальная документация |
|---|---|---|
| Архитектура | Три gateway, agent-service/agent_db, четырнадцать Kafka-топиков, сервисный internal API, S3. | [Архитектура](ARCHITECTURE.md), [диаграммы](diagrams/README.md). |
| Auth и агент | Роль AGENT без org_id/can_submit, личный и отдельный сервисный JWT, consent/grants; durable queue, слоты, activation retry/timeouts, повтор назначения после decline/expiry. | [Auth](../services/auth/README.md), [agent-service](../services/agent-service/README.md). |
| Клиентское сопровождение | Потребности, рекомендации продуктов, подтверждаемые пакеты, дозапрос/проверка PDF, перенос к новой заявке, история и подтверждённые факты сопровождения. | [Workflow](AGENT_WORKFLOW.md), [client-service](../services/client-service/README.md). |
| Контракты | Дополнения client/bank-credit, client-assistance/internal, agent, assistance-workflow/shared; события AssistanceEvent и кредитные команды/снимки, generated Go/TS/Python. | [Реестр API](../api/README.md). |
| Кредиты | SINGLE/NON_REVOLVING_LINE, обеспечение, атомарное открытие/выдача/погашение, дифференцированный график, ACT/365, резервы, неизменяемые проводки и отдельная client_loans проекция. | [Bank](../services/bank-service/README.md), [модель данных](DATA_MODEL.md). |
| Документы | Приватный MinIO/S3, explicit legacy migration, object registry/cleanup, документы сопровождения до заявки, PDF preview. | [Client](../services/client-service/README.md), [deploy](../deploy/README.md). |
| Профиль и оценка | Согласование налоговых полей ИП/ООО, financial reply/mock источники, расширенные условия финансирования, актуальность вариантов и сравнение предложений. | [Assessment v2](ASSESSMENT_V2.md), [аудит источников](SOURCE_FIRST_AUDIT.md). |
| Assistant и web | Три live-кабинета, история сопровождения и рублёвый кошелёк комиссий, чат/ограниченная история, help-compose-v1 и повторная валидация фактов, Guide/покрытие покупки, бюджеты 60/70/90/95s, loan-term UI до 36 мес. | [Web](../web/README.md), [assistant](../ml/assistant/README.md), [runbook](ASSESSMENT_RUNBOOK.md). |
| Телеметрия | OTLP traces/metrics/logs, Go/Python instrumentation, Kafka/SQL/workers/agent, Collector→Prometheus/Jaeger/Loki, Grafana dashboards/alerts, recovery при сбое экспортёра. | [Наблюдаемость](../deploy/observability/README.md). |
| Нагрузка и качество | HTTP/gRPC/Kafka/credit journey, профили smoke/normal/step/spike/soak, отчёты и fault/recovery, UI browser CI. | [Q1](../scripts/quality/README.md), [сценарии проверок](TEST_SCENARIOS.md). |
| Эксплуатация и CI | Pinned MinIO build, сервисные CI workflow, self-hosted deploy после проверок релиза, server overlays/backup ограничения, комментарии таблиц и reconciliation старых migrations. | [Финальный сервер](../deploy/server/README.final.md), migration READMEs четырёх сервисов. |
| Партнёрский канал и демо | Реализованные партнёрские досье/приватные документы и рублёвые расчёты, общий календарный график BANK-01, привязка подписи к оферте, 12 подписанных demo-профилей, реестр кредитов аналитика и браузерные сценарии. | [API](../api/README.md), [assessment](ASSESSMENT_V2.md), [профили](SERVICING_DEMO.md). |

## Диаграммы и контракты

[Каталог диаграмм](diagrams/README.md) содержит 18 пар PlantUML/SVG: архитектуру, интеграции, состояния заявки, C4 L1/L2 агента, модель четырёх БД, сопровождение, обслуживание кредита и наблюдаемость. Исходники `.puml` задают содержание соответствующих `.svg`.

HTTP-контракты находятся в `api/`, gRPC и события — в `proto/`. [Реестр API](../api/README.md) описывает владельцев данных, роли, версии, идемпотентность и генерацию привязок. Подробные ограничения и ключи таблиц задаются миграциями сервисов.

## Наблюдаемость и проверка

Grafana автоматически подключает четыре рабочих экрана: обзор, доставку событий, зависимости и ресурсы, логи. Панели runtime находятся в свёрнутом разделе экрана зависимостей. Нагрузочный экран хранится отдельно в [`scripts/quality/dashboards/load-testing.json`](../scripts/quality/dashboards/load-testing.json) и импортируется вручную. Порядок диагностики — в [операционной инструкции](OBSERVABILITY_OPERATIONS.md), конфигурация — в [observability README](../deploy/observability/README.md).

[Сценарии проверки](TEST_SCENARIOS.md) перечисляют команды, условия запуска и ожидаемые результаты. Профили нагрузки, отчёты и ограничения команд описаны в [руководстве качества](../scripts/quality/README.md). Результаты конкретного прогона фиксируются вместе с его конфигурацией и отчётом.

## Границы реализации и эксплуатации

- Реестры, БКИ и финансовые источники синтетические; гарантии качества распознавания произвольных документов, реальных переводов и юридической подписи в MVP нет.
- Runtime поддерживает `sme-profile-v2`, но enum общей OpenAPI-схемы перечисляет только v1. Различия продуктов и источников описаны в [аудите](SOURCE_FIRST_AUDIT.md).
- Для существующего PostgreSQL volume новая БД и роль агента подготавливаются отдельно перед миграциями. Полный init-скрипт нельзя повторно запускать поверх заполненных БД.
- Подготовка identity/слотов агента, loan-event flags и ограничения резервного копирования описаны в [инструкции финального сервера](../deploy/server/README.final.md).
- Публичный HTTPS-маршрут Grafana `/grafana/` требует настроек подпапки и WebSocket-прокси; прямой порт 3001 остаётся на loopback. Проверка доступа выполняется `scripts/grafana_public_smoke.py`.

## Текущие расширения пользовательского пути

| Возможность | Где описана |
|---|---|
| Агент заполняет и подаёт заявку по проверенному документальному полномочию, автор сохраняется в истории | [client-service](../services/client-service/README.md), [bank-service](../services/bank-service/README.md) |
| Банк и агент согласовывают редакцию контрпредложения; клиент принимает итоговую оферту | [Согласование условий](agent-origination/COUNTEROFFER_REVIEW.md) |
| Защищённая ссылка открывает сессию проверенного представителя на этапе оформления | [Вход клиента](agent-origination/CLIENT_ACCESS.md), [auth](../services/auth/README.md) |
| Постраничный разбор PDF, визуальная модель, OCR, реквизиты с цитатами | [assistant](../ml/assistant/README.md), [client-service](../services/client-service/README.md) |
| Учебная заявка готовится через API, агент продолжает закреплённое дело | [Сценарии](DEMO_JOURNEYS.md), [web](../web/README.md) |
| PDF-заявка на вознаграждение и независимый повтор генерации | [Документ выплаты](agent-origination/PAYOUT_DOCUMENTS.md) |
| Готовые PDF для заполнения агентской заявки | [Комплект и инструкция](../demo/agent-test-data/README.md) |
| Масштабирование API, Kafka, БД, документов и inference | [Дальнейшее масштабирование](../README.md#дальнейшее-масштабирование-проекта) |
