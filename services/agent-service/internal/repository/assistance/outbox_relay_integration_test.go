package assistancerepository_test

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg assistancerepository_test -out outbox_mocks_test.go ../../worker/outbox Publisher:OutboxPublisherMock

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	kafkapublisher "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/kafka"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	outboxworker "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/worker/outbox"
)

func outboxConfig() config.OutboxConfig {
	return config.OutboxConfig{
		PollInterval: time.Millisecond, OperationTimeout: time.Second,
		FinishTimeout: time.Second, LeaseDuration: time.Minute, RetryDelay: time.Microsecond,
	}
}

func assignmentHistory(t *testing.T, db *pgxpool.Pool) uuid.UUID {
	t.Helper()
	cmd, event := offeredCommand(t, db, domain.ActionAccept)
	if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
	return cmd.AssignmentID
}

func claimEvent(t *testing.T, repo *outboxrepository.Repository, wantID uuid.UUID, version int64) model.OutboxEvent {
	t.Helper()
	event, found, err := repo.ClaimNext(t.Context(), time.Minute)
	if err != nil || !found || event.AggregateID != wantID || event.AggregateVersion != version {
		t.Fatalf("event=%+v found=%v err=%v", event, found, err)
	}
	return event
}

func markEvent(t *testing.T, repo *outboxrepository.Repository, event model.OutboxEvent) {
	t.Helper()
	if marked, err := repo.MarkPublished(t.Context(), event); err != nil || !marked {
		t.Fatalf("marked=%v err=%v", marked, err)
	}
}

func noClaim(t *testing.T, repo *outboxrepository.Repository) {
	t.Helper()
	if event, found, err := repo.ClaimNext(t.Context(), time.Minute); err != nil || found {
		t.Fatalf("unexpected event=%+v found=%v err=%v", event, found, err)
	}
}

func TestOutboxOrderAndLeaseRecoveryIntegration(t *testing.T) {
	db := database(t)
	id := assignmentHistory(t, db)
	other, _ := offeredCommand(t, db, domain.ActionDecline)
	// A lower version must win even when its created_at sorts after later versions.
	exec(t, db, `UPDATE outbox SET created_at='2000-01-01'::timestamptz + (4-aggregate_version)*interval '1 second'
  WHERE aggregate_id=$1`, id)
	repo := outboxrepository.New(db)
	first := claimEvent(t, repo, id, 1)
	if first.Attempts != 1 || first.Topic != "agent.events" || len(first.Payload) == 0 {
		t.Fatalf("first=%+v", first)
	}
	independent := claimEvent(t, repo, other.AssignmentID, 1)
	markEvent(t, repo, independent)
	noClaim(t, repo)

	if err := repo.Release(t.Context(), first, time.Hour); err != nil {
		t.Fatal(err)
	}
	noClaim(t, repo)
	// Simulate a crash and an elapsed retry/lease using the database clock.
	exec(t, db, "UPDATE outbox SET lease_until=clock_timestamp()-interval '1 second' WHERE event_id=$1", first.ID)
	replacement := claimEvent(t, outboxrepository.New(db), id, 1)
	if replacement.ID != first.ID || replacement.Attempts != 2 || !bytes.Equal(replacement.Payload, first.Payload) {
		t.Fatalf("replacement=%+v", replacement)
	}
	if marked, err := repo.MarkPublished(t.Context(), first); err != nil || marked {
		t.Fatalf("stale mark=%v err=%v", marked, err)
	}
	if err := repo.Release(t.Context(), first, time.Hour); err != nil {
		t.Fatal(err)
	}
	var actual time.Time
	if err := db.QueryRow(t.Context(), "SELECT lease_until FROM outbox WHERE event_id=$1", first.ID).Scan(&actual); err != nil || !actual.Equal(replacement.LeaseUntil) {
		t.Fatalf("stale worker changed current lease: lease=%v err=%v", actual, err)
	}
	markEvent(t, repo, replacement)
	if marked, err := repo.MarkPublished(t.Context(), replacement); err != nil || marked {
		t.Fatalf("duplicate mark=%v err=%v", marked, err)
	}
	for _, version := range []int64{2, 3} {
		markEvent(t, repo, claimEvent(t, repo, id, version))
	}
	noClaim(t, repo)
}

func TestOutboxExpiredOwnerCannotAcknowledgeIntegration(t *testing.T) {
	db := database(t)
	cmd, _ := offeredCommand(t, db, domain.ActionAccept)
	repo := outboxrepository.New(db)
	event, found, err := repo.ClaimNext(t.Context(), time.Microsecond)
	if err != nil || !found || event.AggregateID != cmd.AssignmentID {
		t.Fatalf("event=%+v found=%v err=%v", event, found, err)
	}
	if marked, err := repo.MarkPublished(t.Context(), event); err != nil || marked {
		t.Fatalf("expired mark=%v err=%v", marked, err)
	}
	replacement := claimEvent(t, repo, cmd.AssignmentID, 1)
	if replacement.Attempts != 2 {
		t.Fatalf("attempts=%d", replacement.Attempts)
	}
	markEvent(t, repo, replacement)
}

func TestOutboxSkipsLockedHeadWithoutSkippingVersionIntegration(t *testing.T) {
	db := database(t)
	id := assignmentHistory(t, db)
	other, _ := offeredCommand(t, db, domain.ActionAccept)
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM outbox WHERE aggregate_id=$1 AND aggregate_version=1 FOR UPDATE", id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	repo := outboxrepository.New(db)
	event, found, err := repo.ClaimNext(ctx, time.Minute)
	if err != nil || !found || event.AggregateID != other.AssignmentID {
		t.Fatalf("blocked independent aggregate: event=%+v found=%v err=%v", event, found, err)
	}
	markEvent(t, repo, event)
	noClaim(t, repo)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	markEvent(t, repo, claimEvent(t, repo, id, 1))
}

func TestOutboxRetriesPublishAndAcknowledgementFailuresIntegration(t *testing.T) {
	for _, failure := range []string{"publish", "acknowledgement"} {
		t.Run(failure, func(t *testing.T) {
			db := database(t)
			id := assignmentHistory(t, db)
			repo := outboxrepository.New(db)
			var sent []model.OutboxEvent
			fail := true
			publisher := &OutboxPublisherMock{PublishFunc: func(_ context.Context, event model.OutboxEvent) error {
				sent = append(sent, event)
				if failure == "publish" && fail {
					return errors.New("Kafka unavailable")
				}
				return nil
			}}
			if failure == "acknowledgement" {
				exec(t, db, "ALTER TABLE outbox ADD CONSTRAINT fail_ack CHECK (published_at IS NULL)")
			}
			if worked, err := outboxworker.New(repo, publisher, outboxConfig()).RunOnce(t.Context()); err == nil || !worked {
				t.Fatalf("worked=%v err=%v", worked, err)
			}
			var published int
			if err := db.QueryRow(t.Context(), "SELECT count(*) FROM outbox WHERE published_at IS NOT NULL").Scan(&published); err != nil || published != 0 {
				t.Fatalf("published=%d err=%v", published, err)
			}
			if failure == "acknowledgement" {
				exec(t, db, "ALTER TABLE outbox DROP CONSTRAINT fail_ack")
			}
			fail = false
			// Construct a new worker to model process restart, keeping durable outbox state.
			restarted := outboxworker.New(outboxrepository.New(db), publisher, outboxConfig())
			for range 3 {
				if worked, err := restarted.RunOnce(t.Context()); err != nil || !worked {
					t.Fatalf("worked=%v err=%v", worked, err)
				}
			}
			if worked, err := restarted.RunOnce(t.Context()); err != nil || worked {
				t.Fatalf("worked=%v err=%v", worked, err)
			}
			if len(sent) != 4 || sent[0].ID != sent[1].ID || !bytes.Equal(sent[0].Payload, sent[1].Payload) ||
				sent[0].AggregateID != id || sent[1].Attempts != 2 || sent[2].AggregateVersion != 2 || sent[3].AggregateVersion != 3 {
				t.Fatalf("unexpected replay: %+v", sent)
			}
		})
	}
}

func TestConcurrentOutboxRelaysIntegration(t *testing.T) {
	db := database(t)
	for range 3 {
		assignmentHistory(t, db)
	}
	var mu sync.Mutex
	sent := make(map[uuid.UUID]int)
	publisher := &OutboxPublisherMock{PublishFunc: func(ctx context.Context, event model.OutboxEvent) error {
		var earlier int
		err := db.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND aggregate_version<$2 AND published_at IS NULL`, event.AggregateID, event.AggregateVersion).Scan(&earlier)
		if err != nil {
			return err
		}
		if earlier != 0 {
			return errors.New("published ahead of an unacknowledged earlier version")
		}
		mu.Lock()
		sent[event.ID]++
		mu.Unlock()
		return nil
	}}
	const workers = 8
	failures := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			worker := outboxworker.New(outboxrepository.New(db), publisher, outboxConfig())
			for {
				worked, err := worker.RunOnce(t.Context())
				if err != nil || !worked {
					failures <- err
					return
				}
			}
		})
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 9 {
		t.Fatalf("unique events=%d", len(sent))
	}
	for id, count := range sent {
		if count != 1 {
			t.Fatalf("event %s published %d times without lease expiration", id, count)
		}
	}
	noClaim(t, outboxrepository.New(db))
}

func TestOutboxKafkaReplayIntegration(t *testing.T) {
	brokers := os.Getenv("AGENT_TEST_KAFKA_BROKERS")
	if brokers == "" {
		t.Skip("set AGENT_TEST_KAFKA_BROKERS for real Kafka relay verification")
	}
	db := database(t)
	id := assignmentHistory(t, db)
	publisher, err := kafkapublisher.New(strings.Split(brokers, ","), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	consumer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...), kgo.ConsumeTopics("agent.events"), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	repo := outboxrepository.New(db)
	first := claimEvent(t, repo, id, 1)
	if err := publisher.Publish(ctx, first); err != nil {
		t.Fatal(err)
	}
	// Broker acknowledged, but the process crashed before updating published_at.
	exec(t, db, "UPDATE outbox SET lease_until=clock_timestamp()-interval '1 second' WHERE event_id=$1", first.ID)
	worker := outboxworker.New(outboxrepository.New(db), publisher, outboxConfig())
	for range 3 {
		if worked, err := worker.RunOnce(ctx); err != nil || !worked {
			t.Fatalf("worked=%v err=%v", worked, err)
		}
	}
	var received []*kgo.Record
	for len(received) < 4 {
		fetches := consumer.PollRecords(ctx, 100)
		if err := fetches.Err(); err != nil {
			t.Fatal(err)
		}
		for _, record := range fetches.Records() {
			if string(record.Key) == id.String() {
				received = append(received, record)
			}
		}
	}
	assertKafkaReplay(t, db, id, first.ID, received)
}

func assertKafkaReplay(t *testing.T, db *pgxpool.Pool, id, firstID uuid.UUID, received []*kgo.Record) {
	t.Helper()
	wantVersions := []int64{1, 1, 2, 3}
	if len(received) != len(wantVersions) {
		t.Fatalf("records=%d", len(received))
	}
	for i, record := range received {
		var envelope assistancepb.AssistanceEvent
		if err := proto.Unmarshal(record.Value, &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.AggregateId != id.String() || envelope.AggregateVersion != wantVersions[i] ||
			record.Topic != "agent.events" || record.Partition != received[0].Partition {
			t.Fatalf("record %d has unexpected envelope=%v", i, &envelope)
		}
		var payload []byte
		var published bool
		if err := db.QueryRow(t.Context(), "SELECT payload,published_at IS NOT NULL FROM outbox WHERE event_id=$1", envelope.EventId).Scan(&payload, &published); err != nil || !published || !bytes.Equal(payload, record.Value) {
			t.Fatalf("changed or unacknowledged payload: published=%v err=%v", published, err)
		}
		if i < 2 && envelope.EventId != firstID.String() {
			t.Fatalf("replay changed event_id: %s", envelope.EventId)
		}
		if wantVersions[i] == 2 {
			headers := map[string]string{}
			for _, header := range record.Headers {
				headers[header.Key] = string(header.Value)
			}
			if !strings.Contains(headers["traceparent"], "11111111111111111111111111111111") || headers["tracestate"] != "vendor=value" {
				t.Fatalf("lost trace context: %v", headers)
			}
		}
	}
}
