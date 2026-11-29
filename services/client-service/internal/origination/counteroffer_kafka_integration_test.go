package origination

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestCounterofferKafkaInboxAndTransactionalOutbox(t *testing.T) {
	address := os.Getenv("CLIENT_TEST_KAFKA_BROKERS")
	if address == "" {
		t.Skip("set CLIENT_TEST_KAFKA_BROKERS to an isolated broker")
	}
	f := newReviewFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	brokers := strings.Split(address, ",")
	peer, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()), kgo.AllowAutoTopicCreation(), kgo.ConsumeTopics(reviewRoute, reviewDecision), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	unlinkedApp := uuid.NewString()
	worker, err := partnerstream.New(f.s.db, brokers, "client-review-test-"+uuid.NewString(), []string{ReviewBank, ReviewAgent}, func(ctx context.Context, e *pb.PartnerEvent) error {
		if e.AggregateId != f.app.String() && e.AggregateId != unlinkedApp {
			return nil
		}
		return f.s.HandleEvent(ctx, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); worker.Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
	defer func() { cancel(); <-done; worker.Close() }()
	e := proto.Clone(f.event).(*pb.PartnerEvent)
	e.EventId = uuid.NewString()
	e.AggregateVersion = 2
	e.GetCounterofferStatePublished().Review.Version = 2
	raw, err := proto.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = peer.ProduceSync(ctx, &kgo.Record{Topic: ReviewBank, Key: []byte(f.app.String()), Value: raw}).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	availability := &pb.PartnerEvent{EventId: uuid.NewString(), AggregateId: f.app.String(), AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: uuid.NewString(), Payload: &pb.PartnerEvent_CounterofferAvailabilityChanged{CounterofferAvailabilityChanged: &pb.CounterofferAvailabilityChanged{ApplicationId: f.app.String(), CaseId: f.caseID.String(), PartnerId: f.in.Identity.PartnerId.String(), Version: 1, Available: false, BlockReason: pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_MEMBERSHIP_INACTIVE, CheckedAt: timestamppb.Now()}}}
	// The next linked case must progress past an obsolete availability on the same partition.
	expired := proto.Clone(availability).(*pb.PartnerEvent)
	expired.EventId, expired.AggregateId = uuid.NewString(), unlinkedApp
	expired.GetCounterofferAvailabilityChanged().ApplicationId = unlinkedApp
	expired.GetCounterofferAvailabilityChanged().CaseId = uuid.NewString()
	expired.GetCounterofferAvailabilityChanged().CheckedAt = timestamppb.New(time.Now().Add(-2 * time.Minute))
	raw, err = proto.Marshal(expired)
	if err != nil {
		t.Fatal(err)
	}
	if err = peer.ProduceSync(ctx, &kgo.Record{Topic: ReviewAgent, Key: []byte(unlinkedApp), Value: raw}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	raw, err = proto.Marshal(availability)
	if err != nil {
		t.Fatal(err)
	}
	if err = peer.ProduceSync(ctx, &kgo.Record{Topic: ReviewAgent, Key: []byte(f.app.String()), Value: raw}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	for f.count(t, `SELECT count(*) FROM client_counteroffer_inbox WHERE topic='partner.counteroffer.bank'`) != 2 || f.count(t, `SELECT count(*) FROM client_counteroffer_inbox WHERE topic='partner.counteroffer.agent'`) != 1 {
		select {
		case <-ctx.Done():
			t.Fatal("Kafka bank projection did not commit", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	var decision *pb.CounterofferDecision
	err = pgx.BeginFunc(ctx, f.s.db, func(tx pgx.Tx) error {
		var err error
		decision, err = authorizeReview(ctx, tx, f.caseID, uuid.New(), `"2"`, 2, f.in)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	gotRoute, gotDecision := false, false
	for !gotRoute || !gotDecision {
		records := peer.PollFetches(ctx)
		if err = records.Err(); err != nil {
			t.Fatal(err)
		}
		for _, r := range records.Records() {
			if string(r.Key) != f.app.String() {
				continue
			}
			event := new(pb.PartnerEvent)
			if err = proto.Unmarshal(r.Value, event); err != nil {
				t.Fatal(err)
			}
			if route := event.GetCounterofferRouted(); route != nil {
				if route.Review != nil || route.Route.Recipient != pb.CounterofferRoute_BLOCKED {
					t.Fatal("Kafka blocked route leaked financial terms")
				}
				gotRoute = true
			}
			if command := event.GetCounterofferDecisionAuthorized(); command != nil {
				if command.Decision.DecisionId != decision.DecisionId || command.ExpectedReviewVersion != 2 || command.ApplicationId != f.app.String() {
					t.Fatal("Kafka command changed authorized identity")
				}
				gotDecision = true
			}
		}
	}
	if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 1 {
		t.Fatal("Kafka replay duplicated decision")
	}
}
