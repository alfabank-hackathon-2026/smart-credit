# Схема agent_db

Схема включает миграции `00001–00011`. База и роль создаются при первом старте PostgreSQL скриптом [init-dbs.sh](../../../deploy/postgres/init-dbs.sh). Существующий volume не запускает init повторно: новую роль/БД нужно создать отдельно с теми же правами, затем выполнить миграции.

| Миграция | Назначение |
|---|---|
| `00001_agent_init.sql` | Агенты, ёмкость/слоты, очередь сопровождений, назначения, activation jobs, audit, outbox/inbox и HTTP idempotency. |
| `00002_inbox_payload_hash.sql` | Проверка отпечатка payload для повторов событий. |
| `00003_activation_job_block.sql` | `blocked_at` для неразрешённого окончательного результата активации. |
| `00004_assistance_milestones.sql` | Накопленные публичные факты работы и аудит изменения scope. |
| `00005_coin_ledger.sql` | Исторический неизменяемый ledger программы 60+40; новые начисления заморожены миграцией `00007`. |
| `00006_table_comments.sql` | Комментарии таблиц. |

```bash
make agent-db-up
make agent-db-status
```

Нужен `AGENT_DATABASE_URL` либо параметры из локального `.env`. `make agent-db-down` откатывает одну миграцию; `00001` удаляет таблицы и данные. Сиды агентов/слотов находятся отдельно в [demo.sql](../seeds/demo.sql), миграции их не создают.

```bash
AGENT_TEST_DATABASE_URL='postgres://user:password@127.0.0.1:5432/test_db?sslmode=disable' make agent-db-test
```

Тесты схем используют отдельную тестовую БД и временные схемы. Полная модель, реальные FK и инварианты описаны в [DATA_MODEL.md](../../../docs/DATA_MODEL.md#agent_db), поведение workers и авторизация — в [README сервиса](../README.md). В agent_db хранятся партнёрские досье, исходные документы `partner_documents` и расчёты RUB; действующий grant сопровождения принадлежит client-service.


## Партнёрский канал

`00007` замораживает новые coin awards и добавляет таблицы партнёрского кошелька/реестров и inbox/outbox расчётов; `00008` — prospects, cases, documents и invitations агентства; `00009` — транспорт партнёрских событий.

`00010_counteroffer_review.sql` добавляет безопасную проекцию согласования, inbox, квитанции решений и снимки доступности с триггерами/сверкой. `00011_payout_documents.sql` создаёт неизменяемые снимки и PDF-заявки на выплату; новая выплата и документ создаются атомарно. Исторические выплаты автоматически не дополняются. [Контрпредложения](../../../docs/agent-origination/COUNTEROFFER_REVIEW.md) · [Документы выплат](../../../docs/agent-origination/PAYOUT_DOCUMENTS.md).
