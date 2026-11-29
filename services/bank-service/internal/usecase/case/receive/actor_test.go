package receive

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
)

func validAgentActor() *eventspb.CommandActor {
	return &eventspb.CommandActor{Role: "AGENT", UserId: uuid.NewString(), RepresentationId: uuid.NewString(), AssignmentId: uuid.NewString(), GrantId: uuid.NewString(), PartnerId: uuid.NewString()}
}

func TestAgentActorSurvivesAllDelegatedEvents(t *testing.T) {
	for _, kind := range []string{"submit", "info", "accept", "decline"} {
		t.Run(kind, func(t *testing.T) {
			e := submittedEvent()
			a := validAgentActor()
			switch kind {
			case "submit":
				e.GetApplicationSubmitted().Actor = a
			case "info":
				s := e.GetApplicationSubmitted()
				e.Payload = &eventspb.Event_InfoProvided{InfoProvided: &eventspb.InfoProvided{Actor: a, RequestId: uuid.NewString(), Company: s.Company, Form: s.Form, Documents: []*commonpb.DocumentMetadata{}}}
			case "accept":
				e.Payload = &eventspb.Event_OfferAccepted{OfferAccepted: &eventspb.OfferAccepted{Actor: a, OfferId: uuid.NewString()}}
			case "decline":
				e.Payload = &eventspb.Event_OfferDeclined{OfferDeclined: &eventspb.OfferDeclined{Actor: a, OfferId: uuid.NewString()}}
			}
			in, err := parse(e)
			if err != nil || !proto.Equal(in.Actor, a) {
				t.Fatalf("actor lost: %v %v", in.Actor, err)
			}
		})
	}
}

func TestMalformedAgentActorIsRejected(t *testing.T) {
	for _, mutate := range []func(*eventspb.CommandActor){
		func(a *eventspb.CommandActor) { a.Role = "CLIENT" },
		func(a *eventspb.CommandActor) { a.UserId = "" },
		func(a *eventspb.CommandActor) { a.RepresentationId = uuid.Nil.String() },
		func(a *eventspb.CommandActor) { a.AssignmentId = "bad" },
		func(a *eventspb.CommandActor) { a.GrantId = "" },
		func(a *eventspb.CommandActor) { a.PartnerId = "" },
	} {
		e := submittedEvent()
		a := validAgentActor()
		mutate(a)
		e.GetApplicationSubmitted().Actor = a
		if _, err := parse(e); !errors.Is(err, ErrInvalidEvent) {
			t.Fatalf("malformed actor accepted: %v %v", a, err)
		}
	}
}
