# Указатель исходных протоколов

Здесь перечислены исходные stdout/stderr именно этого аудита. Каждая ссылка ведёт к полному журналу команды или группы однотипных команд, включая неудачные попытки. UTC взят из первого timestamp начала; точные аргументы, cwd и сообщения находятся в заголовке соответствующего журнала. Для самостоятельных сопоставлений артефактов без таймера длительность не восстанавливалась. Некоторые коды 1/2 специально демонстрируют нарушение инварианта или недоступность окружения. Интерпретация результата дана в [основном журнале](VERIFICATION_LOG.md).

| Протокол | Начало UTC | Exit | Длительность, с |
|---|---|---|---|
| [agent-diagnostic-paced.log](logs/agent-diagnostic-paced.log) | 2026-11-28T09:15:48 | 0 | 247.93 |
| [agent-diagnostic-serialized.log](logs/agent-diagnostic-serialized.log) | 2026-11-28T09:12:46 | 1 | 116.45 |
| [agent-diagnostic.log](logs/agent-diagnostic.log) | 2026-11-28T09:08:14 | 1 | 203.08 |
| [agent-smoke-colima.log](logs/agent-smoke-colima.log) | 2026-11-28T09:02:24 | 1 | 292.69 |
| [agent-smoke.log](logs/agent-smoke.log) | 2026-11-28T09:00:22 | 1 | 38.73 |
| [agent-workflow-diagnostics.log](logs/agent-workflow-diagnostics.log) | 2026-11-28T09:01:04 | 1 | 5.53 |
| [assessment-diagnostic-current-action.log](logs/assessment-diagnostic-current-action.log) | 2026-11-28T09:10:33 | 0 | 158.45 |
| [assessment-diagnostic.log](logs/assessment-diagnostic.log) | 2026-11-28T09:08:13 | 1 | 56.96 |
| [assessment-smoke.log](logs/assessment-smoke.log) | 2026-11-28T09:04:11 | 1 | 193.86 |
| [auth-smoke.log](logs/auth-smoke.log) | 2026-11-28T09:09:17 | 0 | 42.55 |
| [compose-profiles.log](logs/compose-profiles.log) | 2026-11-28T09:05:09 | 0 | 1.57 |
| [demo-up-diagnostic.log](logs/demo-up-diagnostic.log) | 2026-11-28T09:08:37 | 0 | 98.64 |
| [demo-up.log](logs/demo-up.log) | 2026-11-28T09:04:15 | 2 | 239.98 |
| [deploy-python312.log](logs/deploy-python312.log) | 2026-11-28T09:01:37 | 0 | 0.34 |
| [deploy-unit.log](logs/deploy-unit.log) | 2026-11-28T09:00:16 | 1 | 0.54 |
| [fault-bureau.log](logs/fault-bureau.log) | 2026-11-28T09:17:52 | 0 | 59.35 |
| [fault-postgres.log](logs/fault-postgres.log) | 2026-11-28T09:17:54 | 0 | 52.09 |
| [final-worktree.log](logs/final-worktree.log) | 2026-11-28T09:30:41.360669 | 0 | — |
| [finance-assistant-loopback.log](logs/finance-assistant-loopback.log) | 2026-11-28T09:01:04.498632 | 0 | 2.167 |
| [finance-assistant.log](logs/finance-assistant.log) | 2026-11-28T09:00:40.384215 | 1 | 8.434 |
| [finance-env.log](logs/finance-env.log) | 2026-11-28T09:00:40.430593 | 0 | 0.137 |
| [finance-eval.log](logs/finance-eval.log) | 2026-11-28T09:00:01.261870 | 0 | 1.157 |
| [finance-files-nov.log](logs/finance-files-nov.log) | 2026-11-28T09:15:50.952782 | 0 | 1.534 |
| [finance-files-oct.log](logs/finance-files-oct.log) | 2026-11-28T09:15:50.953415 | 0 | 1.383 |
| [finance-help-rpc-local.log](logs/finance-help-rpc-local.log) | 2026-11-28T09:04:14.045946 | 1 | 0.917 |
| [finance-jury-hashes.log](logs/finance-jury-hashes.log) | 2026-11-28T09:05:19.872069 | 0 | 0.111 |
| [finance-jury-november.log](logs/finance-jury-november.log) | 2026-11-28T09:04:51.820499 | 0 | 1.266 |
| [finance-lint.log](logs/finance-lint.log) | 2026-11-28T09:00:40.505744 | 0 | 1.267 |
| [finance-loan-crosscheck.log](logs/finance-loan-crosscheck.log) | 2026-11-28T09:01:49.473133 | 0 | 2.906 |
| [finance-lock-network.log](logs/finance-lock-network.log) | 2026-11-28T09:00:14.240218 | 0 | 8.546 |
| [finance-lock.log](logs/finance-lock.log) | 2026-11-28T09:00:01.260975 | 2 | 4.540 |
| [finance-parser-nov.log](logs/finance-parser-nov.log) | 2026-11-28T09:15:50.952827 | 0 | 0.416 |
| [finance-parser-oct.log](logs/finance-parser-oct.log) | 2026-11-28T09:15:45.576446 | 0 | 0.405 |
| [finance-proto.log](logs/finance-proto.log) | 2026-11-28T09:00:01.260975 | 0 | 1.562 |
| [finance-pyenv.log](logs/finance-pyenv.log) | 2026-11-28T09:00:01.261284 | 0 | 0.075 |
| [finance-scoring-loopback.log](logs/finance-scoring-loopback.log) | 2026-11-28T09:00:56.756594 | 0 | 9.401 |
| [finance-scoring-rpc-local.log](logs/finance-scoring-rpc-local.log) | 2026-11-28T09:04:07.210459 | 0 | 0.764 |
| [finance-scoring-rpc.log](logs/finance-scoring-rpc.log) | 2026-11-28T09:03:55.921688 | 1 | 0.733 |
| [finance-scoring.log](logs/finance-scoring.log) | 2026-11-28T09:00:40.309503 | 2 | 8.403 |
| [gateway-smoke.log](logs/gateway-smoke.log) | 2026-11-28T09:09:15 | 0 | 14.90 |
| [github-actions-final.log](logs/github-actions-final.log) | 2026-11-28T09:22:31 | 1 | 30.17 |
| [github-actions.log](logs/github-actions.log) | 2026-11-28T09:05:53 | 0 | 1.01 |
| [github-permission.log](logs/github-permission.log) | 2026-11-28T09:05:53 | 0 | 0.95 |
| [github-visibility.log](logs/github-visibility.log) | 2026-11-28T09:05:53 | 0 | 0.89 |
| [go-base-loopback.log](logs/go-base-loopback.log) | 2026-11-28T09:02:25 | 0 | 42.44 |
| [go-base.log](logs/go-base.log) | 2026-11-28T09:00:16 | 1 | 72.95 |
| [go-db-kafka.log](logs/go-db-kafka.log) | 2026-11-28T09:01:42 | 1 | 45.89 |
| [go-db-shared.log](logs/go-db-shared.log) | 2026-11-28T09:02:23 | 1 | 195.78 |
| [go-lint-retry.log](logs/go-lint-retry.log) | 2026-11-28T09:01:42 | 2 | 9.45 |
| [go-lint.log](logs/go-lint.log) | 2026-11-28T09:00:16 | 2 | 0.27 |
| [go-live-scoring.log](logs/go-live-scoring.log) | 2026-11-28T09:15:05.300633 | 0 | 6.97 |
| [go-mod-verify.log](logs/go-mod-verify.log) | 2026-11-28T09:18:43 | 0 | 1.28 |
| [go-openapi-diff.log](logs/go-openapi-diff.log) | 2026-11-28T09:13:29.566530 | 0 различий | — |
| [go-openapi.log](logs/go-openapi.log) | 2026-11-28T09:05:14 | 0 | 8.67 |
| [go-race-postgres-kafka.log](logs/go-race-postgres-kafka.log) | 2026-11-28T09:06:41 | 0 | 113.24 |
| [go-vet.log](logs/go-vet.log) | 2026-11-28T09:00:16 | 0 | 31.42 |
| [k6-50vu.log](logs/k6-50vu.log) | 2026-11-28T09:21:13 | 0 | 473.86 |
| [q1-diagnostic-current-gateway.log](logs/q1-diagnostic-current-gateway.log) | 2026-11-28T09:11:10 | 0 | 118.14 |
| [q1-diagnostic.log](logs/q1-diagnostic.log) | 2026-11-28T09:09:17 | 1 | 62.94 |
| [real-model.log](logs/real-model.log) | 2026-11-28T09:16:35.130874 | 124 (pull) | 55,23 (pull) |
| [recovery-agent-init.log](logs/recovery-agent-init.log) | 2026-11-28T09:09:54.388870 | 1 | 73.46 |
| [recovery-agent-keypath.log](logs/recovery-agent-keypath.log) | 2026-11-28T09:11:23.061795 | 1 | 71.20 |
| [recovery-agent-openssl.log](logs/recovery-agent-openssl.log) | 2026-11-28T09:12:57.344532 | 1 | 73.39 |
| [recovery-agent-s3.log](logs/recovery-agent-s3.log) | 2026-11-28T09:14:40.425292 | 1 | 129.28 |
| [recovery-agent.log](logs/recovery-agent.log) | 2026-11-28T09:17:20.671445 | 0 | 107.10 |
| [seed-check.log](logs/seed-check.log) | 2026-11-28T09:13:29 | 0 | 1.98 |
| [snapshot.log](logs/snapshot.log) | 2026-11-28T09:22:21.209140 | 0 (метаданные) | — |
| [web-build.log](logs/web-build.log) | 2026-11-28T09:00:48.188534 | 0 | 6.89 |
| [web-bundle.log](logs/web-bundle.log) | 2026-11-28T09:00:55.113347 | 0 | 0.16 |
| [web-e2e-loopback.log](logs/web-e2e-loopback.log) | 2026-11-28T09:00:08.241391 | 0 | 229.56 |
| [web-e2e-webkit-recheck.log](logs/web-e2e-webkit-recheck.log) | 2026-11-28T09:05:45.679175 | 1 | 27.64 |
| [web-e2e-webkit.log](logs/web-e2e-webkit.log) | 2026-11-28T09:03:47.879538 | 1 | 84.52 |
| [web-e2e.log](logs/web-e2e.log) | 2026-11-28T08:59:45.753833 | 1 | 1.14 |
| [web-format-zone.log](logs/web-format-zone.log) | 2026-11-28T09:02:20.507891 | 0 | 0.09 |
| [web-gen-diff.log](logs/web-gen-diff.log) | 2026-11-28T08:59:48.471561 | 0 | 0.01 |
| [web-gen.log](logs/web-gen.log) | 2026-11-28T08:59:45.753822 | 0 | 2.69 |
| [web-jury-live.log](logs/web-jury-live.log) | 2026-11-28T09:10:19.762384 | 0 | 33.12 |
| [web-jury-offer.log](logs/web-jury-offer.log) | 2026-11-28T09:12:04.669988 | 0 | 55.78 |
| [web-npm-ci.log](logs/web-npm-ci.log) | 2026-11-28T08:59:25.761656 | 0 | 0.45 |
| [web-offer-precision.log](logs/web-offer-precision.log) | 2026-11-28T09:07:24.709740 | 0 | 0.09 |
| [web-portfolio.log](logs/web-portfolio.log) | 2026-11-28T09:04:32.262142 | 0 | 4.08 |
| [web-postman.log](logs/web-postman.log) | 2026-11-28T09:02:20.440284 | 0 | 0.04 |
| [web-preview.log](logs/web-preview.log) | 2026-11-28T09:02:28.143457 | 0 | 5.18 |
| [web-routes.log](logs/web-routes.log) | 2026-11-28T09:03:17.106388 | 0 | 0.18 |
| [web-typecheck.log](logs/web-typecheck.log) | 2026-11-28T09:00:20.867853 | 0 | 27.25 |
| [web-unit-loopback.log](logs/web-unit-loopback.log) | 2026-11-28T09:00:16.650704 | 0 | 8.39 |
| [web-unit.log](logs/web-unit.log) | 2026-11-28T08:59:45.753822 | 1 | 7.29 |
| [web-webkit-file.log](logs/web-webkit-file.log) | 2026-11-28T09:07:00.503160 | 0 | 0.96 |
| [web-worktree-incomplete-archive.log](logs/web-worktree-incomplete-archive.log) | 2026-11-28T09:30:17.330036 | 1 | 3.59 |
| [web-worktree-loopback-blocked.log](logs/web-worktree-loopback-blocked.log) | 2026-11-28T09:30:31.923711 | 1 | 13.06 |
| [web-worktree-manifests.log](logs/web-worktree-manifests.log) | 2026-11-28T09:31:03.589475 | 0 | 13.05 |
