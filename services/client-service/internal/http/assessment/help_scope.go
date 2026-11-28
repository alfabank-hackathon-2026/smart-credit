package assessmenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func (h *Handler) scopedFacts(ctx context.Context, id, org uuid.UUID, s assistanthelp.HelpScope, v *assistanthelp.View) error {
	if s.Workflow || s.Requirements {
		if h.loadApplication == nil {
			return errors.New("missing help application loader")
		}
		app, err := h.loadApplication(ctx, org, id, s.Requirements, s.Workflow)
		if err != nil {
			return err
		}
		if err = applyApplication(ctx, app, v.Version, nil, v); err != nil {
			return err
		}
		if !s.Workflow {
			v.Interface, v.DraftBlocker = nil, nil
		}
	}
	if s.List && s.Financial {
		var raw []byte
		err := h.db.QueryRow(ctx, `SELECT `+assistanthelp.FinancialPickerSQL+`
 FROM (SELECT public_assessment AS result,jsonb_typeof(assessment_input->'preferences')='object' AS has_preferences FROM applications WHERE id=$1 AND org_id=$2) src`, id, org, s.FinancialTask).Scan(&raw)
		if err != nil {
			return err
		}
		return v.SetFinancialPicker(raw, pb.Audience_AUDIENCE_CLIENT)
	}

	if s.Financial || s.Coverage || s.Decision {
		var raw, prefs []byte
		err := h.db.QueryRow(ctx, `SELECT CASE WHEN $5 THEN `+assistanthelp.FinancialSQL+` END,
 CASE WHEN $6 THEN a.assessment_input->'preferences' END,
 CASE WHEN $7 THEN COALESCE(a.public_reason,'') ELSE '' END
 FROM applications a CROSS JOIN LATERAL (SELECT a.public_assessment AS result,false AS include_internal) src
 WHERE a.id=$1 AND a.org_id=$2 AND a.version=$8`,
			id, org, s.FinancialTask, s.TargetIDs, s.Financial, s.NeedsPurchase(), s.Decision, v.Version).Scan(&raw, &prefs, &v.Reason)
		if err != nil {
			return err
		}
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &v.Public); err != nil {
				return err
			}
		}
		if len(prefs) > 0 {
			if err = json.Unmarshal(prefs, &v.Preferences); err != nil {
				return err
			}
		}
	}
	if !s.NeedsOffer() || v.Status != "OFFER_AVAILABLE" && v.Status != "FORMALIZING" {
		return nil
	}
	var offer pb.OfferContext
	var expiry time.Time
	err := h.db.QueryRow(ctx, `SELECT o.id::text,o.product_name,o.amount_kopecks,o.term_months,o.rate_bps,o.expires_at,COALESCE(o.credit_terms->>'financing_mode','SINGLE')
 FROM offers o JOIN applications a ON a.id=o.application_id WHERE a.id=$1 AND a.org_id=$2 AND (o.is_active OR a.status='FORMALIZING') ORDER BY o.received_at DESC,o.id DESC LIMIT 1`, id, org).Scan(&offer.Id, &offer.ProductName, &offer.AmountKopecks, &offer.TermMonths, &offer.RateBps, &expiry, &offer.FinancingMode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	offer.ExpiresAt = timestamppb.New(expiry)
	v.Offer = &offer
	return nil
}
