# Agent telemetry implementation plan

Goal: connect agent-service to the existing OpenTelemetry stack before business dashboards and load tests.
Architecture: reuse pkg/telemetry; preserve access checks, transactions and delivery semantics. Route labels must be templates, never IDs. No payloads or credentials in telemetry.

- [x] Add behavioral tests for HTTP route labels and Kafka parent context.
- [x] Initialize telemetry at startup/shutdown, instrument SQL and observe the pool.
- [x] Instrument HTTP including authorization failures and manually routed workspace endpoints.
- [x] Instrument every Kafka processing attempt and commit with propagated context.
- [x] Extend Collector topics/groups/readiness and Compose environment; update documentation.
- [x] Run targeted race tests, Go tests and configuration validation. Compare the remote deployment separately; do not deploy uncommitted changes to the shared stack.

User constraints: features/agent-telemetry based on fetched main; no commits or pushes. Work in the existing checkout on the dedicated branch. Business metrics/dashboard and load scenarios follow this foundational stage.

Verification: go test ./... passed; go test -race ./services/agent-service/... ./pkg/telemetry/... passed. PostgreSQL integration tests skip without dedicated test DSNs. Both Compose combinations validate. Collector configuration validated using the installed server image in a temporary container with no network. Runtime export, collector-outage business smoke, business dashboards and load tests remain unverified/not implemented in this stage. Remote deployment is failed with active SHA 38767b4; shared services were not changed.

Runtime verification on 2026-11-26: PASS on a disposable server Compose project, source based on 206d04c with uncommitted agent changes compiled into a separate image. Agent tests ran with an actual AGENT_TEST_DATABASE_URL and -race. Full recommendations/documents/package/bank-response/revocation workflow passed while Collector was stopped. After recovery, Jaeger verified HTTP → client → SQL and accept → outbox → Kafka; Prometheus verified HTTP/SQL/Kafka/pool/process/outbox/readiness; Loki verified a log matching the HTTP trace ID. Reproduction: python3 scripts/profile_v2_docker_smoke.py --agent-telemetry. Business dashboards and load testing are still separate work.

An unrelated existing --quality failure was observed: missing comments on bank tables application_securities, loan_audit, loan_idempotency, loan_outbox, loan_processed_events, loan_requests, loan_schedule, loan_transactions, loans. Agent telemetry smoke was decoupled from that check; the comment check itself was not weakened or changed.

Final verification after fast-forward to 82ec914: the server run succeeded with PostgreSQL-backed race tests, full agent workflow during Collector outage, Jaeger HTTP/SQL/Kafka traces, Prometheus HTTP/SQL/Kafka/pool/process/outbox/readiness metrics, Loki trace and assistance correlation. Fault scenarios passed for unauthorized requests, client-service outage, Kafka outage with queued assistance delivery, PostgreSQL outage with increased error counters and pool recovery, and agent restart. All faults affected only the disposable Compose project.

Two defects found and fixed: safe assistance_id/correlation_id fields were removed by the log allowlist; typed UUIDs were exported as byte arrays through the actual slog/OTLP bridge. Regression tests cover preservation, secret filtering, and string UUID serialization through a real SDK log exporter. The targeted golangci-lint and race checks pass. No commits, pushes or changes to the production release were performed.
