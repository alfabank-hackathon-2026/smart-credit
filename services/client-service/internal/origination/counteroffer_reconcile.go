package origination

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func jsonReviewFacts(a api.CounterofferAccess, av *pb.CounterofferAvailabilityChanged, r *pb.CounterofferRoute) ([]byte, error) {
	return json.Marshal([]any{a.AccessRevision, a.GrantId, a.GrantVersion, a.AssignmentId, a.AssignedAgentId, av.Version, r.Recipient, r.BlockReason, r.AssignedAgentId})
}

func (s *Service) fetchReviewAvailability(ctx context.Context, id uuid.UUID) (*pb.CounterofferAvailabilityChanged, error) {
	token, err := s.reviewSigner.Token()
	if err != nil {
		return nil, reviewUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.agentURL+"/internal/agent/partner-cases/"+id.String()+"/counteroffer-review/availability", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, reviewUnavailable
	}
	var a api.CounterofferAvailability
	dec := json.NewDecoder(io.LimitReader(res.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&a); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, invalid
	}
	out := &pb.CounterofferAvailabilityChanged{ApplicationId: a.ApplicationId.String(), CaseId: a.CaseId.String(), PartnerId: a.PartnerId.String(), AccessRevision: a.AccessRevision, Version: a.Version, Available: a.Available, CheckedAt: timestamppb.New(a.CheckedAt)}
	if a.AssignedAgentId != nil {
		v := a.AssignedAgentId.String()
		out.AssignedAgentId = &v
	}
	if a.BlockReason != nil {
		out.BlockReason = pb.CounterofferBlockReason(pb.CounterofferBlockReason_value["COUNTEROFFER_BLOCK_REASON_"+string(*a.BlockReason)])
	}
	if !validReviewAvailability(out) || a.CaseId != id || time.Since(a.CheckedAt) > availabilityMaxAge || a.CheckedAt.After(time.Now().Add(5*time.Second)) {
		return nil, invalid
	}
	return out, nil
}

func (s *Service) ReconcileCounteroffers(ctx context.Context) error {
	rows, err := s.db.Query(ctx, `SELECT p.case_id FROM partner_applications p JOIN client_counteroffer_reviews r USING(application_id) WHERE r.snapshot IS NOT NULL ORDER BY p.case_id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	var first error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		av, remoteErr := s.fetchReviewAvailability(ctx, id)
		err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
			a, err := reviewAccess(ctx, tx, id)
			if err != nil {
				return err
			}
			failed := remoteErr != nil
			if !failed && (av.ApplicationId != a.ApplicationId.String() || av.PartnerId != a.PartnerId.String()) {
				failed = true
			}
			if failed {
				if _, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET availability_failed=true WHERE application_id=$1`, a.ApplicationId); err != nil {
					return err
				}
			}
			if !failed {
				if err = saveReviewAvailability(ctx, tx, a.ApplicationId, av); err != nil {
					return err
				}
			}
			return publishReviewRoute(ctx, tx, a, failed, false)
		})
		if err != nil && first == nil {
			first = err
		}
	}
	return first
}
