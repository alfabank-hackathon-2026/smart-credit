package publicstate

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
)

// TermsNegotiation publishes only neutral waiting state. Conditions, explanations
// and borrower acceptance actions are deliberately absent from this snapshot.
func TermsNegotiation(eventID, caseID uuid.UUID, version int64, at time.Time) ([]byte, error) {
	return proto.Marshal(&eventspb.Event{
		EventId: eventID.String(), AggregateType: aggregateApplication,
		AggregateId: caseID.String(), AggregateVersion: version,
		OccurredAt: timestamppb.New(at), CorrelationId: caseID.String(),
		Payload: &eventspb.Event_ApplicationPublicStatePublished{ApplicationPublicStatePublished: &eventspb.ApplicationPublicStatePublished{
			Status:     eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION,
			StageLabel: "Условия согласовываются",
		}},
	})
}
