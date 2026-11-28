package assessmenthandler

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	caserepo "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/case"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
)

func (h *Handler) authority(ctx context.Context, id uuid.UUID, version int64, v *assistanthelp.View) error {
	c, found, err := caserepo.New(h.db).GetCase(ctx, id)
	if err != nil {
		return err
	}
	if !found || c.Version != version {
		return assistanthelp.ErrExpired
	}
	user, _ := auth.UserID(ctx)
	allowed := []string{}
	for _, action := range getcase.AllowedActions(c, user) {
		allowed = append(allowed, string(action))
	}
	v.Interface = assistanthelp.CommandContext("ANALYST_CASE", nil, allowed, false)
	var raw []byte
	if err = h.db.QueryRow(ctx, `SELECT assessment_input FROM cases WHERE id=$1`, id).Scan(&raw); err != nil {
		return err
	}
	var submission assessment.Submission
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &submission); err != nil {
			return err
		}
	}
	v.RequirementsPlan = c.RequirementsPlan
	if r := c.InfoRequest; r != nil && len(r.Requirements) == 0 {
		v.LegacyRequiredTypes = make([]string, 0, len(r.RequiredDocumentTypes))
		for _, kind := range r.RequiredDocumentTypes {
			v.LegacyRequiredTypes = append(v.LegacyRequiredTypes, string(kind))
		}
	}
	v.Preferences = &submission.Preferences
	if c.InfoRequest != nil {
		v.ActiveRequestIDs = []string{c.InfoRequest.ID.String()}
	}
	for _, d := range c.Documents {
		doc := &pb.DocumentContext{Id: d.ID.String(), DocumentType: d.DocumentType, RequirementId: d.RequirementID, UploadedAt: timestamppb.New(d.UploadedAt), SourceRef: "document:" + d.ID.String(), IsMock: d.IsMock, State: "PROVIDED"}
		if d.CoveragePeriod != nil {
			doc.PeriodFrom = d.CoveragePeriod.From
			doc.PeriodTo = d.CoveragePeriod.To
		}
		v.Documents = append(v.Documents, doc)
	}
	if o := c.Offer; o != nil {
		if o.TermMonths < 1 || o.TermMonths > 120 || o.RateBPS < 0 || o.RateBPS > 10000 {
			return assistanthelp.ErrExpired
		}
		mode := "SINGLE" // Existing offers without credit_terms are legacy single-disbursement loans.
		if o.CreditTerms != nil {
			mode = o.CreditTerms.Mode
		}
		v.Offer = &pb.OfferContext{Id: o.ID.String(), ProductName: o.ProductName, AmountKopecks: o.AmountKopecks, TermMonths: int32(o.TermMonths), RateBps: int32(o.RateBPS), ExpiresAt: timestamppb.New(o.ExpiresAt), FinancingMode: mode}
	}
	return nil
}
