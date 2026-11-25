package loanrepository

import (
	"context"
	"encoding/json"
	"errors"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

func (r *Repository) LoadSecurityCase(ctx context.Context, id uuid.UUID) (*servicing.SecurityCase, error) {
	var loanID *uuid.UUID
	e := r.q(ctx).QueryRow(ctx, "SELECT loan_id FROM cases WHERE id=$1", id).Scan(&loanID)
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, domain.NotFound()
	}
	if e != nil {
		return nil, e
	}
	c := &servicing.SecurityCase{ID: id, Documents: map[uuid.UUID]string{}}
	if loanID != nil {
		c.Loan, e = r.Load(ctx, *loanID, true)
		if e != nil {
			return nil, e
		}
	}
	var raw []byte
	var currentLoanID *uuid.UUID
	e = r.q(ctx).QueryRow(ctx, "SELECT org_id,version,documents_snapshot,loan_id FROM cases WHERE id=$1 FOR UPDATE", id).Scan(&c.OrgID, &c.Version, &raw, &currentLoanID)
	if e != nil {
		return nil, e
	}
	if loanID == nil && currentLoanID != nil {
		return nil, domain.Conflict("Кредит создан одновременно с проверкой; повторите команду с актуальной версией")
	}
	var documents []struct {
		ID   uuid.UUID `json:"document_id"`
		Kind string    `json:"document_type"`
	}
	if e = json.Unmarshal(raw, &documents); e != nil {
		return nil, e
	}
	for _, d := range documents {
		c.Documents[d.ID] = d.Kind
	}
	c.Securities, e = r.Securities(ctx, id)
	return c, e
}

func (r *Repository) StoreSecurityReview(ctx context.Context, c *servicing.SecurityCase, item domain.Security, actor uuid.UUID, correlation string) error {
	query, args, e := sql.Update("application_securities").Set("status", item.Status).Set("public_reason", item.PublicReason).Where(sq.Eq{"id": item.ID, "application_id": c.ID}).ToSql()
	if e != nil {
		return e
	}
	if _, e = r.q(ctx).Exec(ctx, query, args...); e != nil {
		return e
	}
	if _, e = r.q(ctx).Exec(ctx, "UPDATE cases SET version=$2,audit_version=audit_version+1,updated_at=now() WHERE id=$1", c.ID, c.Version); e != nil {
		return e
	}
	if _, e = r.q(ctx).Exec(ctx, `INSERT INTO audit_log(id,case_id,case_version,action,actor_type,actor_id,reason,details) VALUES($1,$2,$3,'SECURITY_REVIEWED','ANALYST',$4,$5,jsonb_build_object('security_id',$6::text,'status',$7::text))`, uuid.New(), c.ID, c.Version, actor, item.Status, item.ID, item.Status); e != nil {
		return e
	}
	now, e := r.Now(ctx)
	if e != nil {
		return e
	}
	eventID := uuid.New()
	// Keep the application stage separate from the servicing status.
	var status string
	if e = r.q(ctx).QueryRow(ctx, "SELECT status FROM cases WHERE id=$1", c.ID).Scan(&status); e != nil {
		return e
	}
	payload := publicstate.UnderReview(eventID, c.ID, c.ID, c.Version, now)
	if status == "SIGNING" || status == "OFFER_ACCEPTED" {
		payload, e = publicstate.Signing(eventID, c.ID, c.Version, now)
	}
	if status == domain.StatusDisbursed {
		payload, e = publicstate.Disbursed(eventID, c.ID, c.Version, now)
	}
	var previous []byte
	readErr := r.q(ctx).QueryRow(ctx, `SELECT payload FROM outbox WHERE aggregate_id=$1 AND event_type='ApplicationPublicStatePublished' ORDER BY aggregate_version DESC LIMIT 1`, c.ID.String()).Scan(&previous)
	if readErr != nil && !errors.Is(readErr, pgx.ErrNoRows) {
		return readErr
	}
	if readErr == nil {
		var event eventspb.Event
		if e = proto.Unmarshal(previous, &event); e != nil {
			return e
		}
		event.EventId = eventID.String()
		event.AggregateVersion = c.Version
		event.OccurredAt = timestamppb.New(now)
		event.CorrelationId = correlation
		payload, e = proto.Marshal(&event)
	}
	if e != nil {
		return e
	}
	if _, e = publicstate.Publish(ctx, r.q(ctx), eventID, c.ID.String(), c.Version, payload); e != nil {
		return e
	}
	if c.Loan != nil {
		c.Loan.Loan.Securities = c.Securities
		c.Loan.Loan.Version++
		return r.Save(ctx, c.Loan, "SECURITY_REVIEWED", actor, correlation)
	}
	return nil
}
