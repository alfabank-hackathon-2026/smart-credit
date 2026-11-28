package partnerstream

import (
	"context"
	"testing"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestCounterofferTopicsAreIsolated(t *testing.T) {
	cases := []struct {
		topic string
		event *partnerpb.PartnerEvent
	}{
		{"partner.counteroffer.bank", &partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_CounterofferStatePublished{CounterofferStatePublished: &partnerpb.CounterofferStatePublished{}}}},
		{"partner.counteroffer.client", &partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_CounterofferRouted{CounterofferRouted: &partnerpb.CounterofferRouted{}}}},
		{"partner.counteroffer.decisions", &partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_CounterofferDecisionAuthorized{CounterofferDecisionAuthorized: &partnerpb.CounterofferDecisionAuthorized{}}}},
		{"partner.counteroffer.agent", &partnerpb.PartnerEvent{Payload: &partnerpb.PartnerEvent_CounterofferAvailabilityChanged{CounterofferAvailabilityChanged: &partnerpb.CounterofferAvailabilityChanged{}}}},
	}
	for _, tc := range cases {
		t.Run(tc.topic, func(t *testing.T) {
			if got := topicFor(tc.event); got != tc.topic {
				t.Fatalf("topic = %q, want %q", got, tc.topic)
			}
			tc.event.AggregateId = "application"
			for _, wrong := range cases {
				if wrong.topic == tc.topic {
					continue
				}
				// Validation must reject cross-topic routing before touching the database.
				if err := Enqueue(context.Background(), nil, wrong.topic, tc.event); err == nil {
					t.Fatalf("allowed %q on %q", tc.topic, wrong.topic)
				}
			}
		})
	}
}
