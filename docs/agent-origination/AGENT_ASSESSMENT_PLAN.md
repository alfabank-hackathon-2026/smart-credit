# Публичная оценка банка в кабинете агента

## Цель

По запросу пользователя показать назначенному агенту результат оценки поданной заявки и рассчитанные банком предварительные условия. Основание плана — `main@c96283b`.

В самостоятельном сценарии клиент видит итог, финансовые детали и рассчитанные варианты. Балл из 1000, класс риска и вклад факторов видит аналитик. У банка есть отдельный экран папки до подачи. После формальной подачи агентской заявки аналитик открывает обычное кредитное дело с оценкой. В агентском кабинете уже работают подача, ответы на разрешённые запросы, согласование встречных условий и действия с офертой. Разрыв виден в ответе агентского API и в карточке «Заявка в банке». [Клиентский экран](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/web/src/pages/client/AssessmentView.tsx#L93) · [Публичный результат](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/pkg/assessment/engine.go#L121) · [Банковское дело](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/web/src/pages/bank/Case.tsx#L155)

## Файлы

Изменить при реализации (ссылки на проверенный срез).

- [api/partner-common.yaml](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/api/partner-common.yaml#L1282) — добавить необязательное поле `assessment_summary` в `AgentApplicationState`.
- [application.go](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/services/client-service/internal/origination/application.go#L21) — собрать краткий ответ в существующем агентском GET.
- [AgentApplication.tsx](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/web/src/pages/partner/AgentApplication.tsx#L7) — вывести оценку в карточке дела.
- [representation_integration_test.go](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/services/client-service/internal/origination/representation_integration_test.go) и [live-workspace.spec.ts](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/web/e2e/live-workspace.spec.ts#L118) — проверить границы доступа, содержимое ответа и смену состояний на экране.
- Сгенерировать типы из контракта — [Go](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/pkg/api/partner/types.gen.go), [TypeScript для партнёра](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/web/src/api/generated/partner-common.ts), [TypeScript для агентского канала](https://github.com/alfabank-hackathon-2026/smart-credit/blob/c96283b/web/src/api/generated/agent-origination.ts).

Создание и удаление файлов реализации не требуется.

## Функции

- Изменить `(*Service).agentApplicationHTTP(w http.ResponseWriter, r *http.Request)`. Только в GET партнёрского дела после проверки назначения и действующего представительства прочитать результат для той же пары `l.org` и `l.app` в текущей транзакции.
- Добавить `agentAssessmentSummary(raw []byte, status string, pending bool, now time.Time) *api.AgentAssessmentSummary` для отбора полей и проверки сроков.
- Изменить `AgentApplication({ caseId, base }: { caseId: string; base?: string })`. Использовать существующий опрос агентского GET, подписи статусов и форматирование денег, ставок и сроков.
- Добавить `TestAgentAssessmentSummary(t *testing.T)`, `TestAgentAssessmentReadAccess(t *testing.T)` и браузерный сценарий перехода от оценки к оферте.

## Порядок реализации

1. **Проверить источник на тестовом стенде.** Пройти агентскую подачу на подготовленном профиле «Янтарный склад» с заполненными финансовыми данными. По одному `application_id` сравнить результат в банковском деле, публичный результат клиента и ответ агенту. Для новой компании отдельно воспроизвести дозапрос. Если банковский расчёт готов, а публичный снимок отсутствует и у клиента, сначала локализовать сбой публикации. Пустая папка до подачи и ожидание ответа на дозапрос сами по себе не подтверждают сбой.
2. **Расширить только чтение.** Расширить GET `/agent/partner-cases/{case_id}/application`. Тот же обработчик обслуживает старый маршрут сопровождения, для него сохранить прежний ответ. Источник — сохранённый `applications.public_assessment`. Возвращать актуальность, дату расчёта, срок действия и публичный статус. Единственное дополнение из клиентского конвейера — предварительные варианты с названием продукта, суммой, сроком, ставкой, максимальным платежом и сроком действия варианта. Выбирать поля явно. Полный клиентский результат содержит денежные потоки, изменения и детали дозапросов, которые могут раскрыть сведения, переданные клиентом напрямую. Сохранять исходные единицы и порядок вариантов. Расчёт, события, схема БД и POST-команды находятся вне объёма изменения.
3. **Привязать показ к этапу.** Во время `SUBMITTED / UNDER_REVIEW / NEEDS_INFO` показывать актуальный итог. При `NEEDS_INFO` направлять к существующему разделу «Ответы банку», где уже учтены права на каждую позицию. Пока снимка нет или ожидается банковское обновление, выводить нейтральный статус. Для просроченного снимка — дату и отметку «Расчёт устарел». Предварительные условия доступны только при актуальном результате и действующем сроке самого варианта. Проверять срок также на экране, если вкладка осталась открытой. Брать статус из уже загруженной заявки. Метод `repo.Get` учитывает встречное предложение даже при задержке банковского события. С момента встречного предложения или оферты показывать существующие экраны согласования, принятия и подписи. Для старого сервера без нового поля и неизвестного формата снимка сохранять работоспособность карточки без блока.

## Проверка и выпуск

- Контракт и сборка — `make gen-openapi web-gen`, затем `make check-web`. Пересобрать **оба** сервиса. Agent-service декодирует ответ client-service в типизированную структуру и со старым типом отбросит новое поле.
- Backend — `go test -count=1 -v ./services/client-service/internal/origination ./services/agent-service/internal/origination ./pkg/assessment` с тестовой PostgreSQL и заданными `CLIENT_TEST_DATABASE_URL` и `AGENT_TEST_DATABASE_URL`. Проверить актуальный результат, пропущенную или старую схему, ожидание, истечение срока, переговоры и повторное чтение. Сверить точный набор полей JSON для партнёрского GET, старого GET сопровождения и ответов на POST. Проверить отказ чужому агенту, прежнему исполнителю после переназначения и при отзыве представительства. Существующие проверки повторной подачи и принятия оферты должны выполняться.
- Интерфейс — `npm --prefix web run e2e -- --project=api live-workspace.spec.ts live-client-application.spec.ts`. В новом сценарии проверить исчезновение старых условий после обновления, при потере доступа и при переходе к оферте. На отдельном стенде — `make demo-partner-browser` с подготовленной агентской офертой для сценария подписи. Проверить совпадение предварительных условий с клиентским экраном для одной ревизии и отсутствие частных данных в сетевом ответе агента. Пропущенный целевой тест не засчитывать.
- Выпуск — сначала совместимые версии client-service и agent-service, затем web. После обновления проверить поле через внешний агентский GET. Старый интерфейс игнорирует новое поле. Блок можно убрать откатом web, данные и кредитные решения отката не требуют.

## After implementation — required change report

End your final message with:
- Files touched, grouped modified / created / deleted, as clickable paths
- Per file: functions added / changed / removed, one line each
- Deviations from this plan (file or function not in the plan = explain why)
- Verification results (each command, pass/fail)
