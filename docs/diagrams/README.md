# Диаграммы Smart Credit

Срез `54ced16` от 28 ноября 2026 года. Сохранён прежний формат: каждую схему задаёт `.puml`, рядом лежит собранный из него `.svg`. Обновлены все 10 прежних схем, добавлены 8 схем новых подсистем, включая отдельные C4 L1/L2 для агента. Всего 18 схем. Карты C4 используют встроенную C4-stdlib PlantUML; вертикальные маршруты и ER-схемы сохраняют прежние цвета и обозначения.

## Состав

| Схема | Что показывает | Исходник |
|---|---|---|
| [architecture.svg](architecture.svg) | Три роли/gateway, сервис агента, четыре БД, S3 и четыре Kafka-топика. | [PlantUML](architecture.puml) |
| [integrations.svg](integrations.svg) | Прямые HTTP/gRPC-вызовы, JWKS и сервисное делегирование агента. | [PlantUML](integrations.puml) |
| [auth-flow.svg](auth-flow.svg) | Вход/refresh/logout, AGENT, отдельный service JWT и текущий grant. | [PlantUML](auth-flow.puml) |
| [client-flow.svg](client-flow.svg) | Подготовка заявки, подтверждение клиента, банковское решение и переход к кредиту. | [PlantUML](client-flow.puml) |
| [bank-flow.svg](bank-flow.svg) | Дело/оценка/аналитик, обеспечение, подпись и открытие кредита. | [PlantUML](bank-flow.puml) |
| [client-journey.svg](client-journey.svg) | Последовательность: подготовка/подача → расчёт → подтверждённая оферта. | [PlantUML](client-journey.puml) |
| [fulfillment.svg](fulfillment.svg) | Принятие → подпись → Loan и демо-выдача. | [PlantUML](fulfillment.puml) |
| [agent-flow.svg](agent-flow.svg) | Согласие, очередь/слоты, активация с retry, подготовка и подтверждение, монеты. | [PlantUML](agent-flow.puml) |
| [agent-context.svg](agent-context.svg) | C4 L1: агентская подсистема, роли, auth и клиентская подсистема. Встроена в README агента. | [PlantUML](agent-context.puml) |
| [agent-containers.svg](agent-containers.svg) | C4 L2: agent-gateway, единый процесс agent-service, agent_db, Kafka и internal HTTP. Встроена в README агента. | [PlantUML](agent-containers.puml) |
| [loan-servicing.svg](loan-servicing.svg) | Разовый кредит/линия, транши, проценты, погашения и клиентская проекция. | [PlantUML](loan-servicing.puml) |
| [observability.svg](observability.svg) | OTLP, Collector, Prometheus/Jaeger/Loki/Grafana, алерты и нагрузочные отчёты. | [PlantUML](observability.puml) |
| [auth-db.svg](auth-db.svg) | Учётки, необязательная организация для staff/AGENT и refresh-сессии. | [PlantUML](auth-db.puml) |
| [client-db.svg](client-db.svg) | Профиль/заявки/документы и проекция кредитов; outbox для двух типов агрегата. | [PlantUML](client-db.puml) |
| [bank-db.svg](bank-db.svg) | Версии продуктов, дела, оценки, решения и оферты. | [PlantUML](bank-db.puml) |
| [agent-db.svg](agent-db.svg) | Очередь, слоты, назначения, activation jobs, outbox и ledger. | [PlantUML](agent-db.puml) |
| [assistance-db.svg](assistance-db.svg) | Потребность, сопровождение, grants, рекомендации, пакеты и документы в client_db. | [PlantUML](assistance-db.puml) |
| [loan-db.svg](loan-db.svg) | Обеспечение, кредит, запросы, график и неизменяемая история в bank_db. | [PlantUML](loan-db.puml) |

Карты верхнего уровня встроены в [корневой README](../../README.md), подробные схемы связаны с [архитектурой](../ARCHITECTURE.md), [моделью данных](../DATA_MODEL.md) и README сервисов. Служебные поля на ER-схемах опущены ради читаемости; полный состав и ограничения — в SQL-миграциях. Сплошная линия означает реальный FK внутри БД, пунктир — логическую связь; межбазовых FK нет.

## Обновление SVG

Нужны PlantUML с C4-stdlib и Graphviz. Этот набор проверен на PlantUML `1.2026.8`. Из корня репозитория:

```bash
plantuml -checkonly docs/diagrams/*.puml
plantuml -tsvg docs/diagrams/*.puml
```

При JAR-установке:

```bash
java -jar /path/to/plantuml.jar -checkonly docs/diagrams/*.puml
java -jar /path/to/plantuml.jar -tsvg docs/diagrams/*.puml
```

Рендерьте исходники целиком, не исправляйте SVG вручную. После сборки откройте SVG, проверьте русские подписи, стрелки, легенду и отсутствие error-страницы PlantUML. Набор не требует внешних include по HTTP: C4 входит в JAR. При проверке воспроизводимости используйте ту же версию PlantUML/Graphviz и шрифты. `make demo-up` использует готовые SVG и не запускает генератор.
