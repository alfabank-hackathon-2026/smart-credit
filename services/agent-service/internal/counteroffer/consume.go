package counteroffer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

var (
	errEvent   = errors.New("invalid counteroffer event")
	errPayload = errors.New("counteroffer identity reused with different payload")
)

func validID(s string) bool { id, e := uuid.Parse(s); return e == nil && id != uuid.Nil }

// Consume accepts only client-routed safe snapshots. Neither a bank snapshot
// nor a bank-only decision command can create an agency projection.
func (s *Service) Consume(ctx context.Context, e *pb.PartnerEvent) error {
	b := e.GetCounterofferRouted()
	if b == nil {
		return nil
	}
	if !validID(e.EventId) || !validID(e.AggregateId) || e.AggregateVersion < 1 || b.ApplicationId != e.AggregateId || !validID(b.CaseId) || !validID(b.PartnerId) || b.ReviewVersion < 1 || b.ProposalVersion < 1 || !validRoute(b.Route) {
		return errEvent
	}
	if b.Route.Recipient == pb.CounterofferRoute_ASSIGNED_AGENT {
		if !validReview(b) {
			return errEvent
		}
	} else if b.Review != nil {
		return errEvent
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(e)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Serialize globally duplicated event IDs, including reuse across cases.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", e.EventId); err != nil {
			return err
		}
		var old []byte
		err := tx.QueryRow(ctx, "SELECT payload_hash FROM counteroffer_inbox WHERE event_id=$1", e.EventId).Scan(&old)
		if err == nil {
			if !bytes.Equal(old, hash[:]) {
				return errPayload
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		c, err := s.lock(ctx, tx, uuid.MustParse(b.CaseId), uuid.Nil, true)
		if err != nil {
			return err
		}
		if c.Application.String() != b.ApplicationId || c.Partner.String() != b.PartnerId {
			return errEvent
		}
		var attributed bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM settlement_attributions a JOIN partner_cases c ON c.id=a.case_id
   WHERE a.application_id=$1 AND a.case_id=$2 AND a.partner_id=$3 AND a.originating_agent_id=c.originator)`, c.Application, c.ID, c.Partner).Scan(&attributed); err != nil {
			return err
		}
		if !attributed {
			return errEvent
		}
		if _, err = tx.Exec(ctx, "INSERT INTO counteroffer_reviews(case_id,application_id) VALUES($1,$2) ON CONFLICT DO NOTHING", c.ID, c.Application); err != nil {
			return err
		}
		if err = applyRoutedProjection(ctx, tx, c, b, e.AggregateVersion); err != nil {
			return err
		}

		_, err = tx.Exec(ctx, "INSERT INTO counteroffer_inbox(event_id,payload_hash,application_id,transport_version) VALUES($1,$2,$3,$4)", e.EventId, hash[:], c.Application, e.AggregateVersion)
		return err
	})
}

func applyRoutedProjection(ctx context.Context, tx pgx.Tx, c linkedCase, b *pb.CounterofferRouted, transportVersion int64) error {
	var err error
	var rv, bv, pv, tv int64
	var route *partner.CounterofferRoute
	var review *partner.CounterofferReview
	var negotiation *uuid.UUID
	var reviewHash []byte
	var revisionHashes map[string]string
	if err = tx.QueryRow(ctx, `SELECT route_version,review_version,proposal_version,transport_version,route,review,negotiation_id,review_hash,revision_hashes FROM counteroffer_reviews WHERE case_id=$1 FOR UPDATE`, c.ID).Scan(&rv, &bv, &pv, &tv, &route, &review, &negotiation, &reviewHash, &revisionHashes); err != nil {
		return err
	}
	incoming, negotiation, reviewHash, err := incomingReview(b, bv, negotiation, reviewHash, revisionHashes)
	if err != nil {
		return err
	}
	if err = checkRouteVersion(b.Route, route, rv); err != nil {
		return err
	}
	// Every snapshot has its own transport identity, even when its state is old.
	var collision bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM counteroffer_inbox WHERE application_id=$1 AND transport_version=$2)", c.Application, transportVersion).Scan(&collision); err != nil {
		return err
	}
	if collision {
		return errPayload
	}
	if transportVersion > tv {
		previousReview := review
		if b.Route.Version > rv {
			r, err := httpRoute(b.Route)
			if err != nil {
				return err
			}
			route = &r
			rv = r.Version
			// Switching route never carries forward conditions issued for an old recipient.
			review = nil
		}
		if b.Route.Version == rv && b.Review != nil && b.ReviewVersion >= bv && b.ProposalVersion >= pv {
			if previousReview != nil && b.ReviewVersion == bv && !sameFinancial(*previousReview, *incoming) {
				return errPayload
			}
			if previousReview != nil && !immutableHistory(*previousReview, *incoming) {
				return errPayload
			}
			review = incoming
			if err = updateRoutedReceipts(ctx, tx, c.ID, incoming.Decisions); err != nil {
				return err
			}
		}
		if b.ReviewVersion > bv {
			if b.Review == nil {
				reviewHash = nil
			}
			bv = b.ReviewVersion
		}
		if b.ProposalVersion > pv {
			pv = b.ProposalVersion
		}
		if review != nil && (review.Version < bv || review.Current.ProposalVersion < pv) {
			// A newer bank watermark on an obsolete route cannot leave an
			// older financial projection readable on the current route.
			review = nil
		}
		tv = transportVersion
		if route == nil || route.Recipient != "ASSIGNED_AGENT" {
			review = nil
		}
		if _, err = tx.Exec(ctx, `UPDATE counteroffer_reviews SET route_version=$2,review_version=$3,proposal_version=$4,transport_version=$5,route=$6,review=$7,negotiation_id=$8,review_hash=$9,revision_hashes=$10 WHERE case_id=$1`, c.ID, rv, bv, pv, tv, route, review, negotiation, reviewHash, revisionHashes); err != nil {
			return err
		}
	}
	return nil
}

func validRoute(r *pb.CounterofferRoute) bool {
	if r == nil || r.Version < 1 || r.CheckedAt == nil || r.CheckedAt.CheckValid() != nil {
		return false
	}
	switch r.Recipient {
	case pb.CounterofferRoute_PENDING:
		return r.AssignedAgentId == nil && r.BlockReason == 0
	case pb.CounterofferRoute_ASSIGNED_AGENT:
		return validID(r.GetAssignedAgentId()) && r.BlockReason == 0
	case pb.CounterofferRoute_BLOCKED:
		return r.AssignedAgentId == nil && r.BlockReason >= 1 && r.BlockReason <= 4
	}
	return false
}

func validReview(b *pb.CounterofferRouted) bool {
	v := b.Review
	if v == nil || v.Version != b.ReviewVersion || v.Current == nil || v.Current.ProposalVersion != b.ProposalVersion || !proto.Equal(v.Route, b.Route) || !validID(v.Current.NegotiationId) || len(v.Revisions) == 0 {
		return false
	}
	seen := map[int64]bool{}
	current := false
	for _, r := range v.Revisions {
		if !validRevision(r, b) || r.NegotiationId != v.Current.NegotiationId || r.ProposalVersion > b.ProposalVersion || seen[r.ProposalVersion] {
			return false
		}
		seen[r.ProposalVersion] = true
		if r.ProposalVersion == b.ProposalVersion {
			current = proto.Equal(r, v.Current)
		}
	}
	if !current {
		return false
	}
	return validReviewDecisions(v.Decisions, v.Current.NegotiationId, seen)
}

func validReviewDecisions(decisions []*pb.CounterofferDecision, negotiation string, seen map[int64]bool) bool {
	ids := map[string]bool{}
	for _, d := range decisions {
		if d == nil || !validID(d.DecisionId) || ids[d.DecisionId] || d.NegotiationId != negotiation || !seen[d.ProposalVersion] || !validID(d.AgentId) || d.DecidedAt == nil || d.DecidedAt.CheckValid() != nil || d.Result < 1 || d.Result > 6 || d.Action < 1 || d.Action > 3 {
			return false
		}
		if d.Comment != nil && (utf8.RuneCountInString(*d.Comment) > 1000 || strings.ContainsRune(*d.Comment, '\x00')) {
			return false
		}
		if d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES && strings.TrimSpace(d.GetComment()) == "" {
			return false
		}
		if d.FinalOfferId != nil && (!validID(*d.FinalOfferId) || d.Result != pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED || d.Action != pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE) {
			return false
		}
		ids[d.DecisionId] = true
	}
	return true
}

func validRevision(r *pb.CounterofferRevision, b *pb.CounterofferRouted) bool {
	if r == nil || r.ApplicationId != b.ApplicationId || r.CaseId != b.CaseId || r.PartnerId != b.PartnerId || r.ProposalVersion < 1 || r.Status < 1 || r.Status > 6 || r.CreatedAt == nil || r.ExpiresAt == nil || r.CreatedAt.CheckValid() != nil || r.ExpiresAt.CheckValid() != nil || !r.ExpiresAt.AsTime().After(r.CreatedAt.AsTime()) || r.OriginalTerms == nil || r.ProposedTerms == nil {
		return false
	}
	if r.SourceOfferId != nil && !validID(*r.SourceOfferId) || r.FinalOfferId != nil && (!validID(*r.FinalOfferId) || r.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED) {
		return false
	}
	o, t := r.OriginalTerms, r.ProposedTerms
	return validID(o.ProductId) && o.ProductVersion > 0 && o.TermMonths > 0 && validMoney(o.Amount) && validID(t.ProductId) && t.ProductVersion > 0 && t.TermMonths > 0 && t.RateBps >= 0 && validMoney(t.Amount) && t.CreditTerms != nil
}

func validMoney(m interface {
	GetAmountKopecks() int64
	GetCurrency() string
},
) bool {
	return m.GetAmountKopecks() > 0 && m.GetAmountKopecks() <= 9007199254740991 && m.GetCurrency() == "RUB"
}

func httpRoute(r *pb.CounterofferRoute) (partner.CounterofferRoute, error) {
	v, e := HTTPReview(&pb.CounterofferReview{Route: r})
	return v.Route, e
}

func sameFinancial(a, b partner.CounterofferReview) bool {
	a.Route = b.Route
	return reflect.DeepEqual(a, b)
}

func immutableHistory(a, b partner.CounterofferReview) bool {
	if a.Current.NegotiationId != b.Current.NegotiationId {
		return false
	}
	for _, old := range a.Revisions {
		found := false
		for _, r := range b.Revisions {
			if old.ProposalVersion == r.ProposalVersion {
				old.Status = r.Status
				old.FinalOfferId = r.FinalOfferId
				if !reflect.DeepEqual(old, r) {
					return false
				}
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	for _, old := range a.Decisions {
		found := false
		for _, d := range b.Decisions {
			if old.DecisionId == d.DecisionId {
				if old.Result == partner.CounterofferDecisionResultPENDING {
					old.Result = d.Result
					old.FinalOfferId = d.FinalOfferId
				}
				if !reflect.DeepEqual(old, d) {
					return false
				}
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func incomingReview(b *pb.CounterofferRouted, bv int64, negotiation *uuid.UUID, reviewHash []byte, revisionHashes map[string]string) (*partner.CounterofferReview, *uuid.UUID, []byte, error) {
	var incoming *partner.CounterofferReview
	if b.Review != nil {
		v, err := HTTPReview(b.Review)
		if err != nil {
			return nil, negotiation, reviewHash, err
		}
		incoming = &v
		if negotiation != nil && *negotiation != v.Current.NegotiationId {
			return nil, negotiation, reviewHash, errPayload
		}
		id := v.Current.NegotiationId
		negotiation = &id
		for _, revision := range v.Revisions {
			revision.Status = ""
			revision.FinalOfferId = nil
			key := strconv.FormatInt(revision.ProposalVersion, 10)
			raw, err := json.Marshal(revision)
			if err != nil {
				return nil, negotiation, reviewHash, err
			}
			digest := sha256.Sum256(raw)
			fingerprint := hex.EncodeToString(digest[:])
			if old, ok := revisionHashes[key]; ok && old != fingerprint {
				return nil, negotiation, reviewHash, errPayload
			}
			revisionHashes[key] = fingerprint
		}
		fingerprintReview := v
		fingerprintReview.Route = partner.CounterofferRoute{}
		raw, err := json.Marshal(fingerprintReview)
		if err != nil {
			return nil, negotiation, reviewHash, err
		}
		digest := sha256.Sum256(raw)
		if b.ReviewVersion == bv && reviewHash != nil && !bytes.Equal(reviewHash, digest[:]) {
			return nil, negotiation, reviewHash, errPayload
		}
		if b.ReviewVersion >= bv {
			reviewHash = digest[:]
		}
	}
	return incoming, negotiation, reviewHash, nil
}

func updateRoutedReceipts(ctx context.Context, tx pgx.Tx, caseID uuid.UUID, decisions []partner.CounterofferDecision) error {
	var err error

	for _, d := range decisions {
		// Only the routed bank projection advances a local receipt to a final result.
		var previous partner.CounterofferDecision
		err = tx.QueryRow(ctx, "SELECT receipt FROM counteroffer_receipts WHERE case_id=$1 AND decision_id=$2", caseID, d.DecisionId).Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		before, after := previous, d
		before.Result = after.Result
		before.FinalOfferId = after.FinalOfferId
		if !reflect.DeepEqual(before, after) || previous.Result != partner.CounterofferDecisionResultPENDING && !reflect.DeepEqual(previous, d) {
			return errPayload
		}
		if _, err = tx.Exec(ctx, "UPDATE counteroffer_receipts SET receipt=$3 WHERE case_id=$1 AND decision_id=$2", caseID, d.DecisionId, d); err != nil {
			return err
		}
	}
	return nil
}

func checkRouteVersion(incoming *pb.CounterofferRoute, stored *partner.CounterofferRoute, version int64) error {
	if incoming.Version == version && stored != nil {
		incoming, err := httpRoute(incoming)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(*stored, incoming) {
			return errPayload
		}
	}
	return nil
}
