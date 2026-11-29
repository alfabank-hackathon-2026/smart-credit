package partnerevents

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestPublishFailureStagesAndPendingEvent(t *testing.T) {
	for _, stage := range []string{"begin", "read", "publish"} {
		t.Run(stage, func(t *testing.T) {
			db := relayDB(t)
			ctx := t.Context()
			client, err := kgo.NewClient(kgo.SeedBrokers("127.0.0.1:1"))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			r := &Relay{db: db, client: client}
			e := envelope()
			if err = Enqueue(ctx, db, "synthetic.topic", e); err != nil {
				t.Fatal(err)
			}
			switch stage {
			case "begin":
				db.Close()
			case "read":
				if _, err = db.Exec(ctx, `DROP TABLE partner_event_outbox`); err != nil {
					t.Fatal(err)
				}
			}
			bounded, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
			defer cancel()
			worked, err := r.PublishOne(bounded)
			var failure *outboxError
			if worked != (stage == "commit") || !errors.As(err, &failure) || failure.operation != "partner.outbox."+stage {
				t.Fatalf("worked=%v error=%v", worked, err)
			}
			var output bytes.Buffer
			slog.New(telemetry.NewLogHandler(slog.NewJSONHandler(&output, nil))).LogAttrs(ctx, slog.LevelError, "partner outbox failed", failure.logAttrs()...)
			if !strings.Contains(output.String(), failure.operation) {
				t.Fatalf("missing stage: %s", output.String())
			}
			if stage == "publish" {
				if failure.eventID != e.EventId || failure.topic != "synthetic.topic" {
					t.Fatalf("missing envelope: %+v", failure)
				}
				var count int
				if err = db.QueryRow(ctx, `SELECT count(*) FROM partner_event_outbox WHERE published_at IS NULL`).Scan(&count); err != nil || count != 1 {
					t.Fatalf("pending=%d err=%v", count, err)
				}
			}
		})
	}
}

// Kafka is at-least-once: a failed mark/commit may cause a second physical
// record. The consumer inbox must apply its fact exactly once.
func TestPublishRecoveryDeduplicatesAfterMarkAndCommitFailure(t *testing.T) {
	broker := os.Getenv("PARTNER_TEST_KAFKA_BROKERS")
	if broker == "" {
		t.Skip("PARTNER_TEST_KAFKA_BROKERS is not set")
	}
	for _, stage := range []string{"mark", "commit"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			db := relayDB(t)
			topic := "info-regression-" + uuid.NewString()
			client, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(broker, ",")...), kgo.AllowAutoTopicCreation())
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			consumer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(broker, ",")...), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
			if err != nil {
				t.Fatal(err)
			}
			defer consumer.Close()
			e := envelope()
			if err = Enqueue(ctx, db, topic, e); err != nil {
				t.Fatal(err)
			}
			trigger := `CREATE FUNCTION reject_delivery() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic failure' USING ERRCODE='23514'; END $$; `
			if stage == "mark" {
				trigger += `CREATE TRIGGER reject_delivery BEFORE UPDATE ON partner_event_outbox FOR EACH ROW EXECUTE FUNCTION reject_delivery()`
			} else {
				trigger += `CREATE CONSTRAINT TRIGGER reject_delivery AFTER UPDATE ON partner_event_outbox DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_delivery()`
			}
			if _, err = db.Exec(ctx, trigger); err != nil {
				t.Fatal(err)
			}
			r := &Relay{db: db, client: client}
			worked, err := r.PublishOne(ctx)
			var failure *outboxError
			if worked != (stage == "commit") || !errors.As(err, &failure) || failure.operation != "partner.outbox."+stage {
				t.Fatalf("worked=%v error=%v", worked, err)
			}
			var pending int
			if err = db.QueryRow(ctx, `SELECT count(*) FROM partner_event_outbox WHERE published_at IS NULL`).Scan(&pending); err != nil || pending != 1 {
				t.Fatalf("pending=%d err=%v", pending, err)
			}
			if _, err = db.Exec(ctx, `DROP TRIGGER reject_delivery ON partner_event_outbox`); err != nil {
				t.Fatal(err)
			}
			if worked, err = r.PublishOne(ctx); err != nil || !worked {
				t.Fatalf("recovery worked=%v err=%v", worked, err)
			}
			if worked, err = r.PublishOne(ctx); err != nil || worked {
				t.Fatalf("empty outbox worked=%v err=%v", worked, err)
			}
			apply := func(ctx context.Context, tx pgx.Tx, e *partnerpb.PartnerEvent) error {
				_, err := tx.Exec(ctx, `INSERT INTO facts(id) VALUES($1)`, e.EventId)
				return err
			}
			records := 0
			for records < 2 && ctx.Err() == nil {
				fetched := consumer.PollRecords(ctx, 2-records)
				if err = fetched.Err(); err != nil {
					t.Fatal(err)
				}
				for _, record := range fetched.Records() {
					received := new(partnerpb.PartnerEvent)
					if err = proto.Unmarshal(record.Value, received); err != nil {
						t.Fatal(err)
					}
					if received.EventId != e.EventId {
						t.Fatal("wrong event")
					}
					if err = Receive(ctx, db, received, apply); err != nil {
						t.Fatal(err)
					}
					records++
				}
			}
			var facts, inbox, published int
			if err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM facts),(SELECT count(*) FROM partner_event_inbox),(SELECT count(*) FROM partner_event_outbox WHERE published_at IS NOT NULL)`).Scan(&facts, &inbox, &published); err != nil || facts != 1 || inbox != 1 || published != 1 || records != 2 {
				t.Fatalf("facts/inbox/published/records=%d/%d/%d/%d err=%v", facts, inbox, published, records, err)
			}
		})
	}
}
