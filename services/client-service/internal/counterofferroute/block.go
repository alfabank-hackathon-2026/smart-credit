// Package counterofferroute invalidates the safe routing projection when client
// access is withdrawn. It does not authorize commands or call agent-service.
package counterofferroute

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

type Queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func Block(ctx context.Context, q Queryer, app uuid.UUID) error {
	var raw, route []byte
	var caseID, partner string
	// The caller owns the assistance lock. A simultaneous command can produce a
	// PostgreSQL deadlock abort; callers must retry the original idempotency key.
	var locked uuid.UUID
	if err := q.QueryRow(ctx, `SELECT id FROM applications WHERE id=$1 FOR UPDATE`, app).Scan(&locked); err != nil {
		return err
	}
	err := q.QueryRow(ctx, `SELECT r.snapshot,r.route,p.case_id::text,p.partner_id::text FROM client_counteroffer_reviews r JOIN partner_applications p USING(application_id) WHERE application_id=$1 FOR UPDATE OF r`, app).Scan(&raw, &route, &caseID, &partner)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(raw) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	v := new(pb.CounterofferReview)
	if err = proto.Unmarshal(raw, v); err != nil {
		return err
	}
	old := new(pb.CounterofferRoute)
	if len(route) > 0 {
		if err = proto.Unmarshal(route, old); err != nil {
			return err
		}
	}
	next := &pb.CounterofferRoute{Version: old.Version + 1, Recipient: pb.CounterofferRoute_BLOCKED, BlockReason: pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_GRANT_REVOKED, CheckedAt: timestamppb.Now()}
	route, err = proto.Marshal(next)
	if err != nil {
		return err
	}
	if _, err = q.Exec(ctx, `UPDATE client_counteroffer_reviews SET route=$2,route_facts=NULL,availability_failed=true WHERE application_id=$1`, app, route); err != nil {
		return err
	}
	msg := &pb.CounterofferRouted{ApplicationId: app.String(), CaseId: caseID, PartnerId: partner, ProposalVersion: v.Current.ProposalVersion, ReviewVersion: v.Version, Route: next}
	return partnerstream.Enqueue(ctx, q, "partner.counteroffer.client", &pb.PartnerEvent{AggregateId: app.String(), Payload: &pb.PartnerEvent_CounterofferRouted{CounterofferRouted: msg}})
}
