# Agent-service

## Counteroffer review (stage 3)

Apply migration `00010_counteroffer_review.sql` before deploying this binary.
The generated counteroffer HTTP interface is registered in the runtime:

- `GET /agent/partner-cases/{case_id}/counteroffer-review`: safe review, bank
  `review.version` ETag, `Cache-Control: no-store`.
- `POST /agent/partner-cases/{case_id}/counteroffer-review/decisions`: public
  decision fields only, UUID Idempotency-Key and quoted review If-Match;
  returns the client-authorised receipt (initially PENDING).
- `GET /internal/agent/partner-cases/{case_id}/counteroffer-review/availability`:
  live agent-owned assignment and employee availability, with no grant callback.

Only the current assigned active employee in the case's agency can read or
submit; a manager must first assign the case to themselves through the existing
assignment API. Membership and existing activity rows are locked FOR SHARE;
partner_cases is locked FOR UPDATE across client access/decision calls. Activity
is rechecked after acquiring the case lock, including initially missing agents
rows. Database triggers on membership/activity writes take that same case lock,
so direct SQL administration and insertion of an initially missing agents row
cannot commit past an in-flight decision. PostgreSQL can abort a deadlock with
an administrative or assignment transaction; callers retry the same key.

Every read/replay checks client-service live access. Missing client support,
missing service credentials, malformed responses and network failures return
503 COUNTEROFFER_ACCESS_UNAVAILABLE. There is no local grant authorisation or
direct borrower fallback. Client-service owns grant scope, revocation and the
atomic decision/outbox commit. A lost HTTP response is recovered using the same
key at client-service; a bank result already routed before recovery is retained.
Revocation after client commit can hide the local receipt but does not cancel
that already committed command. The real client transaction requires stage 4.

Service identities reuse the configured RSA key paths and IDs:
`AGENT_SERVICE_JWT_PRIVATE_KEY_PATH`, `AGENT_SERVICE_JWT_KEY_ID`,
`AGENT_PARTNER_CLIENT_PUBLIC_KEY_PATH`, `AGENT_PARTNER_CLIENT_KEY_ID`.
Agent -> client JWT audience is client-service, scope counteroffer-review;
client -> agent audience is agent-service, scope counteroffer-availability.
Client origin and per-call timeout reuse AGENT_CLIENT_SERVICE_URL and
AGENT_CLIENT_ACCESS_TIMEOUT. Internal routes are not exposed by external ingress.

The partner worker consumes partner.counteroffer.client along with the existing
origination topic. Agent-service never subscribes to the bank-only decision
stream and never sends decisions directly to bank-service. The consumer checks
stored attribution, event identity/hash and transport uniqueness, independent
route/review/proposal versions and immutable financial fingerprints. BLOCKED and
PENDING routes cannot contain a review; applying either clears stored financial
projection. Only identifiers, version watermarks and hashes remain. Local
receipts retain the safe decision history; access is checked before returning
it. Unknown protobuf fields never enter the typed HTTP projection.

Availability is a transactional, coalescing snapshot outbox maintained by DB
triggers on assignment, membership and activity changes. The worker converts
pending snapshots into partner_stream_outbox in the same transaction as clearing
the pending flag; the existing Kafka worker publishes them. Rapid changes may
skip intermediate availability versions. Startup reconciliation republishes the
current version, and a 30-second reconciliation repairs drift. Reconciliation
never calls client-service and never decides whether a grant is valid.

Keep COUNTEROFFER_REVIEW_ENABLED=false at bank-service. This agent deployment can
be prepared separately after migration, but the complete process must stay off
until client-service, the UI and controlled migration are ready. This stage does
not migrate legacy offers, enable the feature or modify client-service.

### Verification

`go test -short ./services/agent-service/...` runs without external services.
For real PostgreSQL tests, set AGENT_TEST_DATABASE_URL to a disposable database:

```sh
go test -race -count=1 ./services/agent-service/internal/counteroffer ./services/agent-service/migrations
go test -count=1 ./services/agent-service/...
```

Counteroffer tests create isolated schemas and real HTTP servers. The upstream
client grant/command endpoints and public user JWT verifier are test doubles;
the service-to-service RSA JWTs and PostgreSQL locking are real. Revocation
ordering tests verify the agency contract, not the future client database/outbox
implementation. Kafka and the complete three-service flow require later checks.
