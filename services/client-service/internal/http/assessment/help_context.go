package assessmenthandler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type applicationLoader func(context.Context, uuid.UUID, uuid.UUID) (model.Application, error)

func (h *Handler) authority(ctx context.Context, id, org uuid.UUID, version int64, raw []byte, v *assistanthelp.View) error {
	if h.loadApplication == nil {
		return nil
	}
	app, err := h.loadApplication(ctx, org, id)
	if err != nil {
		return err
	}
	if app.Version != version {
		return assistanthelp.ErrExpired
	}
	var input assessment.Submission
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &input); err != nil {
			return err
		}
	}
	v.Preferences = &input.Preferences
	fields := []*pb.ScreenField{{Id: "amount", Label: "Сумма кредита"}, {Id: "term", Label: "Срок кредита"}, {Id: "purpose", Label: "Цель кредита"}}
	if app.Form != nil {
		fields[0].Value = fmt.Sprintf("%d,%02d руб.", app.Form.AmountKopecks/100, app.Form.AmountKopecks%100)
		fields[1].Value = fmt.Sprintf("%d мес.", app.Form.TermMonths)
		fields[2].Value = app.Form.PurposeDescription
	}
	v.Interface = assistanthelp.CommandContext("APPLICATION_DETAILS", fields, app.AllowedActions, app.PendingAction != nil)
	if app.InfoRequest != nil {
		v.ActiveRequestIDs = []string{app.InfoRequest.ID.String()}
	}
	for _, d := range app.Documents {
		doc := &pb.DocumentContext{Id: d.ID.String(), DocumentType: d.DocumentType, UploadedAt: timestamppb.New(d.UploadedAt), SourceRef: "document:" + d.ID.String(), IsMock: d.IsMock, State: "PROVIDED"}
		if d.RequirementID != nil {
			doc.RequirementId = *d.RequirementID
		}
		if d.CoverageFrom != nil {
			doc.PeriodFrom = d.CoverageFrom.Format("2006-01-02")
		}
		if d.CoverageTo != nil {
			doc.PeriodTo = d.CoverageTo.Format("2006-01-02")
		}
		v.Documents = append(v.Documents, doc)
	}
	if o := app.Offer; o != nil {
		if o.TermMonths < 1 || o.TermMonths > 120 || o.RateBps < 0 || o.RateBps > 10000 {
			return assistanthelp.ErrExpired
		}
		mode := "SINGLE" // Existing offers without credit_terms are legacy single-disbursement loans.
		if o.CreditTerms != nil {
			mode = string(o.CreditTerms.FinancingMode)
		}
		v.Offer = &pb.OfferContext{Id: o.ID.String(), ProductName: o.ProductName, AmountKopecks: o.AmountKopecks, TermMonths: int32(o.TermMonths), RateBps: int32(o.RateBps), ExpiresAt: timestamppb.New(o.ExpiresAt), FinancingMode: mode}
	}
	return nil
}
