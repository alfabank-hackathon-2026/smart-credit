package receive

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestSubmittedAttributionSurvivesRevokedAssistance(t *testing.T) {
	e := submittedEvent()
	a := &partnerpb.Attribution{CaseId: uuid.NewString(), ApplicationId: e.AggregateId, PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: timestamppb.New(e.OccurredAt.AsTime().Add(-time.Hour)), Channel: partnerpb.Attribution_AGENT}
	e.GetApplicationSubmitted().PartnerAttribution = a
	e.GetApplicationSubmitted().AssistanceContext = nil
	e.GetApplicationSubmitted().DirectSubmission = true
	in, err := parse(e)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(in.PartnerAttribution, a) {
		t.Fatal("commercial origin lost when assistance revoked")
	}
}

func TestMalformedSubmittedAttributionRejected(t *testing.T) {
	for _, field := range []string{"application", "case", "partner", "originator", "channel", "fixed", "future"} {
		t.Run(field, func(t *testing.T) {
			e := submittedEvent()
			a := &partnerpb.Attribution{CaseId: uuid.NewString(), ApplicationId: e.AggregateId, PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: timestamppb.New(e.OccurredAt.AsTime().Add(-time.Minute)), Channel: partnerpb.Attribution_AGENT}
			switch field {
			case "application":
				a.ApplicationId = uuid.NewString()
			case "case":
				a.CaseId = uuid.Nil.String()
			case "partner":
				a.PartnerId = "invalid"
			case "originator":
				a.OriginatingAgentId = ""
			case "channel":
				a.Channel = partnerpb.Attribution_CHANNEL_UNSPECIFIED
			case "fixed":
				a.FixedAt = nil
			case "future":
				a.FixedAt = timestamppb.New(e.OccurredAt.AsTime().Add(time.Minute))
			}
			e.GetApplicationSubmitted().PartnerAttribution = a
			if _, err := parse(e); !errors.Is(err, ErrInvalidEvent) {
				t.Fatalf("bad attribution accepted: %v", err)
			}
		})
	}
}
