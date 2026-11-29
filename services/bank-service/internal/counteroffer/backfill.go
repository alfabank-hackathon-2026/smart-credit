package counteroffer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/loanstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/publicstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

// MigrationReadiness must be supplied by the controlled stage-4 migration after
// client writes have been fenced and ACCEPT_PENDING/SIGN_PENDING drained. This
// package cannot inspect client-service state and does not expose an HTTP backfill.
type MigrationReadiness struct {
	ClientProtectionEnabled bool
	ClientCommandsDrained   bool
}

// BackfillOne prepares one locked, explicitly selected legacy offer. It is never
// called by migrations, startup or workers. Caller must own the SQL transaction
// and keep the client migration fence until commit. Replays are harmless.
func BackfillOne(ctx context.Context, q transaction.Queryer, app uuid.UUID, expectedCaseVersion int64, ready MigrationReadiness) (bool, error) {
	if !ready.ClientProtectionEnabled || !ready.ClientCommandsDrained {
		return false, ErrState
	}
	var state string
	var version int64
	var attributed bool
	err := q.QueryRow(ctx, `SELECT status,version,COALESCE(partner_attribution->>'channel'='AGENT',false) FROM cases WHERE id=$1 FOR UPDATE`, app).Scan(&state, &version, &attributed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	if _, err = Load(ctx, q, app); err == nil {
		return false, nil
	} else if !errors.Is(err, ErrNotFound) {
		return false, err
	}
	if !attributed || version != expectedCaseVersion || state != "COUNTER_OFFER" {
		return false, ErrState
	}
	var protected bool
	if err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM offers WHERE case_id=$1 AND status IN('ACCEPTED','SIGNED')) OR EXISTS(SELECT 1 FROM cases WHERE id=$1 AND loan_id IS NOT NULL)`, app).Scan(&protected); err != nil {
		return false, err
	}
	if protected {
		return false, ErrState
	}
	offer := new(commonpb.Offer)
	var expiry time.Time
	var termsRaw []byte
	err = q.QueryRow(ctx, `SELECT id::text,product_id::text,product_version,product_name,amount_kopecks,term_months,rate_bps,explanation,expires_at,credit_terms FROM offers WHERE case_id=$1 AND kind='COUNTER_OFFER' AND status='AVAILABLE'`, app).Scan(&offer.OfferId, &offer.ProductId, &offer.ProductVersion, &offer.ProductName, offerAmount(offer), &offer.TermMonths, &offer.RateBps, &offer.Explanation, &expiry, &termsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrState
	}
	if err != nil {
		return false, err
	}
	terms := new(domain.Terms)
	if err = json.Unmarshal(termsRaw, terms); err != nil {
		return false, err
	}
	// Old financial snapshots lacking a fixed schedule require a fresh bank version.
	if len(terms.PaymentSchedule) == 0 || terms.ScheduleDate == "" {
		return false, ErrState
	}
	offer.CreditTerms, err = loanstate.Terms(*terms)
	if err != nil {
		return false, err
	}
	offer.ExpiresAt = timestamppb.New(expiry)
	view, err := addRevision(ctx, q, app, offer, offer.Explanation, &offer.OfferId, false)
	if err != nil {
		return false, err
	}
	if !time.Now().UTC().Before(expiry) {
		setStatus(view, pb.CounterofferStatus_COUNTEROFFER_STATUS_EXPIRED)
		view.Version++
		if _, err = q.Exec(ctx, "UPDATE offers SET status='EXPIRED' WHERE id=$1", offer.OfferId); err != nil {
			return false, err
		}
		if err = Save(ctx, q, app, view); err != nil {
			return false, err
		}
	}
	if err = Publish(ctx, q, app, view); err != nil {
		return false, err
	}
	if _, err = q.Exec(ctx, `UPDATE cases SET status='AGENT_NEGOTIATION',public_reason=NULL,version=version+1,audit_version=audit_version+1,updated_at=clock_timestamp() WHERE id=$1`, app); err != nil {
		return false, err
	}
	event := uuid.New()
	payload, err := publicstate.TermsNegotiation(event, app, version+1, time.Now().UTC())
	if err != nil {
		return false, err
	}
	if _, err = publicstate.Publish(ctx, q, event, app.String(), version+1, payload); err != nil {
		return false, err
	}
	return true, audit(ctx, q, app, version+1, "COUNTEROFFER_MIGRATED", "", time.Now().UTC())
}

func offerAmount(o *commonpb.Offer) *int64 {
	o.Amount = &commonpb.Money{Currency: "RUB"}
	return &o.Amount.AmountKopecks
}
