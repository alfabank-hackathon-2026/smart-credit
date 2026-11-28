package publicstate

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
)

type neutralPublishQuery struct {
	t       *testing.T
	payload []byte
	calls   int
}

func (q *neutralPublishQuery) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	q.calls++
	if len(args) != 6 {
		q.t.Fatalf("unexpected outbox args: %d", len(args))
	}
	q.payload = append([]byte(nil), args[3].([]byte)...)
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func (q *neutralPublishQuery) Query(context.Context, string, ...any) (pgx.Rows, error) {
	q.t.Fatal("waiting snapshot must not read security enrichment")
	return nil, nil
}

func (q *neutralPublishQuery) QueryRow(context.Context, string, ...any) pgx.Row {
	q.t.Fatal("waiting snapshot must not read assessment or loan enrichment")
	return nil
}

func TestPublishSanitizesNegotiationAndSkipsEnrichment(t *testing.T) {
	id, app := uuid.New(), uuid.New()
	body, err := TermsNegotiation(id, app, 18, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	var event eventspb.Event
	if err = proto.Unmarshal(body, &event); err != nil {
		t.Fatal(err)
	}
	// Exercise the publishing boundary with contaminated upstream data. The
	// neutral state must survive actual publication, not just helper creation.
	state := event.GetApplicationPublicStatePublished()
	state.ActiveOffer = &commonpb.Offer{OfferId: uuid.NewString(), Explanation: "intermediate conditions"}
	state.AssessmentJson = []byte(`{"private_assessment":"old result"}`)
	state.ActiveInfoRequest = &commonpb.InfoRequest{Message: "private old request"}
	state.RequirementsPlan = &commonpb.RequirementsPlan{}
	loan := uuid.NewString()
	state.LoanId = &loan
	state.Securities = []*commonpb.SecurityItem{{DocumentIds: []string{"private-document"}}}
	state.PublicReason = "old internal reason"
	state.NextAction = "ACCEPT_OFFER"
	body, err = proto.Marshal(&event)
	if err != nil {
		t.Fatal(err)
	}
	q := &neutralPublishQuery{t: t}
	if _, err = Publish(context.Background(), q, id, app.String(), 18, body); err != nil {
		t.Fatal(err)
	}
	if q.calls != 1 {
		t.Fatalf("outbox writes: %d", q.calls)
	}
	var published eventspb.Event
	if err = proto.Unmarshal(q.payload, &published); err != nil {
		t.Fatal(err)
	}
	want := &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION, StageLabel: "Условия согласовываются"}
	if !proto.Equal(published.GetApplicationPublicStatePublished(), want) {
		t.Fatalf("publication exposed stale data: %v", published.GetApplicationPublicStatePublished())
	}
	if published.EventId != id.String() || published.AggregateId != app.String() || published.AggregateVersion != 18 {
		t.Fatalf("publication changed envelope: %v", &published)
	}
}
