package counteroffer

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func refresh(ctx context.Context, tx pgx.Tx, id uuid.UUID) (partner.CounterofferAvailability, error) {
	var a partner.CounterofferAvailability
	if _, err := tx.Exec(ctx, "SELECT refresh_counteroffer_availability($1)", id); err != nil {
		return a, err
	}
	err := tx.QueryRow(ctx, "SELECT state,version,clock_timestamp() FROM counteroffer_availability WHERE case_id=$1", id).Scan(&a, &a.Version, &a.CheckedAt)
	return a, notFound(err)
}

func (s *Service) GetCounterofferAgentAvailability(w http.ResponseWriter, r *http.Request, id common.Id) {
	var a partner.CounterofferAvailability
	err := pgx.BeginFunc(r.Context(), s.DB, func(tx pgx.Tx) error {
		if _, err := s.lock(r.Context(), tx, id, uuid.Nil, true); err != nil {
			return err
		}
		var err error
		a, err = refresh(r.Context(), tx, id)
		return err
	})
	if err != nil {
		writeError(w, err)
		return
	}
	respond(w, 200, a)
}

// Reconcile scans linked cases on startup and periodically. Triggers normally
// maintain this outbox in the mutation transaction; reconciliation repairs drift
// and republishes current availability once on startup without changing versions.
func (s *Service) Reconcile(ctx context.Context, republish bool) error {
	rows, err := s.DB.Query(ctx, "SELECT id FROM partner_cases WHERE link IS NOT NULL ORDER BY id")
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			// Use a fresh statement after acquiring the case lock, so employee state is
			// read after any concurrent committed assignment change.
			if _, err := s.lock(ctx, tx, id, uuid.Nil, true); err != nil {
				return err
			}
			if _, err := refresh(ctx, tx, id); err != nil {
				return err
			}
			if republish {
				_, err := tx.Exec(ctx, "UPDATE counteroffer_availability SET pending=true WHERE case_id=$1", id)
				return err
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) flushAvailability(ctx context.Context) (bool, error) {
	found := false
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var a partner.CounterofferAvailability
		var checked time.Time
		err := tx.QueryRow(ctx, "SELECT state,version,checked_at FROM counteroffer_availability WHERE pending ORDER BY case_id LIMIT 1 FOR UPDATE SKIP LOCKED").Scan(&a, &a.Version, &checked)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		b := &pb.CounterofferAvailabilityChanged{ApplicationId: a.ApplicationId.String(), CaseId: a.CaseId.String(), PartnerId: a.PartnerId.String(), AccessRevision: a.AccessRevision, Version: a.Version, Available: a.Available, CheckedAt: timestamppb.New(checked)}
		if a.AssignedAgentId != nil {
			v := a.AssignedAgentId.String()
			b.AssignedAgentId = &v
		}
		if a.BlockReason != nil {
			b.BlockReason = pb.CounterofferBlockReason(pb.CounterofferBlockReason_value["COUNTEROFFER_BLOCK_REASON_"+string(*a.BlockReason)])
		}
		e := &pb.PartnerEvent{AggregateId: b.ApplicationId, Payload: &pb.PartnerEvent_CounterofferAvailabilityChanged{CounterofferAvailabilityChanged: b}}
		if err = partnerstream.Enqueue(ctx, tx, "partner.counteroffer.agent", e); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE counteroffer_availability SET pending=false WHERE case_id=$1", a.CaseId)
		return err
	})
	return found, err
}

func (s *Service) Run(ctx context.Context, logger *slog.Logger) {
	// No network callbacks during reconciliation or internal availability reads.
	startup := true
	next := time.Time{}
	timer := time.NewTicker(500 * time.Millisecond)
	defer timer.Stop()
	for ctx.Err() == nil {
		op, cancel := context.WithTimeout(ctx, 5*time.Second)
		if time.Now().After(next) {
			if err := s.Reconcile(op, startup); err != nil {
				logger.Warn("counteroffer availability reconciliation pending")
			} else {
				startup = false
				next = time.Now().Add(30 * time.Second)
			}
		}
		for op.Err() == nil {
			found, err := s.flushAvailability(op)
			if err != nil {
				logger.Warn("counteroffer availability delivery pending")
				break
			}
			if !found {
				break
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
