package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

const (
	reviewCurrency     = "RUB"
	availabilityMaxAge = time.Minute
)

func validReviewID(s string) bool { id, e := uuid.Parse(s); return e == nil && id != uuid.Nil }
func noUnknown(m protoreflect.Message) bool {
	if len(m.GetUnknown()) != 0 {
		return false
	}
	ok := true
	m.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if f.Message() != nil {
			if f.IsList() {
				l := v.List()
				for i := 0; i < l.Len(); i++ {
					ok = ok && noUnknown(l.Get(i).Message())
				}
			} else {
				ok = noUnknown(v.Message())
			}
		}
		return ok
	})
	return ok
}

func validReviewSnapshot(v *pb.CounterofferReview) bool {
	if v == nil || v.Version < 1 || v.Current == nil || len(v.Revisions) == 0 || !noUnknown(v.ProtoReflect()) {
		return false
	}
	c := v.Current
	seen := map[int64]bool{}
	current := false
	for _, r := range v.Revisions {
		if !validReviewRevision(r, c) || seen[r.ProposalVersion] {
			return false
		}
		seen[r.ProposalVersion] = true
		if r.ProposalVersion == c.ProposalVersion {
			current = proto.Equal(r, c)
		}
	}
	decisions := map[string]bool{}
	for _, d := range v.Decisions {
		if !validReviewDecision(d, c, seen) || decisions[d.DecisionId] {
			return false
		}
		decisions[d.DecisionId] = true
	}
	return current
}

func validReviewRevision(r, c *pb.CounterofferRevision) bool {
	if r == nil || r.NegotiationId != c.NegotiationId || r.ApplicationId != c.ApplicationId || r.CaseId != c.CaseId || r.PartnerId != c.PartnerId || r.ProposalVersion < 1 || r.ProposalVersion > c.ProposalVersion {
		return false
	}
	for _, id := range []string{r.NegotiationId, r.ApplicationId, r.CaseId, r.PartnerId} {
		if !validReviewID(id) {
			return false
		}
	}
	if r.Status < 1 || r.Status > 6 || r.CreatedAt == nil || r.CreatedAt.CheckValid() != nil || r.ExpiresAt == nil || r.ExpiresAt.CheckValid() != nil {
		return false
	}
	if r.SourceOfferId != nil && !validReviewID(*r.SourceOfferId) {
		return false
	}
	if r.Status == pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED {
		if !validReviewID(r.GetFinalOfferId()) {
			return false
		}
	} else if r.FinalOfferId != nil {
		return false
	}
	return validOriginalReviewTerms(r.OriginalTerms) && validProposedReviewTerms(r.ProposedTerms)
}

func validOriginalReviewTerms(o *pb.CounterofferOriginalTerms) bool {
	if o == nil || !validReviewID(o.ProductId) || o.ProductVersion < 1 || o.ProductName == "" || o.Amount == nil || o.Amount.Currency != reviewCurrency || o.Amount.AmountKopecks < 1 || o.Amount.AmountKopecks > 9007199254740991 || o.TermMonths < 1 || o.FinancingMode < 0 || o.FinancingMode > 2 {
		return false
	}
	for _, kind := range o.SecurityKinds {
		if kind < 1 || kind > 2 {
			return false
		}
	}
	return true
}

func validProposedReviewTerms(t *pb.CounterofferTerms) bool {
	return t != nil && validReviewID(t.ProductId) && t.ProductVersion > 0 && t.ProductName != "" && t.Amount != nil && t.Amount.Currency == reviewCurrency && t.Amount.AmountKopecks > 0 && t.Amount.AmountKopecks <= 9007199254740991 && t.TermMonths > 0 && t.RateBps >= 0 && validReviewCreditTerms(t.CreditTerms)
}

// Validate the transport shape only. Historical terms and credit lines may
// omit a schedule; financial applicability remains exclusively with the bank.
func validReviewCreditTerms(t *commonpb.CreditTerms) bool {
	if t == nil || t.FinancingMode < 1 || t.FinancingMode > 2 || t.RepaymentMethod != commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED || t.InterestDayCount != commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED {
		return false
	}
	for _, day := range []*string{t.ScheduleDate, t.DrawdownDeadline} {
		if day != nil {
			if _, err := time.Parse(time.DateOnly, *day); err != nil {
				return false
			}
		}
	}
	if t.FinancingMode == commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE && t.DrawdownDeadline == nil {
		return false
	}
	if t.PaymentLimitKopecks != nil && (*t.PaymentLimitKopecks < 1 || *t.PaymentLimitKopecks > 9007199254740991) {
		return false
	}
	for _, r := range t.SecurityRequirements {
		if r == nil || r.Kind < 1 || r.Kind > 2 || strings.TrimSpace(r.Description) == "" {
			return false
		}
		if r.CoverageAmount != nil && (r.CoverageAmount.Currency != reviewCurrency || r.CoverageAmount.AmountKopecks < 0) {
			return false
		}
	}
	for _, p := range t.PaymentSchedule {
		if p == nil {
			return false
		}
		if _, err := time.Parse(time.DateOnly, p.DueDate); err != nil {
			return false
		}
	}
	return true
}

func validReviewDecision(d *pb.CounterofferDecision, c *pb.CounterofferRevision, versions map[int64]bool) bool {
	if d == nil || !validReviewID(d.DecisionId) || !validReviewID(d.AgentId) || d.NegotiationId != c.NegotiationId || !versions[d.ProposalVersion] || d.DecidedAt == nil || d.DecidedAt.CheckValid() != nil || d.Result < 1 || d.Result > 6 {
		return false
	}
	comment := d.GetComment()
	if strings.ContainsRune(comment, 0) || len([]rune(comment)) > 1000 || d.Comment != nil && comment == "" {
		return false
	}
	if d.Action != pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE && d.Action != pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES && d.Action != pb.CounterofferAction_COUNTEROFFER_ACTION_DECLINE {
		return false
	}
	if d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_REQUEST_CHANGES && strings.TrimSpace(comment) == "" {
		return false
	}
	return d.FinalOfferId == nil || validReviewID(*d.FinalOfferId) && d.Result == pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED && d.Action == pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE
}

func immutableRevision(r *pb.CounterofferRevision) *pb.CounterofferRevision {
	c := proto.Clone(r).(*pb.CounterofferRevision)
	c.Status = 0
	c.FinalOfferId = nil
	return c
}

func reviewProgress(old, next *pb.CounterofferReview) bool {
	if old == nil {
		return true
	}
	if next.Current.NegotiationId != old.Current.NegotiationId || next.Current.ProposalVersion < old.Current.ProposalVersion {
		return false
	}
	revisions := map[int64]*pb.CounterofferRevision{}
	for _, r := range next.Revisions {
		revisions[r.ProposalVersion] = r
	}
	for _, r := range old.Revisions {
		n := revisions[r.ProposalVersion]
		if n == nil || !proto.Equal(immutableRevision(r), immutableRevision(n)) {
			return false
		}
		if r.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT && n.Status != r.Status && n.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_SUPERSEDED && (r.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_CHANGES_REQUESTED || n.Status != pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED) {
			return false
		}
		if r.FinalOfferId != nil && r.GetFinalOfferId() != n.GetFinalOfferId() {
			return false
		}
	}
	decisions := map[string]*pb.CounterofferDecision{}
	for _, d := range next.Decisions {
		decisions[d.DecisionId] = d
	}
	for _, d := range old.Decisions {
		n := decisions[d.DecisionId]
		if n == nil {
			return false
		}
		base := proto.Clone(n).(*pb.CounterofferDecision)
		base.Result = d.Result
		base.FinalOfferId = d.FinalOfferId
		if !proto.Equal(base, d) {
			return false
		}
		if d.Result != pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING && !proto.Equal(d, n) {
			return false
		}
	}
	return true
}

func validReviewAvailability(a *pb.CounterofferAvailabilityChanged) bool {
	return a != nil && validReviewID(a.ApplicationId) && validReviewID(a.CaseId) && validReviewID(a.PartnerId) && a.AccessRevision >= 0 && a.Version > 0 && a.CheckedAt != nil && a.CheckedAt.CheckValid() == nil && (a.AssignedAgentId == nil || validReviewID(*a.AssignedAgentId)) && (a.Available && a.AssignedAgentId != nil && a.BlockReason == 0 || !a.Available && a.BlockReason >= 1 && a.BlockReason <= 4) && noUnknown(a.ProtoReflect())
}

func sameAvailability(a, b *pb.CounterofferAvailabilityChanged) bool {
	x := proto.Clone(a).(*pb.CounterofferAvailabilityChanged)
	y := proto.Clone(b).(*pb.CounterofferAvailabilityChanged)
	x.CheckedAt = nil
	y.CheckedAt = nil
	return proto.Equal(x, y)
}

func (s *Service) HandleCounteroffer(ctx context.Context, e *pb.PartnerEvent) error {
	topic := ""
	caseID, partner := "", ""
	if b := e.GetCounterofferStatePublished(); b != nil {
		if !validReviewSnapshot(b.Review) {
			return invalid
		}
		topic = ReviewBank
		caseID = b.Review.Current.CaseId
		partner = b.Review.Current.PartnerId
		if b.Review.Current.ApplicationId != e.AggregateId {
			return invalid
		}
	} else if a := e.GetCounterofferAvailabilityChanged(); a != nil {
		if !validReviewAvailability(a) || a.ApplicationId != e.AggregateId {
			return invalid
		}
		topic = ReviewAgent
		caseID = a.CaseId
		partner = a.PartnerId
	} else {
		return nil
	}
	if !validReviewID(e.EventId) || !validReviewID(e.AggregateId) || e.AggregateVersion < 1 || e.OccurredAt == nil || e.OccurredAt.CheckValid() != nil || strings.TrimSpace(e.CorrelationId) == "" || !noUnknown(e.ProtoReflect()) {
		return invalid
	}
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(e)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return applyCounterofferTx(ctx, tx, e, uuid.MustParse(caseID), partner, topic, hash[:])
	})
}

// Ignore an expired availability only if neither the linked case nor its inbox entry exists.
func handleUnlinkedAvailability(ctx context.Context, tx pgx.Tx, caseID uuid.UUID, e *pb.PartnerEvent) error {
	var obsolete bool
	expiresAt := e.GetCounterofferAvailabilityChanged().CheckedAt.AsTime().Add(availabilityMaxAge)
	err := tx.QueryRow(ctx, `SELECT clock_timestamp() > $3::timestamptz
		AND NOT EXISTS (SELECT 1 FROM partner_applications WHERE case_id=$1 OR application_id=$2)
		AND NOT EXISTS (SELECT 1 FROM client_counteroffer_inbox WHERE event_id=$4)`,
		caseID, e.AggregateId, expiresAt, e.EventId).Scan(&obsolete)
	if err != nil {
		return err
	}
	if !obsolete {
		return pgx.ErrNoRows
	}
	return nil
}

func applyCounterofferTx(ctx context.Context, tx pgx.Tx, e *pb.PartnerEvent, caseID uuid.UUID, partner, topic string, hash []byte) error {
	a, err := reviewAccess(ctx, tx, caseID)
	if err != nil {
		if e.GetCounterofferAvailabilityChanged() != nil && errors.Is(err, pgx.ErrNoRows) {
			return handleUnlinkedAvailability(ctx, tx, caseID, e)
		}
		return err
	}
	if a.ApplicationId.String() != e.AggregateId || a.PartnerId.String() != partner {
		return invalid
	}
	var oldHash []byte
	err = tx.QueryRow(ctx, `SELECT payload_hash FROM client_counteroffer_inbox WHERE event_id=$1`, e.EventId).Scan(&oldHash)
	if err == nil {
		if !bytes.Equal(hash, oldHash) {
			return reviewKey
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO client_counteroffer_reviews(application_id) VALUES($1) ON CONFLICT DO NOTHING`, a.ApplicationId)
	if err != nil {
		return err
	}
	var bankTransport, agentTransport int64
	if err = tx.QueryRow(ctx, `SELECT bank_transport,agent_transport FROM client_counteroffer_reviews WHERE application_id=$1`, a.ApplicationId).Scan(&bankTransport, &agentTransport); err != nil {
		return err
	}
	if b := e.GetCounterofferStatePublished(); b != nil && e.AggregateVersion > bankTransport {
		old, err := loadReview(ctx, tx, a.ApplicationId)
		if err != nil {
			return err
		}
		v := proto.Clone(b.Review).(*pb.CounterofferReview)
		v.Route = nil
		if old != nil && v.Version == old.Version && !proto.Equal(v, old) {
			return reviewKey
		}
		if old == nil || v.Version > old.Version {
			if !reviewProgress(old, v) {
				return reviewVersion
			}
			raw, err := proto.Marshal(v)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET snapshot=$2,bank_version=$3 WHERE application_id=$1`, a.ApplicationId, raw, v.Version)
			if err != nil {
				return err
			}
			if err = updateReviewResults(ctx, tx, a.CaseId, v); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET bank_transport=$2 WHERE application_id=$1`, a.ApplicationId, e.AggregateVersion)
		if err != nil {
			return err
		}
	}
	if availability := e.GetCounterofferAvailabilityChanged(); availability != nil && e.AggregateVersion > agentTransport {
		if err = saveReviewAvailability(ctx, tx, a.ApplicationId, availability); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET agent_transport=$2 WHERE application_id=$1`, a.ApplicationId, e.AggregateVersion)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO client_counteroffer_inbox(event_id,application_id,topic,transport_version,payload_hash) VALUES($1,$2,$3,$4,$5)`, e.EventId, a.ApplicationId, topic, e.AggregateVersion, hash)
	if err != nil {
		return err
	}
	return publishReviewRoute(ctx, tx, a, false, true)
}

func updateReviewResults(ctx context.Context, tx pgx.Tx, caseID uuid.UUID, v *pb.CounterofferReview) error {
	for _, d := range v.Decisions {
		var raw []byte
		err := tx.QueryRow(ctx, `SELECT receipt FROM client_counteroffer_commands WHERE case_id=$1 AND decision_id=$2`, caseID, d.DecisionId).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		old := new(pb.CounterofferDecision)
		if err = proto.Unmarshal(raw, old); err != nil {
			return err
		}
		x := proto.Clone(d).(*pb.CounterofferDecision)
		x.Result = old.Result
		x.FinalOfferId = old.FinalOfferId
		if !proto.Equal(x, old) {
			return reviewKey
		}
		if old.Result != pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING && !proto.Equal(d, old) {
			return reviewKey
		}
		raw, err = proto.Marshal(d)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE client_counteroffer_commands SET receipt=$3 WHERE case_id=$1 AND decision_id=$2`, caseID, d.DecisionId, raw); err != nil {
			return err
		}
	}
	return nil
}

func saveReviewAvailability(ctx context.Context, tx pgx.Tx, app uuid.UUID, next *pb.CounterofferAvailabilityChanged) error {
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT availability FROM client_counteroffer_reviews WHERE application_id=$1`, app).Scan(&raw); err != nil {
		return err
	}
	if len(raw) > 0 {
		old := new(pb.CounterofferAvailabilityChanged)
		if err := proto.Unmarshal(raw, old); err != nil {
			return err
		}
		if old.Version > next.Version {
			return nil
		}
		if old.Version == next.Version {
			if !sameAvailability(old, next) {
				return reviewKey
			}
			if !next.CheckedAt.AsTime().After(old.CheckedAt.AsTime()) {
				return nil
			}
		}
	}
	raw, err := proto.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET availability=$2,availability_failed=false WHERE application_id=$1`, app, raw)
	return err
}

func publishReviewRoute(ctx context.Context, tx pgx.Tx, a api.CounterofferAccess, unavailable, force bool) error {
	v, err := loadReview(ctx, tx, a.ApplicationId)
	if err != nil || v == nil {
		return err
	}
	var raw, availability, previousFacts []byte
	var failed bool
	if err = tx.QueryRow(ctx, `SELECT route,availability,route_facts,availability_failed FROM client_counteroffer_reviews WHERE application_id=$1`, a.ApplicationId).Scan(&raw, &availability, &previousFacts, &failed); err != nil {
		return err
	}
	next := &pb.CounterofferRoute{Version: 1, Recipient: pb.CounterofferRoute_BLOCKED, BlockReason: pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_ACCESS_CHECK_UNAVAILABLE, CheckedAt: timestamppb.New(a.CheckedAt)}
	av := new(pb.CounterofferAvailabilityChanged)
	if len(availability) > 0 {
		if err = proto.Unmarshal(availability, av); err != nil {
			return err
		}
	}
	if !a.Active {
		next.BlockReason = pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_GRANT_REVOKED
	} else if !unavailable && !failed && av.AccessRevision == a.AccessRevision && av.CheckedAt != nil && !av.CheckedAt.AsTime().After(a.CheckedAt.Add(5*time.Second)) && a.CheckedAt.Sub(av.CheckedAt.AsTime()) <= availabilityMaxAge {
		if av.Available && av.GetAssignedAgentId() == a.AssignedAgentId.String() {
			next.Recipient = pb.CounterofferRoute_ASSIGNED_AGENT
			next.AssignedAgentId = av.AssignedAgentId
			next.BlockReason = 0
		} else if !av.Available {
			next.BlockReason = av.BlockReason
		}
	}
	// Grant/assignment changes advance the route even if the same employee remains.
	factsRaw, _ := jsonReviewFacts(a, av, next)
	old := new(pb.CounterofferRoute)
	if len(raw) > 0 {
		if err = proto.Unmarshal(raw, old); err != nil {
			return err
		}
		if bytes.Equal(previousFacts, factsRaw) {
			next = old
			if !force {
				return nil
			}
		} else {
			next.Version = old.Version + 1
		}
	}
	routeRaw, err := proto.Marshal(next)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET route=$2,route_facts=$3 WHERE application_id=$1`, a.ApplicationId, routeRaw, factsRaw); err != nil {
		return err
	}
	msg := &pb.CounterofferRouted{ApplicationId: a.ApplicationId.String(), CaseId: a.CaseId.String(), PartnerId: a.PartnerId.String(), ProposalVersion: v.Current.ProposalVersion, ReviewVersion: v.Version, Route: next}
	if next.Recipient == pb.CounterofferRoute_ASSIGNED_AGENT {
		v.Route = next
		msg.Review = v
	}
	return partnerstream.Enqueue(ctx, tx, reviewRoute, &pb.PartnerEvent{AggregateId: a.ApplicationId.String(), Payload: &pb.PartnerEvent_CounterofferRouted{CounterofferRouted: msg}})
}
