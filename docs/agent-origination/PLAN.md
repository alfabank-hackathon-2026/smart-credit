# Внедрение агентского входа

## Цель

По запросу команды Smart Credit провести одну подтверждённую организацией папку от агента через приватный досбор до банковского кредита в существующем кабинете. Первая контрольная точка заканчивается открытием обеих PDF аналитиком до подачи заявки и отказом агенту по идентификатору приватного файла.

## Файлы

Основание — `main@0586194`. Ниже состав изменений в основном каталоге. Сгенерированные привязки обновляются из схем. Для исходного и исторического поведения точками сравнения служат ссылки в исследовании.

<details><summary>Изменить · 59 файлов</summary>

- [.gitignore](../../.gitignore#L23) — Состояние повторов и идентификаторы операций локального демо не включаются в Git.
- [Makefile](../../Makefile#L92) — Создание шести Kafka-топиков и запуск стенда без предсоздания посторонних кредитов.
- [api/README.md](../../api/README.md#L5) — Границы реализации и владельцы потоков.
- [api/agent-origination.yaml](../../api/agent-origination.yaml#L925) — Очередь подтверждённых папок аналитика, курсор и роль.
- [api/partner-common.yaml](../../api/partner-common.yaml#L350) — Признак возможности делегирования для директора и сохранённые позиции для банка.
- [deploy/compose.agent-demo.yml](../../deploy/compose.agent-demo.yml#L19) — Ключи для двух служебных удостоверений, адреса и монтирование.
- [deploy/nginx/agent-container.conf](../../deploy/nginx/agent-container.conf#L18) — Те же маршруты между контейнерами.
- [deploy/nginx/agent.conf](../../deploy/nginx/agent.conf#L18) — Публичные маршруты агентского шлюза в локальном процессе.
- [pkg/api/partner/types.gen.go](../../pkg/api/partner/types.gen.go#L518) — Сгенерированные привязки общей схемы.
- [proto/gen/go/partner/partner.pb.go](../../proto/gen/go/partner/partner.pb.go#L1370) — Сгенерированные привязки общей схемы.
- [proto/gen/python/proto/partner/partner_pb2.py](../../proto/gen/python/proto/partner/partner_pb2.py#L30) — Сгенерированные привязки общей схемы.
- [proto/partner/partner.proto](../../proto/partner/partner.proto#L160) — Замороженные допустимые позиции в PartnerIntakeSubmitted, поле 10.
- [scripts/agent_assignment_acceptance.py](../../scripts/agent_assignment_acceptance.py#L14) — Поддержать пакетный и прежний запуск общего помощника.
- [scripts/agent_document_journey.py](../../scripts/agent_document_journey.py#L19) — Разрешить импорт общего HTTP-транспорта при запуске проверок модулем.
- [scripts/demo_agent_identity.py](../../scripts/demo_agent_identity.py#L18) — Выдать раздельные ключи служб для демо.
- [scripts/demo_login_accounts.py](../../scripts/demo_login_accounts.py#L19) — Имена коллеги и сотрудника второго агентства для локального входа.
- [scripts/servicing_demo.py](../../scripts/servicing_demo.py#L157) — Остановиться на текущей оферте, чтобы директор подписал её в существующем кабинете.
- [services/agent-service/cmd/service/main.go](../../services/agent-service/cmd/service/main.go#L101) — Жизненный цикл фонового обмена.
- [services/agent-service/internal/config/config.go](../../services/agent-service/internal/config/config.go#L16) — Адреса взаимодействия и пути к ключам служб.
- [services/agent-service/internal/container/container.go](../../services/agent-service/internal/container/container.go#L11) — Сборка зависимостей сервиса и подключение маршрутов.
- [services/agent-service/seeds/demo.sql](../../services/agent-service/seeds/demo.sql#L7) — Два сотрудника одного агентства и сотрудник стороннего партнёра.
- [services/auth/internal/devseed/seed.go](../../services/auth/internal/devseed/seed.go#L131) — Синтетические учётные записи сотрудников двух агентств.
- [services/auth/internal/devseed/seed_test.go](../../services/auth/internal/devseed/seed_test.go#L99) — Проверка учёток и полномочий в seed.
- [services/bank-service/cmd/service/main.go](../../services/bank-service/cmd/service/main.go#L92) — Жизненный цикл фонового обмена.
- [services/bank-service/internal/container/container.go](../../services/bank-service/internal/container/container.go#L13) — Сборка зависимостей сервиса и подключение маршрутов.
- [services/bank-service/internal/generated/origination/openapi.gen.go](../../services/bank-service/internal/generated/origination/openapi.gen.go#L10) — Сгенерированные привязки общей схемы.
- [services/bank-service/internal/http/case/document/handler.go](../../services/bank-service/internal/http/case/document/handler.go#L16) — Ролевой допуск к ранней папке и её документам.
- [services/bank-service/internal/http/middleware/auth/context.go](../../services/bank-service/internal/http/middleware/auth/context.go#L10) — Роль аналитика из проверенного контекста.
- [services/bank-service/internal/http/middleware/auth/jwt.go](../../services/bank-service/internal/http/middleware/auth/jwt.go#L39) — Передача проверенной роли обработчикам.
- [services/bank-service/internal/http/server.go](../../services/bank-service/internal/http/server.go#L50) — Подключение обработчиков и проверок ролей.
- [services/bank-service/internal/repository/loan/repository.go](../../services/bank-service/internal/repository/loan/repository.go#L19) — Запись банковского факта в транзакции основной операции.
- [services/bank-service/internal/repository/receive/repository.go](../../services/bank-service/internal/repository/receive/repository.go#L16) — Запись банковского факта в транзакции основной операции.
- [services/bank-service/internal/usecase/case/receive/usecase.go](../../services/bank-service/internal/usecase/case/receive/usecase.go#L21) — Регистрация источника в обычном банковском процессе приёма.
- [services/client-service/cmd/service/main.go](../../services/client-service/cmd/service/main.go#L57) — Жизненный цикл фонового обмена.
- [services/client-service/internal/config/config.go](../../services/client-service/internal/config/config.go#L18) — Адреса взаимодействия и пути к ключам служб.
- [services/client-service/internal/container/container.go](../../services/client-service/internal/container/container.go#L6) — Сборка зависимостей сервиса и подключение маршрутов.
- [services/client-service/internal/domain/errors.go](../../services/client-service/internal/domain/errors.go#L15) — Ошибка операции со связанным делом.
- [services/client-service/internal/http/domainerror/problem.go](../../services/client-service/internal/http/domainerror/problem.go#L92) — Отражение ошибки связанного дела в HTTP.
- [services/client-service/internal/http/server.go](../../services/client-service/internal/http/server.go#L5) — Подключение обработчиков и проверок ролей.
- [services/client-service/internal/repository/application/credit.go](../../services/client-service/internal/repository/application/credit.go#L45) — Общий конвертер банковских кредитных условий.
- [services/client-service/internal/repository/application/delete.go](../../services/client-service/internal/repository/application/delete.go#L39) — Защита существующей связи при удалении черновика.
- [services/client-service/internal/repository/application/document_content.go](../../services/client-service/internal/repository/application/document_content.go#L25) — Проверка пары заявка/файл и разрешённой передачи.
- [services/client-service/internal/repository/application/get.go](../../services/client-service/internal/repository/application/get.go#L8) — Актуальные действия для подтверждённой заявки.
- [services/client-service/internal/repository/application/requirements.go](../../services/client-service/internal/repository/application/requirements.go#L4) — Блокировка подачи при открытой приватной позиции.
- [services/client-service/internal/repository/application/submit.go](../../services/client-service/internal/repository/application/submit.go#L24) — Готовность досбора и подтверждённый источник формальной заявки.
- [services/client-service/internal/repository/assistance/activate.go](../../services/client-service/internal/repository/assistance/activate.go#L23) — Поддержка маршрута подтверждённой папки.
- [services/client-service/internal/repository/assistance/repository.go](../../services/client-service/internal/repository/assistance/repository.go#L15) — Доступ по grant и источнику заявки.
- [services/client-service/internal/repository/workflow/repository.go](../../services/client-service/internal/repository/workflow/repository.go#L168) — Доступ по grant и источнику заявки.
- [web/src/App.tsx](../../web/src/App.tsx#L12) — Обычные маршруты для трёх ролей.
- [web/src/api/generated/agent-origination.ts](../../web/src/api/generated/agent-origination.ts#L639) — Сгенерированные привязки общей схемы.
- [web/src/api/generated/partner-common.ts](../../web/src/api/generated/partner-common.ts#L198) — Сгенерированные привязки общей схемы.
- [web/src/api/http.ts](../../web/src/api/http.ts#L53) — Защищённое получение JSON и PDF с той же сессией.
- [web/src/pages/Login.tsx](../../web/src/pages/Login.tsx#L41) — Сотрудники второго агентства и своей команды в списке демо-учёток.
- [web/src/pages/agent/LiveAssignments.tsx](../../web/src/pages/agent/LiveAssignments.tsx#L186) — Переход из рабочего кабинета в дела агентства.
- [web/src/pages/bank/Case.tsx](../../web/src/pages/bank/Case.tsx#L35) — Открытие папки до появления формального дела.
- [web/src/pages/bank/CaseRequest.tsx](../../web/src/pages/bank/CaseRequest.tsx#L6) — Документы партнёрской папки в существующем просмотрщике.
- [web/src/pages/bank/Queue.tsx](../../web/src/pages/bank/Queue.tsx#L3) — Переход аналитика от очереди к ранней папке.
- [web/src/pages/client/Application.tsx](../../web/src/pages/client/Application.tsx#L30) — Задачи по подтверждённой папке в карточке заявки.
- [web/src/pages/client/ClientAssistance.tsx](../../web/src/pages/client/ClientAssistance.tsx#L14) — Проверка доступной помощи для самостоятельной заявки.

</details>

<details><summary>Создать · 41 файлов</summary>

- [docs/agent-origination/PLAN.md](../../docs/agent-origination/PLAN.md#L1) — Порядок изменений, миграция, точки проверки и состав ветки.
- [docs/agent-origination/README.md](../../docs/agent-origination/README.md#L1) — Решение для банковского эксперта, матрица прав и протокол проверок.
- [docs/agent-origination/SETTLEMENT_HANDOFF.md](../../docs/agent-origination/SETTLEMENT_HANDOFF.md#L1) — Граница ответственности и контроль обеих версий тарифа.
- [pkg/partnercheck/collection.go](../../pkg/partnercheck/collection.go#L1) — Проверка идентификатора требования, поля и периода. Каталог демопозиций.
- [pkg/partneridentity/identity.go](../../pkg/partneridentity/identity.go#L1) — Выпуск и проверка короткого служебного JWT с адресатом, назначением и идентификатором ключа.
- [pkg/partnerstream/worker.go](../../pkg/partnerstream/worker.go#L1) — Публикация транзакционного outbox и обработка Kafka с повторами и фиксацией позиции.
- [scripts/partner_loan_journey.py](../../scripts/partner_loan_journey.py#L1) — Продолжить существующую подтверждённую заявку до банковской проводки платежа.
- [scripts/partner_origination_journey.py](../../scripts/partner_origination_journey.py#L1) — Публичные входы, контроль приватности, повторов и альтернатив.
- [services/agent-service/internal/origination/assistance.go](../../services/agent-service/internal/origination/assistance.go#L1) — Согласование событий сопровождения со связанным делом.
- [services/agent-service/internal/origination/dossier.go](../../services/agent-service/internal/origination/dossier.go#L1) — Снимки папок, контроль типа/периода PDF и заморозка выбранных позиций.
- [services/agent-service/internal/origination/http.go](../../services/agent-service/internal/origination/http.go#L1) — HTTP-входы сервиса, principal, версии, авторизация и повторы.
- [services/agent-service/internal/origination/invitation.go](../../services/agent-service/internal/origination/invitation.go#L1) — Сверка личности, подтверждение, версия приглашения и выдача снимка.
- [services/agent-service/internal/origination/journey_test.go](../../services/agent-service/internal/origination/journey_test.go#L1) — Проверка переходов сквозного сценария и ролей.
- [services/agent-service/internal/origination/portfolio.go](../../services/agent-service/internal/origination/portfolio.go#L1) — Изоляция агентства, создание, назначение, закрытие и изменение доступа.
- [services/agent-service/migrations/00008_partner_origination.sql](../../services/agent-service/migrations/00008_partner_origination.sql#L1) — Партнёры, сотрудники, дела, папки и приглашения.
- [services/agent-service/migrations/00009_partner_transport.sql](../../services/agent-service/migrations/00009_partner_transport.sql#L1) — Версии агрегата и таблица исходящих событий этого сервиса.
- [services/bank-service/internal/http/case/get/intake.go](../../services/bank-service/internal/http/case/get/intake.go#L1) — Банковская проекция подтверждённой папки или чтение её документа по паре ключей.
- [services/bank-service/internal/http/partnercollection/handler.go](../../services/bank-service/internal/http/partnercollection/handler.go#L1) — Ролевой допуск к ранней папке и её документам.
- [services/bank-service/internal/settlement/qualification.go](../../services/bank-service/internal/settlement/qualification.go#L1) — Квалификация юрлица и сверка атрибуции ранней папки с формальной подачей.
- [services/bank-service/internal/partnerintake/intake.go](../../services/bank-service/internal/partnerintake/intake.go#L1) — Банковская проекция подтверждённой папки или чтение её документа по паре ключей.
- [services/bank-service/internal/partnerintake/journey_integration_test.go](../../services/bank-service/internal/partnerintake/journey_integration_test.go#L1) — Проверка переходов сквозного сценария и ролей.
- [services/bank-service/internal/partnerintake/request.go](../../services/bank-service/internal/partnerintake/request.go#L1) — Разрешённые позиции папки, идемпотентный запрос и ранняя очередь.
- [services/bank-service/internal/repository/loan/partner_settlement_integration_test.go](../../services/bank-service/internal/repository/loan/partner_settlement_integration_test.go#L1) — Проверка фиксации и повторов банковской выдачи.
- [services/bank-service/migrations/00016_partner_intake.sql](../../services/bank-service/migrations/00016_partner_intake.sql#L1) — Ранняя папка, запросы банка и связь с атрибуцией.
- [services/bank-service/migrations/00017_partner_transport.sql](../../services/bank-service/migrations/00017_partner_transport.sql#L1) — Версии агрегата и таблица исходящих событий этого сервиса.
- [services/client-service/internal/origination/access.go](../../services/client-service/internal/origination/access.go#L1) — Отзыв старого рабочего доступа и смена назначения.
- [services/client-service/internal/origination/collection.go](../../services/client-service/internal/origination/collection.go#L1) — Ответы, делегирование и проверка полномочий на отдельную позицию.
- [services/client-service/internal/origination/collection_integration_test.go](../../services/client-service/internal/origination/collection_integration_test.go#L1) — Проверка приватного досбора и разрешений.
- [services/client-service/internal/origination/document.go](../../services/client-service/internal/origination/document.go#L1) — Запись и выдача PDF через существующее хранилище.
- [services/client-service/internal/origination/http.go](../../services/client-service/internal/origination/http.go#L1) — HTTP-входы сервиса, principal, версии, авторизация и повторы.
- [services/client-service/internal/origination/invitation.go](../../services/client-service/internal/origination/invitation.go#L1) — Сверка личности, подтверждение, версия приглашения и выдача снимка.
- [services/client-service/internal/origination/link.go](../../services/client-service/internal/origination/link.go#L1) — Создание черновика, импорт исходных файлов и событийная передача в банк.
- [services/client-service/migrations/00020_partner_origination.sql](../../services/client-service/migrations/00020_partner_origination.sql#L1) — Привязка заявок, разрешения, приватные файлы и входящие события.
- [services/client-service/migrations/00021_partner_registry.sql](../../services/client-service/migrations/00021_partner_registry.sql#L1) — Доверенное соответствие организации и ИНН в синтетическом реестре.
- [services/client-service/migrations/00022_partner_transport.sql](../../services/client-service/migrations/00022_partner_transport.sql#L1) — Версии агрегата и таблица исходящих событий этого сервиса.
- [web/e2e/live-partner-origination.spec.ts](../../web/e2e/live-partner-origination.spec.ts#L1) — Три браузерные сессии и контроль получения файлов до подачи, кабинет подписанта.
- [web/src/pages/partner/BankCollection.tsx](../../web/src/pages/partner/BankCollection.tsx#L1) — Ранняя очередь, открытие оригинала и запрос по фиксированному периоду.
- [web/src/pages/partner/Collection.tsx](../../web/src/pages/partner/Collection.tsx#L1) — Статус агента, приватная загрузка, делегирование и отзыв.
- [web/src/pages/partner/Invitation.tsx](../../web/src/pages/partner/Invitation.tsx#L1) — Директор проверяет организацию, файлы, условия и объём согласия.
- [web/src/pages/partner/Portfolio.tsx](../../web/src/pages/partner/Portfolio.tsx#L1) — Портфель, назначение, папка, недостающие позиции и приглашение.
- [web/src/pages/partner/api.ts](../../web/src/pages/partner/api.ts#L1) — Чтение с обновлением, мутации с ключом и версией, получение Blob.

</details>

Удалять файлы для внедрения не требуется.

## Функции и границы

| Исполнитель | Вход и результат |
|---|---|
| Агентский сервис | `claim` и `assign` определяют исполнителя. `changeAccess` отзывает доступ предыдущего. Выдача приглашения замораживает досье и версию. |
| Клиентский сервис | `ResolveBorrowerInvitation` и `DecideBorrowerInvitation` проверяют организацию и полномочия. `HandleEvent` связывает досье с одной заявкой. `SetCollectionItemAccess` и обработчики ответов повторно проверяют текущий grant. |
| Банк | `Handle` принимает папку до подачи. `Request` проверяет сохранённую позицию. `Document` проверяет принадлежность вложения. `RecordSubmitted` и `PostDisbursement` фиксируют источник и проведённую выдачу. |
| Инфраструктура | `Enqueue` пишет событие в одной транзакции с изменением. `Worker.Run` доставляет его с повтором. Клиенты используют служебную идентичность между сервисами и пользовательскую сессию на публичных входах. |
| Интерфейс | `Portfolio` и `PartnerCasePage` создают дело. `Invitation` фиксирует решение директора. `BorrowerCollection`, `AgentCollection` и `BankCollection` дают каждой роли её действия. Затем работают существующие оферта, мок-подпись и кабинет обслуживания. |

<details><summary>Указатель исходных функций и обработчиков</summary>

Ссылки ведут к реализации. Для привязок, миграций и декларативных изменений источником служит перечень файлов выше.


**pkg/partnercheck/collection.go** — Проверка идентификатора требования, поля и периода. Каталог демопозиций.

- Добавить [monthStart(at time.Time) time.Time](../../pkg/partnercheck/collection.go#L18)
- Добавить [Options(at time.Time) &#91;&#93;partner.CollectionOption](../../pkg/partnercheck/collection.go#L23)
- Добавить [documentItem(kind common.DocumentType, period *common.DatePeriod) partner.CollectionItemSpec](../../pkg/partnercheck/collection.go#L36)
- Добавить [Validate(item partner.CollectionItemSpec) error](../../pkg/partnercheck/collection.go#L47)
- Добавить [ToProto(item partner.CollectionItemSpec) (*partnerpb.CollectionSelector, error)](../../pkg/partnercheck/collection.go#L64)
- Добавить [FromProto(s *partnerpb.CollectionSelector) (partner.CollectionItemSpec, error)](../../pkg/partnercheck/collection.go#L78)

**pkg/partneridentity/identity.go** — Выпуск и проверка короткого служебного JWT с адресатом, назначением и идентификатором ключа.

- Добавить [readKey(path string, config identity) (*pem.Block, error)](../../pkg/partneridentity/identity.go#L30)
- Добавить [NewSigner(path, keyID, issuer, audience, scope string) (*Signer, error)](../../pkg/partneridentity/identity.go#L45)
- Добавить [NewVerifier(path, keyID, issuer, audience, scope string) (*Verifier, error)](../../pkg/partneridentity/identity.go#L74)
- Добавить [(s *Signer) Token() (string, error)](../../pkg/partneridentity/identity.go#L119)
- Добавить [(v *Verifier) Verify(token string) bool](../../pkg/partneridentity/identity.go#L135)
- Добавить [(s *Signer) InvitationToken(invitation string) (string, error)](../../pkg/partneridentity/identity.go#L160)

**pkg/partnerstream/worker.go** — Публикация транзакционного outbox и обработка Kafka с повторами и фиксацией позиции.

- Добавить [topicFor(e *partnerpb.PartnerEvent) string](../../pkg/partnerstream/worker.go#L26)
- Добавить [Enqueue(ctx context.Context, tx Queryer, topic string, event *partnerpb.PartnerEvent) error](../../pkg/partnerstream/worker.go#L46)
- Добавить [New(db *pgxpool.Pool, brokers &#91;&#93;string, group string, topics &#91;&#93;string, handle func(context.Context, *partnerpb.PartnerEvent) error) (*Worker, error)](../../pkg/partnerstream/worker.go#L81)
- Добавить [(w *Worker) Close() { w.client.Close() }](../../pkg/partnerstream/worker.go#L92)
- Добавить [(w *Worker) publishNext(ctx context.Context) error](../../pkg/partnerstream/worker.go#L94)
- Добавить [delay(ctx context.Context, d time.Duration)](../../pkg/partnerstream/worker.go#L117)
- Добавить [(w *Worker) Run(ctx context.Context, logger *slog.Logger)](../../pkg/partnerstream/worker.go#L126)

**scripts/demo_agent_identity.py** — Выдать раздельные ключи служб для демо.

- Затронутый участок [prepare(directory)](../../scripts/demo_agent_identity.py#L12)

**scripts/demo_login_accounts.py** — Имена коллеги и сотрудника второго агентства для локального входа.

- Затронутый участок [main()](../../scripts/demo_login_accounts.py#L8)

**scripts/partner_loan_journey.py** — Продолжить существующую подтверждённую заявку до банковской проводки платежа.

- Добавить [run(application_id, state_dir, financing_mode, *, prepare_offer=False)](../../scripts/partner_loan_journey.py#L12)

**scripts/partner_origination_journey.py** — Публичные входы, контроль приватности, повторов и альтернатив.

- Добавить [multipart(filename, data, fields=None)](../../scripts/partner_origination_journey.py#L22)
- Добавить [statement_pdf(period)](../../scripts/partner_origination_journey.py#L31)
- Добавить [revoke_during_upload(url, token, body, fields, revoke)](../../scripts/partner_origination_journey.py#L53)
- Добавить [ensure_profile(api, client, *, secondary=False)](../../scripts/partner_origination_journey.py#L75)
- Добавить [direct_bank_request(api, users, draft)](../../scripts/partner_origination_journey.py#L87)
- Добавить [run(api, users, product_id=PRODUCT_ID, *, transfer=False)](../../scripts/partner_origination_journey.py#L137)
- Добавить [environment()](../../scripts/partner_origination_journey.py#L345)
- Добавить [open_case(kind)](../../scripts/partner_origination_journey.py#L154)
- Добавить [task(item, source, path, role, status='OPEN')](../../scripts/partner_origination_journey.py#L237)
- Добавить [item_path(base, item)](../../scripts/partner_origination_journey.py#L243)
- Добавить [open_request(item)](../../scripts/partner_origination_journey.py#L246)
- Добавить [base(role, port)](../../scripts/partner_origination_journey.py#L347)
- Добавить [linked(value)](../../scripts/partner_origination_journey.py#L211)
- Добавить [read()](../../scripts/partner_origination_journey.py#L238)

**scripts/servicing_demo.py** — Остановиться на текущей оферте, чтобы директор подписал её в существующем кабинете.

- Затронутый участок [originate(self, *, stop_at_offer=False)](../../scripts/servicing_demo.py#L157)

**services/agent-service/cmd/service/main.go** — Жизненный цикл фонового обмена.

- Затронутый участок [run(ctx context.Context, logger *slog.Logger) error](../../services/agent-service/cmd/service/main.go#L39)

**services/agent-service/internal/container/container.go** — Сборка зависимостей сервиса и подключение маршрутов.

- Затронутый участок [New(ctx context.Context, cfg config.Config) (*Container, error)](../../services/agent-service/internal/container/container.go#L56)
- Затронутый участок [(c *Container) Close()](../../services/agent-service/internal/container/container.go#L140)

**services/agent-service/internal/origination/assistance.go** — Согласование событий сопровождения со связанным делом.

- Добавить [(r AssistanceReceiver) Execute(ctx context.Context, e model.AssistanceEvent) (model.ReceiveOutcome, error)](../../services/agent-service/internal/origination/assistance.go#L21)

**services/agent-service/internal/origination/dossier.go** — Снимки папок, контроль типа/периода PDF и заморозка выбранных позиций.

- Добавить [readUpload(w http.ResponseWriter, r *http.Request) (*fileResult, error)](../../services/agent-service/internal/origination/dossier.go#L22)
- Добавить [(c *call) dossier() (partner.Dossier, error)](../../services/agent-service/internal/origination/dossier.go#L80)
- Добавить [(h *Handler) getDossier(c *call) (result, error)](../../services/agent-service/internal/origination/dossier.go#L103)
- Добавить [(c *call) editing() (partner.Dossier, error)](../../services/agent-service/internal/origination/dossier.go#L107)
- Добавить [covers(d common.DocumentMetadata, i partner.CollectionItemSpec) bool](../../services/agent-service/internal/origination/dossier.go#L117)
- Добавить [validateDraft(d partner.Dossier, inn string) error](../../services/agent-service/internal/origination/dossier.go#L126)
- Добавить [(h *Handler) replaceDossier(c *call) (result, error)](../../services/agent-service/internal/origination/dossier.go#L175)
- Добавить [(h *Handler) saveDossier(c *call, d partner.Dossier) (result, error)](../../services/agent-service/internal/origination/dossier.go#L202)
- Добавить [(h *Handler) uploadDocument(c *call) (result, error)](../../services/agent-service/internal/origination/dossier.go#L219)
- Добавить [(h *Handler) removeDocument(c *call) (result, error)](../../services/agent-service/internal/origination/dossier.go#L234)
- Добавить [(h *Handler) download(c *call) (result, error)](../../services/agent-service/internal/origination/dossier.go#L257)

**services/agent-service/internal/origination/http.go** — HTTP-входы сервиса, principal, версии, авторизация и повторы.

- Добавить [New(db *pgxpool.Pool, verify *partneridentity.Verifier, sign *partneridentity.Signer, clientURL string) *Handler](../../services/agent-service/internal/origination/http.go#L39)
- Добавить [jsonResult(status int, version int64, v any) result](../../services/agent-service/internal/origination/http.go#L54)
- Добавить [(e failure) Error() string](../../services/agent-service/internal/origination/http.go#L63)
- Добавить [(h *Handler) Wrap(next http.Handler, verifier authmiddleware.Verifier) http.Handler](../../services/agent-service/internal/origination/http.go#L87)
- Добавить [(h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error)](../../services/agent-service/internal/origination/http.go#L158)
- Добавить [decode(raw &#91;&#93;byte, dst any) error](../../services/agent-service/internal/origination/http.go#L175)
- Добавить [(h *Handler) execute(w http.ResponseWriter, r *http.Request, a action, internal bool) (result, error)](../../services/agent-service/internal/origination/http.go#L184)
- Добавить [(h *Handler) command(c *call, key uuid.UUID, a action) (result, error)](../../services/agent-service/internal/origination/http.go#L282)

**services/agent-service/internal/origination/invitation.go** — Сверка личности, подтверждение, версия приглашения и выдача снимка.

- Добавить [(h *Handler) issue(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L20)
- Добавить [readSealed(ctx context.Context, tx pgx.Tx, id, caseID uuid.UUID) (sealed, error)](../../services/agent-service/internal/origination/invitation.go#L60)
- Добавить [invitationID(c *call) (uuid.UUID, error)](../../services/agent-service/internal/origination/invitation.go#L82)
- Добавить [(h *Handler) invitation(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L89)
- Добавить [(h *Handler) revoke(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L98)
- Добавить [(c *call) sealed(id uuid.UUID) (sealed, error)](../../services/agent-service/internal/origination/invitation.go#L121)
- Добавить [(h *Handler) bound(c *call) (sealed, error)](../../services/agent-service/internal/origination/invitation.go#L129)
- Добавить [(h *Handler) resolve(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L149)
- Добавить [(h *Handler) review(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L180)
- Добавить [(h *Handler) readFile(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L188)
- Добавить [allowed(d partner.Dossier, ids *&#91;&#93;partner.CollectionItemKey) (&#91;&#93;string, error)](../../services/agent-service/internal/origination/invitation.go#L216)
- Добавить [(h *Handler) decision(c *call) (result, error)](../../services/agent-service/internal/origination/invitation.go#L237)
- Добавить [(h *Handler) Consume(ctx context.Context, e *partnerpb.PartnerEvent) error](../../services/agent-service/internal/origination/invitation.go#L301)

**services/agent-service/internal/origination/journey_test.go** — Проверка переходов сквозного сценария и ролей.

- Добавить [(testAgentVerifier) Verify(_ context.Context, token string) (jwt.Principal, error)](../../services/agent-service/internal/origination/journey_test.go#L38)
- Добавить [isolatedPool(t *testing.T) *pgxpool.Pool](../../services/agent-service/internal/origination/journey_test.go#L43)
- Добавить [testCredentials(t *testing.T, iss, aud, scope string) (*partneridentity.Signer, *partneridentity.Verifier)](../../services/agent-service/internal/origination/journey_test.go#L87)
- Добавить [(j *journey) hit(method, path, mime string, raw &#91;&#93;byte, key string, version int64, want int) *httptest.ResponseRecorder](../../services/agent-service/internal/origination/journey_test.go#L119)
- Добавить [(j *journey) json(method, path string, body any, key string, v int64, want int, out any)](../../services/agent-service/internal/origination/journey_test.go#L139)
- Добавить [TestPartnerInvitationJourney(t *testing.T)](../../services/agent-service/internal/origination/journey_test.go#L157)

**services/agent-service/internal/origination/portfolio.go** — Изоляция агентства, создание, назначение, закрытие и изменение доступа.

- Добавить [(c *call) loadAccount() error](../../services/agent-service/internal/origination/portfolio.go#L23)
- Добавить [(h *Handler) account(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L34)
- Добавить [pageArgs(c *call) (int, uuid.UUID, error)](../../services/agent-service/internal/origination/portfolio.go#L36)
- Добавить [nextCursor(id uuid.UUID) *string { s := base64.RawURLEncoding.EncodeToString(id&#91;:&#93;); return &s }](../../services/agent-service/internal/origination/portfolio.go#L58)
- Добавить [(h *Handler) members(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L59)
- Добавить [(h *Handler) products(c *call) (partner.PartnerCatalog, error)](../../services/agent-service/internal/origination/portfolio.go#L90)
- Добавить [(h *Handler) catalog(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L107)
- Добавить [prospectInput(c *call) (partner.ProspectInput, error)](../../services/agent-service/internal/origination/portfolio.go#L111)
- Добавить [scanProspect(row pgx.Row) (partner.Prospect, error)](../../services/agent-service/internal/origination/portfolio.go#L132)
- Добавить [(h *Handler) createProspect(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L140)
- Добавить [(h *Handler) getProspect(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L148)
- Добавить [(h *Handler) updateProspect(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L156)
- Добавить [(h *Handler) listProspects(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L175)
- Добавить [scanCase(row pgx.Row) (partner.PartnerCase, error)](../../services/agent-service/internal/origination/portfolio.go#L207)
- Добавить [(c *call) loadCase(raw string) (partner.PartnerCase, error)](../../services/agent-service/internal/origination/portfolio.go#L212)
- Добавить [(h *Handler) openCase(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L219)
- Добавить [(h *Handler) getCase(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L235)
- Добавить [(h *Handler) listCases(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L238)
- Добавить [(h *Handler) claim(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L275)
- Добавить [(h *Handler) freshCase(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L285)
- Добавить [(h *Handler) assign(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L289)
- Добавить [(h *Handler) closeCase(c *call) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L309)
- Добавить [(h *Handler) changeAccess(c *call, agent *uuid.UUID) (result, error)](../../services/agent-service/internal/origination/portfolio.go#L318)

**services/auth/internal/devseed/seed.go** — Синтетические учётные записи сотрудников двух агентств.

- Затронутый участок [Run(ctx context.Context, db *pgxpool.Pool, credentials Credentials) (&#91;&#93;Account, error)](../../services/auth/internal/devseed/seed.go#L104)

**services/auth/internal/devseed/seed_test.go** — Проверка учёток и полномочий в seed.

- Затронутый участок [TestRunIntegration(t *testing.T)](../../services/auth/internal/devseed/seed_test.go#L46)

**services/bank-service/cmd/service/main.go** — Жизненный цикл фонового обмена.

- Затронутый участок [run(ctx context.Context, logger *slog.Logger) error](../../services/bank-service/cmd/service/main.go#L38)

**services/bank-service/internal/container/container.go** — Сборка зависимостей сервиса и подключение маршрутов.

- Затронутый участок [New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*Container, error)](../../services/bank-service/internal/container/container.go#L85)
- Затронутый участок [(c *Container) Close()](../../services/bank-service/internal/container/container.go#L229)

**services/bank-service/internal/http/case/document/handler.go** — Ролевой допуск к ранней папке и её документам.

- Затронутый участок [New(cases CaseReader, baseURL string, timeout time.Duration, intake ...IntakeReader) *Handler](../../services/bank-service/internal/http/case/document/handler.go#L44)
- Затронутый участок [(h *Handler) Handle(ctx context.Context, request generated.GetCaseDocumentContentRequestObject) (generated.GetCaseDocumentContentResponseObject, error)](../../services/bank-service/internal/http/case/document/handler.go#L56)
- Затронутый участок [(h *Handler) findDocument(ctx context.Context, userID, applicationID, documentID uuid.UUID) (*model.DocumentMetadata, error)](../../services/bank-service/internal/http/case/document/handler.go#L95)

**services/bank-service/internal/http/case/get/intake.go** — Банковская проекция подтверждённой папки или чтение её документа по паре ключей.

- Добавить [IntakeFields(f *commonpb.ApplicationForm, c *commonpb.CompanySnapshot) *common.ApplicationFormPatch](../../services/bank-service/internal/http/case/get/intake.go#L11)

**services/bank-service/internal/http/middleware/auth/context.go** — Роль аналитика из проверенного контекста.

- Затронутый участок [AccessToken(ctx context.Context) (string, bool)](../../services/bank-service/internal/http/middleware/auth/context.go#L38)
- Затронутый участок [IsAnalyst(ctx context.Context) bool](../../services/bank-service/internal/http/middleware/auth/context.go#L43)

**services/bank-service/internal/http/middleware/auth/jwt.go** — Передача проверенной роли обработчикам.

- Затронутый участок [RequireEmployee(verifier Verifier, next http.Handler) http.Handler](../../services/bank-service/internal/http/middleware/auth/jwt.go#L19)

**services/bank-service/internal/http/partnercollection/handler.go** — Ролевой допуск к ранней папке и её документам.

- Добавить [New(r *partnerintake.Repository) *Handler](../../services/bank-service/internal/http/partnercollection/handler.go#L17)
- Добавить [(h *Handler) Register(router chi.Router)](../../services/bank-service/internal/http/partnercollection/handler.go#L19)
- Добавить [invalid(w http.ResponseWriter, r *http.Request, _ error)](../../services/bank-service/internal/http/partnercollection/handler.go#L24)
- Добавить [writeError(w http.ResponseWriter, r *http.Request, e error)](../../services/bank-service/internal/http/partnercollection/handler.go#L28)
- Добавить [requireAnalyst(ctx context.Context) error](../../services/bank-service/internal/http/partnercollection/handler.go#L41)
- Добавить [(h *Handler) GetBankPartnerCollection(ctx context.Context, req origination.GetBankPartnerCollectionRequestObject) (origination.GetBankPartnerCollectionResponseObject, error)](../../services/bank-service/internal/http/partnercollection/handler.go#L48)
- Добавить [(h *Handler) ListBankPartnerIntakes(ctx context.Context, req origination.ListBankPartnerIntakesRequestObject) (origination.ListBankPartnerIntakesResponseObject, error)](../../services/bank-service/internal/http/partnercollection/handler.go#L59)
- Добавить [(h *Handler) RequestPartnerCollectionItem(ctx context.Context, req origination.RequestPartnerCollectionItemRequestObject) (origination.RequestPartnerCollectionItemResponseObject, error)](../../services/bank-service/internal/http/partnercollection/handler.go#L77)

**services/bank-service/internal/http/server.go** — Подключение обработчиков и проверок ролей.

- Затронутый участок [New(](../../services/bank-service/internal/http/server.go#L38)

**services/bank-service/internal/settlement/qualification.go** — Банк сверяет раннюю папку и формальную заявку по заёмщику и неизменяемой атрибуции, фиксирует один результат квалификации. [CaptureIntake и CaptureApplication](../../services/bank-service/internal/settlement/qualification.go)

Событие о выдаче создаётся вместе с проведённой операцией кредита в [банковском репозитории](../../services/bank-service/internal/repository/loan/repository.go).

**services/bank-service/internal/partnerintake/intake.go** — Банковская проекция подтверждённой папки или чтение её документа по паре ключей.

- Добавить [New(db *pgxpool.Pool) *Repository](../../services/bank-service/internal/partnerintake/intake.go#L44)
- Добавить [(r *Repository) Handle(ctx context.Context, e *partnerpb.PartnerEvent) error](../../services/bank-service/internal/partnerintake/intake.go#L46)
- Добавить [receiveIntake(ctx context.Context, tx pgx.Tx, app uuid.UUID, p *partnerpb.PartnerIntakeSubmitted, correlation string) error](../../services/bank-service/internal/partnerintake/intake.go#L71)
- Добавить [selectors(src &#91;&#93;*partnerpb.CollectionSelector) (&#91;&#93;partner.CollectionItemSpec, error)](../../services/bank-service/internal/partnerintake/intake.go#L140)
- Добавить [allows(options &#91;&#93;partner.CollectionItemSpec, item partner.CollectionItemSpec) bool](../../services/bank-service/internal/partnerintake/intake.go#L154)
- Добавить [sendRequest(ctx context.Context, tx pgx.Tx, app uuid.UUID, t partner.BankCollectionTask, correlation string) error](../../services/bank-service/internal/partnerintake/intake.go#L159)
- Добавить [load(ctx context.Context, q interface](../../services/bank-service/internal/partnerintake/intake.go#L167)
- Добавить [updateTask(ctx context.Context, tx pgx.Tx, app uuid.UUID, key string, rev int64, fn func(*partner.BankCollectionTask) error) error](../../services/bank-service/internal/partnerintake/intake.go#L192)
- Добавить [save(ctx context.Context, tx pgx.Tx, view partner.BankCollection) error](../../services/bank-service/internal/partnerintake/intake.go#L216)
- Добавить [routed(t *partner.BankCollectionTask, r *partnerpb.CollectionRouted) error](../../services/bank-service/internal/partnerintake/intake.go#L221)
- Добавить [answered(t *partner.BankCollectionTask, a *partnerpb.CollectionAnswered) error](../../services/bank-service/internal/partnerintake/intake.go#L239)
- Добавить [document(d *commonpb.DocumentMetadata) (*common.DocumentMetadata, error)](../../services/bank-service/internal/partnerintake/intake.go#L264)
- Добавить [(r *Repository) Get(ctx context.Context, app uuid.UUID) (partner.BankCollection, error)](../../services/bank-service/internal/partnerintake/intake.go#L289)
- Добавить [(r *Repository) Document(ctx context.Context, app, id uuid.UUID) (*common.DocumentMetadata, error)](../../services/bank-service/internal/partnerintake/intake.go#L293)

**services/bank-service/internal/partnerintake/journey_integration_test.go** — Проверка переходов сквозного сценария и ролей.

- Добавить [(r roles) Verify(_ context.Context, s string) (jwt.Principal, error)](../../services/bank-service/internal/partnerintake/journey_integration_test.go#L39)
- Добавить [(noFormalSubmission) Execute(context.Context, getcase.Input) (getcase.Output, error)](../../services/bank-service/internal/partnerintake/journey_integration_test.go#L45)
- Добавить [setupDatabase(t *testing.T) *pgxpool.Pool](../../services/bank-service/internal/partnerintake/journey_integration_test.go#L49)
- Добавить [TestConfirmedIntakeBeforeSubmission(t *testing.T)](../../services/bank-service/internal/partnerintake/journey_integration_test.go#L96)
- Добавить [TestFrozenChecklistAcrossMonthAndLegacyIntake(t *testing.T)](../../services/bank-service/internal/partnerintake/journey_integration_test.go#L219)

**services/bank-service/internal/partnerintake/request.go** — Разрешённые позиции папки, идемпотентный запрос и ранняя очередь.

- Добавить [(r *Repository) List(ctx context.Context, limit int, cursor string) (origination.BankPartnerIntakePage, error)](../../services/bank-service/internal/partnerintake/request.go#L20)
- Добавить [(r *Repository) Request(ctx context.Context, app, actor, key uuid.UUID, item partner.CollectionItemSpec) (partner.BankCollectionTask, error)](../../services/bank-service/internal/partnerintake/request.go#L57)

**services/bank-service/internal/repository/loan/partner_settlement_integration_test.go** — Проверка фиксации и повторов банковской выдачи.

- Добавить [TestPartnerSettlementUsesOnlyPostedDisbursements(t *testing.T)](../../services/bank-service/internal/repository/loan/partner_settlement_integration_test.go#L16)

**services/bank-service/internal/repository/loan/repository.go** — Запись банковского факта в транзакции основной операции.

- Затронутый участок [(r *Repository) saveRows(ctx context.Context, s *domain.State) error](../../services/bank-service/internal/repository/loan/repository.go#L265)

**services/bank-service/internal/repository/receive/repository.go** — Запись банковского факта в транзакции основной операции.

- Затронутый участок [(r *Repository) Apply(ctx context.Context, input receive.Input) (bool, error)](../../services/bank-service/internal/repository/receive/repository.go#L43)

**services/bank-service/internal/usecase/case/receive/usecase.go** — Регистрация источника в обычном банковском процессе приёма.

- Затронутый участок [parseApplicationSnapshots(event *eventspb.Event, input Input) (Input, error)](../../services/bank-service/internal/usecase/case/receive/usecase.go#L167)

**services/client-service/cmd/service/main.go** — Жизненный цикл фонового обмена.

- Затронутый участок [run(ctx context.Context, logger *slog.Logger) error](../../services/client-service/cmd/service/main.go#L36)

**services/client-service/internal/container/container.go** — Сборка зависимостей сервиса и подключение маршрутов.

- Затронутый участок [New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*Container, error)](../../services/client-service/internal/container/container.go#L87)
- Затронутый участок [(c *Container) Close()](../../services/client-service/internal/container/container.go#L193)

**services/client-service/internal/http/domainerror/problem.go** — Отражение ошибки связанного дела в HTTP.

- Затронутый участок [mapDomainError(ctx context.Context, err error) common.Problem](../../services/client-service/internal/http/domainerror/problem.go#L78)

**services/client-service/internal/http/server.go** — Подключение обработчиков и проверок ролей.

- Затронутый участок [New(params Params) http.Handler](../../services/client-service/internal/http/server.go#L103)

**services/client-service/internal/origination/access.go** — Отзыв старого рабочего доступа и смена назначения.

- Добавить [(s *Service) SetLinkedCaseAccess(w http.ResponseWriter, r *http.Request, id uuid.UUID, p gen.SetLinkedCaseAccessParams)](../../services/client-service/internal/origination/access.go#L18)

**services/client-service/internal/origination/collection.go** — Ответы, делегирование и проверка полномочий на отдельную позицию.

- Добавить [lockLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, byCase bool) (linked, error)](../../services/client-service/internal/origination/collection.go#L34)
- Добавить [(l linked) authorize(p model.Principal, agency uuid.UUID) error](../../services/client-service/internal/origination/collection.go#L57)
- Добавить [readTask(ctx context.Context, tx pgx.Tx, app uuid.UUID, key string) (task, error)](../../services/client-service/internal/origination/collection.go#L74)
- Добавить [(t task) public(l linked) api.CollectionTask](../../services/client-service/internal/origination/collection.go#L80)
- Добавить [agentTask(t api.CollectionTask) api.AgentCollectionTask](../../services/client-service/internal/origination/collection.go#L92)
- Добавить [route(ctx context.Context, tx pgx.Tx, app uuid.UUID, t task) error](../../services/client-service/internal/origination/collection.go#L96)
- Добавить [(s *Service) request(ctx context.Context, msg *pb.CollectionRequested) error](../../services/client-service/internal/origination/collection.go#L105)
- Добавить [(s *Service) list(w http.ResponseWriter, r *http.Request, id uuid.UUID, agency bool)](../../services/client-service/internal/origination/collection.go#L143)
- Добавить [(s *Service) GetAgentCollection(w http.ResponseWriter, r *http.Request, id uuid.UUID)](../../services/client-service/internal/origination/collection.go#L208)
- Добавить [(s *Service) GetBorrowerCollection(w http.ResponseWriter, r *http.Request, id uuid.UUID)](../../services/client-service/internal/origination/collection.go#L212)
- Добавить [(s *Service) SetCollectionItemAccess(w http.ResponseWriter, r *http.Request, id uuid.UUID, key string, p gen.SetCollectionItemAccessParams)](../../services/client-service/internal/origination/collection.go#L224)
- Добавить [(s *Service) AnswerBorrowerCollectionItem(w http.ResponseWriter, r *http.Request, id uuid.UUID, key string, p gen.AnswerBorrowerCollectionItemParams)](../../services/client-service/internal/origination/collection.go#L233)
- Добавить [(s *Service) AnswerAgentCollectionItem(w http.ResponseWriter, r *http.Request, id uuid.UUID, key string, p gen.AnswerAgentCollectionItemParams)](../../services/client-service/internal/origination/collection.go#L242)
- Добавить [(m mutation) authorize(ctx context.Context, tx pgx.Tx, p model.Principal, member uuid.UUID) (linked, task, error)](../../services/client-service/internal/origination/collection.go#L252)
- Добавить [(s *Service) mutate(w http.ResponseWriter, r *http.Request, m mutation)](../../services/client-service/internal/origination/collection.go#L270)
- Добавить [(s *Service) answer(ctx context.Context, tx pgx.Tx, l linked, t task, p model.Principal, u upload) error](../../services/client-service/internal/origination/collection.go#L390)

**services/client-service/internal/origination/collection_integration_test.go** — Проверка приватного досбора и разрешений.

- Добавить [(v testUsers) Verify(_ context.Context, token string) (model.Principal, error)](../../services/client-service/internal/origination/collection_integration_test.go#L39)
- Добавить [TestLinkedPrivateCollectionIntegration(t *testing.T)](../../services/client-service/internal/origination/collection_integration_test.go#L47)

**services/client-service/internal/origination/document.go** — Запись и выдача PDF через существующее хранилище.

- Добавить [matchesPDF(d common.DocumentMetadata, data &#91;&#93;byte) bool](../../services/client-service/internal/origination/document.go#L26)
- Добавить [(s *Service) stage(ctx context.Context, app uuid.UUID, d common.DocumentMetadata, data &#91;&#93;byte) (string, error)](../../services/client-service/internal/origination/document.go#L31)
- Добавить [(s *Service) attach(ctx context.Context, tx pgx.Tx, app, user uuid.UUID, d common.DocumentMetadata, key string, requirement *string, revision *int64) error](../../services/client-service/internal/origination/document.go#L41)
- Добавить [documentProto(d common.DocumentMetadata) *cpb.DocumentMetadata](../../services/client-service/internal/origination/document.go#L68)
- Добавить [readAnswer(w http.ResponseWriter, r *http.Request) (upload, error)](../../services/client-service/internal/origination/document.go#L86)

**services/client-service/internal/origination/http.go** — HTTP-входы сервиса, principal, версии, авторизация и повторы.

- Добавить [New(db *pgxpool.Pool, store storage.Store, users middleware.Verifier, signer *partneridentity.Signer, agency *partneridentity.Verifier, agentURL string) *Service](../../services/client-service/internal/origination/http.go#L42)
- Добавить [(p problem) Error() string](../../services/client-service/internal/origination/http.go#L53)
- Добавить [fail(w http.ResponseWriter, r *http.Request, err error)](../../services/client-service/internal/origination/http.go#L63)
- Добавить [result(w http.ResponseWriter, value any)](../../services/client-service/internal/origination/http.go#L76)
- Добавить [readJSON(r *http.Request, v any) error](../../services/client-service/internal/origination/http.go#L81)
- Добавить [actor(r *http.Request) model.Principal](../../services/client-service/internal/origination/http.go#L96)
- Добавить [(s *Service) IsRoute(path string) bool](../../services/client-service/internal/origination/http.go#L101)
- Добавить [(s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request)](../../services/client-service/internal/origination/http.go#L107)
- Добавить [(s *Service) borrower(ctx context.Context, p model.Principal) (api.VerifiedBorrower, error)](../../services/client-service/internal/origination/http.go#L160)
- Добавить [(s *Service) WrapBorrowerCommands(next http.Handler) http.Handler](../../services/client-service/internal/origination/http.go#L171)
- Добавить [(s *Service) agentMembership(r *http.Request, p model.Principal) (uuid.UUID, error)](../../services/client-service/internal/origination/http.go#L216)
- Добавить [checkedID(raw string) (uuid.UUID, error)](../../services/client-service/internal/origination/http.go#L243)

**services/client-service/internal/origination/invitation.go** — Сверка личности, подтверждение, версия приглашения и выдача снимка.

- Добавить [(s *Service) remote(ctx context.Context, path string, body any, key, etag string, limit int64) (remoteResponse, error)](../../services/client-service/internal/origination/invitation.go#L23)
- Добавить [sendRemote(w http.ResponseWriter, r *http.Request, res remoteResponse, err error)](../../services/client-service/internal/origination/invitation.go#L68)
- Добавить [(s *Service) ResolveBorrowerInvitation(w http.ResponseWriter, r *http.Request, p gen.ResolveBorrowerInvitationParams)](../../services/client-service/internal/origination/invitation.go#L81)
- Добавить [(s *Service) GetBorrowerInvitation(w http.ResponseWriter, r *http.Request, id uuid.UUID)](../../services/client-service/internal/origination/invitation.go#L96)
- Добавить [(s *Service) DecideBorrowerInvitation(w http.ResponseWriter, r *http.Request, id uuid.UUID, p gen.DecideBorrowerInvitationParams)](../../services/client-service/internal/origination/invitation.go#L106)
- Добавить [(s *Service) review(ctx context.Context, id uuid.UUID, b api.VerifiedBorrower) (api.BorrowerReview, error)](../../services/client-service/internal/origination/invitation.go#L121)
- Добавить [(s *Service) file(ctx context.Context, invitation, document uuid.UUID, b api.VerifiedBorrower, version int64) (&#91;&#93;byte, error)](../../services/client-service/internal/origination/invitation.go#L130)
- Добавить [(s *Service) DownloadBorrowerInvitationFile(w http.ResponseWriter, r *http.Request, id, doc uuid.UUID)](../../services/client-service/internal/origination/invitation.go#L135)

**services/client-service/internal/origination/link.go** — Создание черновика, импорт исходных файлов и событийная передача в банк.

- Добавить [(s *Service) HandleEvent(ctx context.Context, e *pb.PartnerEvent) error](../../services/client-service/internal/origination/link.go#L33)
- Добавить [(s *Service) prepare(ctx context.Context, f *pb.InvitationConfirmed) (api.BorrowerReview, map&#91;uuid.UUID&#93;string, error)](../../services/client-service/internal/origination/link.go#L90)
- Добавить [(s *Service) link(ctx context.Context, tx pgx.Tx, f *pb.InvitationConfirmed, view api.BorrowerReview, objects map&#91;uuid.UUID&#93;string) error](../../services/client-service/internal/origination/link.go#L122)
- Добавить [formPatch(f *common.ApplicationFormPatch) model.ApplicationPatch](../../services/client-service/internal/origination/link.go#L254)
- Добавить [formProto(f *common.ApplicationFormPatch) *cpb.ApplicationForm](../../services/client-service/internal/origination/link.go#L271)

**services/client-service/internal/repository/application/credit.go** — Общий конвертер банковских кредитных условий.

- Затронутый участок [CreditRequestProto(request *common.CreditRequest) *commonpb.CreditRequest](../../services/client-service/internal/repository/application/credit.go#L45)

**services/client-service/internal/repository/application/delete.go** — Защита существующей связи при удалении черновика.

- Затронутый участок [(r *Repository) Delete(ctx context.Context, params model.DeleteApplicationParams) error](../../services/client-service/internal/repository/application/delete.go#L17)

**services/client-service/internal/repository/application/document_content.go** — Проверка пары заявка/файл и разрешённой передачи.

- Затронутый участок [(r *Repository) GetDocumentContent(ctx context.Context, params model.GetDocumentContentParams) (model.DocumentContent, error)](../../services/client-service/internal/repository/application/document_content.go#L19)

**services/client-service/internal/repository/application/get.go** — Актуальные действия для подтверждённой заявки.

- Затронутый участок [(r *Repository) Get(ctx context.Context, orgID, applicationID uuid.UUID) (model.Application, error)](../../services/client-service/internal/repository/application/get.go#L21)

**services/client-service/internal/repository/application/requirements.go** — Блокировка подачи при открытой приватной позиции.

- Затронутый участок [buildPlan(c model.Company, p productSnapshotJSON, f *model.ApplicationForm, docs &#91;&#93;model.ApplicationDocument, ref *time.Time) (*commonpb.RequirementsPlan, error)](../../services/client-service/internal/repository/application/requirements.go#L32)
- Затронутый участок [collectionReadiness(ctx context.Context, db interface](../../services/client-service/internal/repository/application/requirements.go#L61)

**services/client-service/internal/repository/application/submit.go** — Готовность досбора и подтверждённый источник формальной заявки.

- Затронутый участок [(r *Repository) Submit(ctx context.Context, params model.SubmitApplicationParams) (model.Application, error)](../../services/client-service/internal/repository/application/submit.go#L41)
- Затронутый участок [formProto(value model.ApplicationForm) *commonpb.ApplicationForm](../../services/client-service/internal/repository/application/submit.go#L349)

**services/client-service/internal/repository/assistance/activate.go** — Поддержка маршрута подтверждённой папки.

- Затронутый участок [(r *Repository) Activate(ctx context.Context, id, key uuid.UUID, in api.ActivationCommand) (api.Grant, error)](../../services/client-service/internal/repository/assistance/activate.go#L16)

**services/client-service/internal/repository/assistance/repository.go** — Доступ по grant и источнику заявки.

- Затронутый участок [(r *Repository) RequirePartnerOrigin() { r.requirePartnerOrigin = true }](../../services/client-service/internal/repository/assistance/repository.go#L26)
- Затронутый участок [(r *Repository) Request(ctx context.Context, cmd model.AssistanceCommand, input model.AssistanceRequest) (api.Assistance, error)](../../services/client-service/internal/repository/assistance/repository.go#L98)
- Затронутый участок [closeRequest(ctx context.Context, tx transaction, id uuid.UUID, reason api.AssistanceCloseReason, correlation uuid.UUID) (api.Assistance, error)](../../services/client-service/internal/repository/assistance/repository.go#L219)
- Затронутый участок [notFound(err error) error](../../services/client-service/internal/repository/assistance/repository.go#L249)
- Затронутый участок [WithdrawPartnerDelegations(ctx context.Context, tx transaction, app uuid.UUID) error](../../services/client-service/internal/repository/assistance/repository.go#L258)

**services/client-service/internal/repository/workflow/repository.go** — Доступ по grant и источнику заявки.

- Затронутый участок [(r *Repository) lock(ctx context.Context, tx pgx.Tx, c model.WorkflowCommand) (state, error)](../../services/client-service/internal/repository/workflow/repository.go#L159)

**web/e2e/live-partner-origination.spec.ts** — Три браузерные сессии и контроль получения файлов до подачи, кабинет подписанта.

- Добавить [async function signIn(page: Page, role: "AGENT" | "CLIENT" | "ANALYST", home: string, account?: string)](../../web/e2e/live-partner-origination.spec.ts#L7)
- Добавить [pdf(title: string)](../../web/e2e/live-partner-origination.spec.ts#L19)

**web/src/App.tsx** — Обычные маршруты для трёх ролей.

- Затронутый участок [App()](../../web/src/App.tsx#L47)

**web/src/api/http.ts** — Защищённое получение JSON и PDF с той же сессией.

- Затронутый участок [async function authFetch(request: Request): Promise<Response>](../../web/src/api/http.ts#L53)

**web/src/pages/agent/LiveAssignments.tsx** — Переход из рабочего кабинета в дела агентства.

- Затронутый участок [LiveAssignments()](../../web/src/pages/agent/LiveAssignments.tsx#L181)

**web/src/pages/bank/Case.tsx** — Открытие папки до появления формального дела.

- Затронутый участок [IntakePage()](../../web/src/pages/bank/Case.tsx#L43)

**web/src/pages/bank/CaseRequest.tsx** — Документы партнёрской папки в существующем просмотрщике.

- Затронутый участок [CaseRequest({ kase }: { kase: BankCase })](../../web/src/pages/bank/CaseRequest.tsx#L19)

**web/src/pages/bank/Queue.tsx** — Переход аналитика от очереди к ранней папке.

- Затронутый участок [QueuePage()](../../web/src/pages/bank/Queue.tsx#L19)

**web/src/pages/client/Application.tsx** — Задачи по подтверждённой папке в карточке заявки.

- Затронутый участок [ApplicationDetails({ id }: { id: string })](../../web/src/pages/client/Application.tsx#L52)
- Затронутый участок [DraftEditor({ app, product, onChange, fetchApp }: Omit<StepProps, "reload">)](../../web/src/pages/client/Application.tsx#L228)
- Затронутый участок [DraftToolbar(…)](../../web/src/pages/client/Application.tsx#L767)

**web/src/pages/client/ClientAssistance.tsx** — Проверка доступной помощи для самостоятельной заявки.

- Затронутый участок [LiveAssistanceStart({ draftId, initial }: { draftId?: string; initial: NeedFields })](../../web/src/pages/client/ClientAssistance.tsx#L118)
- Затронутый участок [LiveAssistanceDetails({ id }: { id: string })](../../web/src/pages/client/ClientAssistance.tsx#L171)

**web/src/pages/partner/BankCollection.tsx** — Ранняя очередь, открытие оригинала и запрос по фиксированному периоду.

- Добавить [IntakeQueue()](../../web/src/pages/partner/BankCollection.tsx#L8)
- Добавить [ExtraRequest({ options, send, busy }:](../../web/src/pages/partner/BankCollection.tsx#L20)
- Добавить [BankCollection({ id, early = false }: { id: string; early?: boolean })](../../web/src/pages/partner/BankCollection.tsx#L36)

**web/src/pages/partner/Collection.tsx** — Статус агента, приватная загрузка, делегирование и отзыв.

- Добавить [Answer({ base, task, reload, borrower }:](../../web/src/pages/partner/Collection.tsx#L5)
- Добавить [BorrowerCollection({ id }: {id: string})](../../web/src/pages/partner/Collection.tsx#L41)
- Добавить [AgentCollection({ id }: {id: string})](../../web/src/pages/partner/Collection.tsx#L51)

**web/src/pages/partner/Invitation.tsx** — Директор проверяет организацию, файлы, условия и объём согласия.

- Добавить [Invitation()](../../web/src/pages/partner/Invitation.tsx#L9)

**web/src/pages/partner/Portfolio.tsx** — Портфель, назначение, папка, недостающие позиции и приглашение.

- Добавить [Portfolio()](../../web/src/pages/partner/Portfolio.tsx#L14)
- Добавить [CaseAssignment({ item, after }: { item: Schema&#91;"PartnerCase"&#93;; after: () => Promise<void> })](../../web/src/pages/partner/Portfolio.tsx#L42)
- Добавить [PartnerCasePage()](../../web/src/pages/partner/Portfolio.tsx#L64)
- Добавить [DossierEditor({ item, after }: { item: Schema&#91;"PartnerCase"&#93;; after: () => Promise<void> })](../../web/src/pages/partner/Portfolio.tsx#L94)

**web/src/pages/partner/api.ts** — Чтение с обновлением, мутации с ключом и версией, получение Blob.

- Добавить [async function response(path: string, init?: RequestInit)](../../web/src/pages/partner/api.ts#L11)
- Добавить [async function partnerRead<T>(path: string, signal?: AbortSignal): Promise<T>](../../web/src/pages/partner/api.ts#L18)
- Добавить [async function partnerFile(path: string, download: boolean)](../../web/src/pages/partner/api.ts#L22)
- Добавить [usePartnerWrite()](../../web/src/pages/partner/api.ts#L26)
- Добавить [usePartnerRead<T>(path?: string, optional = false, poll = false)](../../web/src/pages/partner/api.ts#L41)
- Добавить [itemName(item: Schema&#91;"CollectionItemSpec"&#93;)](../../web/src/pages/partner/api.ts#L67)

</details>

## Последовательность внедрения и миграции

1. **Зафиксировать базу и развернуть схему.** Сверить OpenAPI с примерами, сгенерировать Go, TypeScript и protobuf. Применить миграции штатной командой каждого сервиса. Добавление таблиц предшествует включению новых обработчиков. При обновлении уже работающего стенда потребители нового поля разворачиваются до отправителей. Старые пакеты банка допускают запрос только по ранее известной позиции.
2. **Идентичность и исходный портфель.** Заполнить демореестр организаций и полномочий из проверенных seed-идентичностей. Связать двух сотрудников с одним партнёром и одного со вторым. Существующее назначение и действующий grant продолжают действовать в своём прежнем scope. Историческому назначению нельзя вычислять агентство по совпадению ИНН или сотруднику. Коммерческий источник возникает при подтверждении конкретной папки. Архив и старые подписи читаются штатными экранами.
3. **Передача.** Агент загружает бизнес-план, отмечает отдельно выписку и выпускает приглашение. Директор проверяет ИНН, получателя, список и состав переданных данных. Конкурентное подтверждение либо повтор события должны указывать на ту же заявку. Агентский сервис сохраняет автора привлечения отдельно от исполнителя.
4. **Первая контрольная точка.** Аналитик открывает раннюю папку и исходный PDF, запрашивает выписку за сохранённый период. Директор отвечает файлом из своего кабинета. Получить те же байты через банковский шлюз, проверить сводный статус в агентском и отказ при попытке прочитать тот же ID. Повторить с другим директором, сторонним сотрудником, пустым и опущенным списком, отдельным разрешением и его отзывом между началом и завершением загрузки.
5. **Обычная кредитная заявка.** После полноты данных директор подаёт именно связанную заявку. Для разового кредита аналитик принимает действующий расчётный вариант, директор принимает оферту и подтверждает мок-подпись. Найти тот же `application_id` в выданном кредите, открыть график и провести частичное погашение. Для новой линии без графика траншей сохранить штатное решение `LINE_SCHEDULE_UNDEFINED`. Проверку обслуживания открытой линии и расчётную историю проводить отдельно.
6. **Второе направление.** После подтверждения передать атрибуцию с фиксированным временем и каналом. Проверка истории компании и уникальная квалификация выполняются банком. Передавать копейки после проводки с `posting_id`. Исполнитель кошелька выбирает тариф по времени фиксации и восстанавливает начисление независимо от порядка прихода. Для самостоятельной заявки начисления отсутствуют. Споры о дублировании привязки направляются владельцу коммерческого правила до корректировки истории.

## Проверка

Команды запускаются из корня. Цели Make импортируют локальный ENV_FILE и передают значения дочерним процессам. Им нужны `AUTH_DEV_CLIENT_PASSWORD`, `AUTH_DEV_ANALYST_PASSWORD` и `AUTH_DEV_AGENT_PASSWORD`. Для пустого последнего значения подставляется созданный демостендом локальный файл. Пароли не печатаются. Для PostgreSQL-тестов задать `AGENT_TEST_DATABASE_URL`, `CLIENT_TEST_DATABASE_URL` и `BANK_DATABASE_URL`, указывающие на раздельные тестовые БД. Для интеграционного S3 использовать `CLIENT_TEST_S3_ENDPOINT` или штатный тестовый backend. При других портах Python использует `PARTNER_CLIENT_BASE`, `PARTNER_AGENT_BASE`, `PARTNER_BANK_BASE` с окончанием `/api`. Для шага кредита задать `CLIENT_GATEWAY_URL` и `BANK_GATEWAY_URL`. Для Vite адреса без `/api` передаются через `WEB_CLIENT_API_PROXY`, `WEB_AGENT_API_PROXY`, `WEB_BACKOFFICE_API_PROXY`. Приватные ключи, токены, файлы с учётными данными и браузерные трассировки в отчёт не включаются.

| Команда | Что проверить |
|---|---|
| `make gen-proto-check` | Типы совпадают с protobuf-описанием, включая старшие номера полей. |
| `go test -count=1 ./pkg/partner... ./services/auth/internal/devseed` | Компиляция общих пакетов и корректная генерация демо-учёток. |
| `go test -count=1 ./services/agent-service/internal/origination ./services/client-service/internal/origination ./services/bank-service/internal/partnerintake` | На отдельных мигрированных тестовых БД: подтверждение, приватный ответ, отзыв, повтор и ранний банковский запрос. Использовать переменные, указанные в самих интеграционных тестах. |
| `go test -count=1 ./services/bank-service/internal/repository/loan -run TestPartnerSettlementUsesOnlyPostedDisbursements` | На банковской тестовой БД только две проведённые выдачи создают финансовые события. |
| `npm --prefix web test && npm --prefix web run build` | Регрессии интерфейса, TypeScript и рабочая веб-сборка. |
| `make demo-partner-up` | Штатная сборка локального многосервисного стенда при доступном Docker. Использовать локальные демороли. |
| `make demo-partner-check` | Через обычные шлюзы показать смешанную папку, пустой список, делегирование/отзыв, прямую заявку. Проверить штатную подачу, получение запроса и ответ прямого клиента. Сохранить выведенный `application_id`. `PARTNER_TRANSFER=1 make demo-partner-check` проверяет передачу дела между сотрудниками. |
| `APPLICATION_ID="$APPLICATION_ID" make demo-partner-loan` | Продолжить тот же смешанный комплект, получить идентификатор кредита, 12 строк и проведённый платёж. Повтор использует сохранённое состояние. |
| `make demo-partner-browser` | С живым фронтендом и тремя шлюзами пройти действия трёх ролей в браузере. `PARTNER_SIGNED_LOAN_ID` включает проверку графика и платежа существующего договора. Режим `--prepare-offer` команды `python3 -m scripts.partner_loan_journey` оставляет новую смешанную заявку директору. Задать `PARTNER_OFFER_APPLICATION_ID` для принятия оферты и мок-подписи в Chrome. |

Протокол фактических прогонов и ограничения среды приведены в исследовании. Владелец второго направления может отдельно пересчитать контроль обеих версий по исполнимому примеру передачи.

## After implementation — required change report

End your final message with:
- Files touched, grouped modified / created / deleted, as clickable paths
- Per file: functions added / changed / removed, one line each
- Deviations from this plan (file or function not in the plan = explain why)
- Verification results (each command, pass/fail)
