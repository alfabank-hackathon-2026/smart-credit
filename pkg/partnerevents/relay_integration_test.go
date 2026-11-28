package partnerevents

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func relayDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "partner_relay_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); admin.Close() })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err = pool.Exec(ctx, Schema+`CREATE TABLE facts(id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	return pool
}

func envelope() *partnerpb.PartnerEvent {
	return &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: uuid.NewString(), AggregateVersion: 1, OccurredAt: timestamppb.Now(), Payload: &partnerpb.PartnerEvent_PayoutLookupRequested{PayoutLookupRequested: &partnerpb.PartnerPayoutLookupRequested{PayoutId: uuid.NewString(), AttemptId: uuid.NewString()}}}
}

func TestReceiveConcurrentDuplicateAtomicRollbackAndConflict(t *testing.T) {
	db := relayDB(t)
	ctx := context.Background()
	e := envelope()
	apply := func(ctx context.Context, tx pgx.Tx, e *partnerpb.PartnerEvent) error {
		_, err := tx.Exec(ctx, `INSERT INTO facts(id) VALUES($1)`, e.EventId)
		return err
	}
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- Receive(ctx, db, e, apply) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM facts`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("facts=%d err=%v", count, err)
	}
	conflict := proto.Clone(e).(*partnerpb.PartnerEvent)
	conflict.AggregateVersion++
	if err := Receive(ctx, db, conflict, apply); err == nil {
		t.Fatal("changed duplicate accepted")
	}
	failed := envelope()
	sentinel := errors.New("injected apply failure")
	err := Receive(ctx, db, failed, func(ctx context.Context, tx pgx.Tx, e *partnerpb.PartnerEvent) error {
		if err := apply(ctx, tx, e); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM facts WHERE id=$1)+(SELECT count(*) FROM partner_event_inbox WHERE event_id=$1)`, failed.EventId).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial commit: count=%d err=%v", count, err)
	}
	if err := Receive(ctx, db, failed, apply); err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
}

func TestEnqueueReplayRejectsChangedBodyAndTopic(t *testing.T) {
	db := relayDB(t)
	ctx := context.Background()
	e := envelope()
	if err := Enqueue(ctx, db, "partner.test", e); err != nil {
		t.Fatal(err)
	}
	if err := Enqueue(ctx, db, "partner.test", e); err != nil {
		t.Fatal(err)
	}
	if err := Enqueue(ctx, db, "partner.other", e); err == nil {
		t.Fatal("topic conflict accepted")
	}
	changed := proto.Clone(e).(*partnerpb.PartnerEvent)
	changed.AggregateVersion++
	if err := Enqueue(ctx, db, "partner.test", changed); err == nil {
		t.Fatal("payload conflict accepted")
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM partner_event_outbox`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
}
