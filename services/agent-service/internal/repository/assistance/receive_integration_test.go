package assistancerepository_test

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg assistancerepository_test -out mocks_test.go ../../usecase/assistance/receive Events

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	processedrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/processed"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assistance/receive"
)

func database(t *testing.T, historical ...bool) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AGENT_TEST_DATABASE_URL")

	if dsn == "" {
		t.Skip("set AGENT_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid AGENT_TEST_DATABASE_URL")
	}
	schema := "agent_receive_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns = 10
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if _, err := db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	exec(t, db, "CREATE SCHEMA "+schema)
	dir := filepath.Join("..", "..", "..", "migrations")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		// Legacy programme tests exercise its original migrations before retirement.
		if len(historical) > 0 && historical[0] && file.Name() >= "00007" {
			continue
		}
		if !strings.HasSuffix(file.Name(), ".sql") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		up, _, ok := strings.Cut(string(contents), "-- +goose Down")

		if !ok {
			t.Fatal("migration must contain Down section")
		}
		exec(t, db, up)
	}

	return db
}

func exec(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()

	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func receiver(db *pgxpool.Pool, events receive.Events) *receive.UseCase {
	if events == nil {
		events = outboxrepository.New(db)
	}

	return receive.New(transaction.New(db), processedrepository.New(db), assistancerepository.New(db), assignmentrepository.New(db), events)
}

func fixture(t *testing.T) model.AssistanceEvent {
	t.Helper()
	event := model.AssistanceEvent{
		Metadata: model.EventMetadata{ID: uuid.New(), CorrelationID: "integration", Traceparent: "00-11111111111111111111111111111111-2222222222222222-01", Tracestate: "vendor=value"},
		Snapshot: domain.Assistance{
			ID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(), Scope: domain.Scope{NeedID: uuid.New()},
			RequestVersion: 1, ConsentVersion: 1, ClientEventVersion: 1, Lifecycle: "OPEN", CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
		},
	}
	seal(t, &event)

	return event
}

func seal(t *testing.T, event *model.AssistanceEvent) {
	t.Helper()
	data, err := json.Marshal(struct {
		Snapshot domain.Assistance
		Grant    *domain.Grant
	}{event.Snapshot, event.Grant})
	if err != nil {
		t.Fatal(err)
	}
	event.Metadata.PayloadHash = sha256.Sum256(append([]byte(event.Metadata.ID.String()+event.Metadata.CorrelationID), data...))
}

func cancelled(t *testing.T, event model.AssistanceEvent) model.AssistanceEvent {
	t.Helper()
	event.Metadata.ID = uuid.New()
	event.Snapshot.ClientEventVersion++
	event.Snapshot.RequestVersion++
	event.Snapshot.Lifecycle = "CLOSED"
	closedAt, reason := event.Snapshot.CreatedAt.Add(time.Minute), "CLIENT_CANCELLED"
	event.Snapshot.ClosedAt, event.Snapshot.CloseReason = &closedAt, &reason
	seal(t, &event)

	return event
}

func apply(t *testing.T, uc *receive.UseCase, event model.AssistanceEvent, want model.ReceiveOutcome) {
	t.Helper()
	outcome, err := uc.Execute(t.Context(), event)

	if err != nil || outcome != want {
		t.Fatalf("outcome=%s want=%s err=%v", outcome, want, err)
	}
}

func TestDuplicateAndConflictingIdentityIntegration(t *testing.T) {
	db := database(t)
	uc, event := receiver(db, nil), fixture(t)
	apply(t, uc, event, model.OutcomeApplied)
	apply(t, receiver(db, nil), event, model.OutcomeDuplicate)
	changed := event
	changed.Snapshot.OrgID = uuid.New()
	seal(t, &changed)

	if _, err := uc.Execute(t.Context(), changed); !errors.Is(err, domain.ErrEventConflict) {
		t.Fatalf("changed event ID content: %v", err)
	}
	changed = event
	changed.Metadata.ID = uuid.New()
	seal(t, &changed)

	if _, err := uc.Execute(t.Context(), changed); !errors.Is(err, domain.ErrEventConflict) {
		t.Fatalf("different event ID for same version: %v", err)
	}
	var count int

	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM processed_events`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("processed=%d err=%v", count, err)
	}
	other := fixture(t)
	appID := uuid.New()
	other.Snapshot.OrgID, other.Snapshot.Scope.ApplicationID = event.Snapshot.OrgID, &appID
	seal(t, &other)
	apply(t, uc, other, model.OutcomeApplied)
}

func TestCancellationBeforeRequestSurvivesRestartIntegration(t *testing.T) {
	db := database(t)
	event := fixture(t)
	closed := cancelled(t, event)
	apply(t, receiver(db, nil), closed, model.OutcomeApplied)
	apply(t, receiver(db, nil), event, model.OutcomeSkipped)
	event.Metadata.ID, event.Snapshot.ClientEventVersion = uuid.New(), 3
	event.Snapshot.RequestVersion = 3
	seal(t, &event)
	apply(t, receiver(db, nil), event, model.OutcomeSkipped)
	var lifecycle string
	var count int

	if err := db.QueryRow(t.Context(), `SELECT lifecycle FROM assistance_requests WHERE assistance_id = $1`, event.Snapshot.ID).Scan(&lifecycle); err != nil || lifecycle != "CLOSED" {
		t.Fatalf("lifecycle=%s err=%v", lifecycle, err)
	}

	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM processed_events`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("processed=%d err=%v", count, err)
	}
}

func TestConcurrentDeliveryIntegration(t *testing.T) {
	for _, duplicate := range []bool{true, false} {
		name := "request races cancellation"

		if duplicate {
			name = "duplicate request deliveries"
		}
		t.Run(name, func(t *testing.T) {
			db := database(t)
			uc, event := receiver(db, nil), fixture(t)
			inputs := []model.AssistanceEvent{event, event}

			if !duplicate {
				inputs[1] = cancelled(t, event)
			}
			start := make(chan struct{})
			done := make(chan error, len(inputs))
			for _, input := range inputs {
				go func() { <-start; _, err := uc.Execute(t.Context(), input); done <- err }()
			}
			close(start)
			for range inputs {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			var lifecycle string
			var count int

			if err := db.QueryRow(t.Context(), `SELECT lifecycle FROM assistance_requests WHERE assistance_id = $1`, event.Snapshot.ID).Scan(&lifecycle); err != nil {
				t.Fatal(err)
			}

			if err := db.QueryRow(t.Context(), `SELECT count(*) FROM processed_events`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			want, wantCount := "OPEN", 1

			if !duplicate {
				want, wantCount = "CLOSED", 2
			}

			if lifecycle != want || count != wantCount {
				t.Fatalf("lifecycle=%s inbox=%d", lifecycle, count)
			}
		})
	}
}

func TestProjectionFailureRollsBackInboxIntegration(t *testing.T) {
	db := database(t)
	uc, first := receiver(db, nil), fixture(t)
	apply(t, uc, first, model.OutcomeApplied)
	second := fixture(t)
	second.Snapshot.OrgID, second.Snapshot.Scope.NeedID = first.Snapshot.OrgID, first.Snapshot.Scope.NeedID
	seal(t, &second)

	if _, err := uc.Execute(t.Context(), second); err == nil {
		t.Fatal("accepted another open assistance for same need")
	}
	var count int

	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM processed_events WHERE event_id = $1`, second.Metadata.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("failed event retained: %d %v", count, err)
	}
	second.Snapshot.Scope.NeedID = uuid.New()
	seal(t, &second)
	apply(t, uc, second, model.OutcomeApplied)
}

func TestCancellationClosesAssignmentAtomicallyIntegration(t *testing.T) {
	for _, status := range []string{"OFFERED", "PENDING_ACTIVATION", "ACTIVE"} {
		t.Run(status, func(t *testing.T) {
			db := database(t)
			uc, requested := receiver(db, nil), fixture(t)
			apply(t, uc, requested, model.OutcomeApplied)
			agentID, assignmentID := uuid.New(), uuid.New()
			exec(t, db, `INSERT INTO agents (id, is_active) VALUES ($1, true)`, agentID)
			exec(t, db, `INSERT INTO agent_slots (agent_id, slot_no) VALUES ($1, 1)`, agentID)
			exec(t, db, `INSERT INTO assignments
    (id, assistance_id, assistance_request_id, org_id, need_id, request_version, agent_id,
     slot_no, version, status, expires_at, grant_id, grant_version)
    VALUES ($1, $2, $3, $4, $5, 1, $6, 1, 3, $7, now() + interval '5 minutes',
     CASE WHEN $7 = 'ACTIVE' THEN $8::uuid END, CASE WHEN $7 = 'ACTIVE' THEN 1 END)`,
				assignmentID, requested.Snapshot.ID, requested.Snapshot.RequestID, requested.Snapshot.OrgID,
				requested.Snapshot.Scope.NeedID, agentID, status, uuid.New())
			exec(t, db, `INSERT INTO activation_jobs (assignment_id, idempotency_key) VALUES ($1, $2)`, assignmentID, uuid.New())
			closed := cancelled(t, requested)
			want := errors.New("outbox write failed")

			if _, err := receiver(db, &EventsMock{AssignmentClosedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error { return want }}).Execute(t.Context(), closed); !errors.Is(err, want) {
				t.Fatalf("cancellation error=%v", err)
			}
			var lifecycle, persistedStatus string
			var occupied, completed bool
			var count int

			if err := db.QueryRow(t.Context(), `SELECT lifecycle FROM assistance_requests WHERE assistance_id = $1`, requested.Snapshot.ID).Scan(&lifecycle); err != nil {
				t.Fatal(err)
			}

			if err := db.QueryRow(t.Context(), `SELECT status, slot_no IS NOT NULL FROM assignments WHERE id = $1`, assignmentID).Scan(&persistedStatus, &occupied); err != nil {
				t.Fatal(err)
			}

			if err := db.QueryRow(t.Context(), `SELECT completed_at IS NOT NULL FROM activation_jobs WHERE assignment_id = $1`, assignmentID).Scan(&completed); err != nil {
				t.Fatal(err)
			}

			if lifecycle != "OPEN" || persistedStatus != status || !occupied || completed {
				t.Fatalf("partial rollback: lifecycle=%s status=%s occupied=%v completed=%v", lifecycle, persistedStatus, occupied, completed)
			}

			if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM processed_events) + (SELECT count(*) FROM assignment_audit) + (SELECT count(*) FROM outbox)`).Scan(&count); err != nil || count != 1 {
				t.Fatalf("partial inbox/audit/outbox: %d %v", count, err)
			}
			apply(t, uc, closed, model.OutcomeApplied)
			apply(t, receiver(db, nil), closed, model.OutcomeDuplicate)

			if err := db.QueryRow(t.Context(), `SELECT status, slot_no IS NOT NULL FROM assignments WHERE id = $1`, assignmentID).Scan(&persistedStatus, &occupied); err != nil || persistedStatus != "CLOSED" || occupied {
				t.Fatalf("slot not released: status=%s occupied=%v err=%v", persistedStatus, occupied, err)
			}

			if err := db.QueryRow(t.Context(), `SELECT completed_at IS NOT NULL FROM activation_jobs WHERE assignment_id = $1`, assignmentID).Scan(&completed); err != nil || !completed {
				t.Fatalf("activation not stopped: %v", err)
			}

			if err := db.QueryRow(t.Context(), `SELECT count(*) FROM assignment_audit WHERE assignment_id = $1 AND assignment_version = 4`, assignmentID).Scan(&count); err != nil || count != 1 {
				t.Fatalf("audit count=%d err=%v", count, err)
			}
			var payload []byte
			var eventTopic, trace string

			if err := db.QueryRow(t.Context(), `SELECT payload, topic, headers->>'traceparent' FROM outbox WHERE aggregate_id = $1 AND aggregate_version = 4`, assignmentID).Scan(&payload, &eventTopic, &trace); err != nil {
				t.Fatal(err)
			}
			event := new(assistancepb.AssistanceEvent)

			if err := proto.Unmarshal(payload, event); err != nil {
				t.Fatal(err)
			}
			snapshot := event.GetAssignmentPublicStatePublished()

			if eventTopic != "agent.events" || trace != closed.Metadata.Traceparent || event.Producer != "agent-service" ||
				event.CorrelationId != closed.Metadata.CorrelationID || snapshot.GetStatus() != assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_CLOSED ||
				snapshot.GetAssignmentId() != assignmentID.String() || snapshot.GetReason() != assistancepb.AssignmentReason_ASSIGNMENT_REASON_CLIENT_CANCELLED {
				t.Fatalf("invalid closed event: %v", event)
			}
		})
	}
}
