package settlement

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

func BorrowerKey(inn string) string {
	h := sha256.Sum256([]byte("smartcredit:legal-entity:v1:" + inn))
	return hex.EncodeToString(h[:])
}

// CaptureApplication binds a formal submission to the same borrower as its early dossier.
func CaptureApplication(ctx context.Context, q transaction.Queryer, app, org uuid.UUID, a *partnerpb.Attribution, inn string) error {
	if err := lockApplication(ctx, q, app); err != nil {
		return err
	}
	if a == nil {
		var attributed bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bank_partner_attributions WHERE application_id=$1)`, app).Scan(&attributed); err != nil {
			return err
		}
		if attributed {
			return errors.New("confirmed application lost partner attribution")
		}
		return nil
	}
	return captureScoped(ctx, q, app, org, a, inn)
}

// CaptureIntake allows both legitimate arrival orders without converting an existing direct case.
func CaptureIntake(ctx context.Context, q transaction.Queryer, app, org uuid.UUID, a *partnerpb.Attribution, inn string) error {
	if err := lockApplication(ctx, q, app); err != nil {
		return err
	}
	var conflict bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cases WHERE id=$1 AND (org_id<>$2 OR partner_attribution IS NULL))`, app, org).Scan(&conflict); err != nil {
		return err
	}
	if conflict {
		return errors.New("intake conflicts with submitted case")
	}
	return captureScoped(ctx, q, app, org, a, inn)
}

func lockApplication(ctx context.Context, q transaction.Queryer, app uuid.UUID) error {
	_, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,43))`, app.String())
	return err
}

func captureScoped(ctx context.Context, q transaction.Queryer, app, org uuid.UUID, a *partnerpb.Attribution, inn string) error {
	if a.GetApplicationId() != app.String() || org == uuid.Nil {
		return errors.New("invalid partner application scope")
	}
	if err := Capture(ctx, q, a, inn); err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `UPDATE bank_partner_attributions SET org_id=$2 WHERE application_id=$1 AND (org_id IS NULL OR org_id=$2)`, app, org)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("immutable partner organization conflict")
	}
	return err
}

// Capture fixes the bank decision at commercial confirmation, independently of
// subsequent assistance permissions. It must share the application transaction.
func Capture(ctx context.Context, q transaction.Queryer, a *partnerpb.Attribution, inn string) error {
	if a == nil {
		return nil
	}
	if a.Channel != partnerpb.Attribution_AGENT || a.FixedAt == nil || a.FixedAt.CheckValid() != nil || a.FixedAt.AsTime().IsZero() || !regexp.MustCompile(`^[0-9]{10}([0-9]{2})?$`).MatchString(inn) {
		return errors.New("invalid partner attribution")
	}
	for _, id := range []string{a.ApplicationId, a.CaseId, a.PartnerId, a.OriginatingAgentId} {
		v, e := uuid.Parse(id)
		if e != nil || v == uuid.Nil {
			return errors.New("invalid partner attribution identity")
		}
	}
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(a)
	if err != nil {
		return err
	}
	key := BorrowerKey(inn)
	if _, err = q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,42))`, key); err != nil {
		return err
	}
	var old []byte
	var storedKey string
	err = q.QueryRow(ctx, `SELECT attribution,borrower_key FROM bank_partner_attributions WHERE application_id=$1`, a.ApplicationId).Scan(&old, &storedKey)
	if err == nil {
		var stored partnerpb.Attribution
		if e := protojson.Unmarshal(old, &stored); e != nil {
			return e
		}
		if !proto.Equal(&stored, a) || storedKey != key {
			return errors.New("immutable attribution conflict")
		}
		// Before submission the dossier exists only in the intake queue. Attach the same fact
		// once the formal case becomes visible, without issuing a second qualification.
		_, err = q.Exec(ctx, `UPDATE cases SET partner_attribution=$2::jsonb WHERE id=$1 AND partner_attribution IS NULL`, a.ApplicationId, string(old))
		return err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var existing bool
	err = q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bank_product_history WHERE company_inn=$1 AND opened_at<=$2) OR EXISTS(SELECT 1 FROM loans l JOIN cases c ON c.id=l.application_id WHERE c.company_inn=$1 AND l.created_at<=$2 AND c.id<>$3)`, inn, a.FixedAt.AsTime(), a.ApplicationId).Scan(&existing)
	if err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `INSERT INTO bank_bonus_reservations(borrower_key,application_id,partner_id,fixed_at,eligible) VALUES($1,$2,$3,$4,$5) ON CONFLICT(borrower_key) DO NOTHING`, key, a.ApplicationId, a.PartnerId, a.FixedAt.AsTime(), !existing)
	if err != nil {
		return err
	}
	eligible := !existing && tag.RowsAffected() == 1
	if _, err = q.Exec(ctx, `INSERT INTO bank_partner_attributions(application_id,attribution,borrower_key,eligible) VALUES($1,$2::jsonb,$3,$4)`, a.ApplicationId, string(b), key, eligible); err != nil {
		return err
	}
	if _, err = q.Exec(ctx, `UPDATE cases SET partner_attribution=$2::jsonb WHERE id=$1`, a.ApplicationId, string(b)); err != nil {
		return err
	}
	e := &partnerpb.PartnerEvent{EventId: uuid.NewSHA1(uuid.NameSpaceOID, []byte("bank:acquisition:"+a.ApplicationId)).String(), AggregateId: a.ApplicationId, AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: fmt.Sprint("acquisition:", a.ApplicationId), Payload: &partnerpb.PartnerEvent_AcquisitionQualified{AcquisitionQualified: &partnerpb.AcquisitionQualified{ApplicationId: a.ApplicationId, BorrowerKey: key, EligibleForNewCustomerBonus: eligible, FixedAt: a.FixedAt}}}
	return partnerevents.Enqueue(ctx, q, "partner.settlements.bank", e)
}
