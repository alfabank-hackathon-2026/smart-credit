package publicstate

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
)

func TestTermsNegotiationContainsOnlyNeutralWaitingState(t *testing.T) {
	id, app, at := uuid.New(), uuid.New(), time.Now().UTC()
	body, err := TermsNegotiation(id, app, 7, at)
	if err != nil {
		t.Fatal(err)
	}
	var e eventspb.Event
	if err := proto.Unmarshal(body, &e); err != nil {
		t.Fatal(err)
	}
	if e.EventId != id.String() || e.AggregateId != app.String() || e.AggregateVersion != 7 || !e.OccurredAt.AsTime().Equal(at) {
		t.Fatalf("incorrect envelope: %v", &e)
	}
	want := &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION, StageLabel: "Условия согласовываются"}
	if !proto.Equal(e.GetApplicationPublicStatePublished(), want) {
		t.Fatalf("waiting snapshot leaked additional data: %v", e.GetApplicationPublicStatePublished())
	}
}
