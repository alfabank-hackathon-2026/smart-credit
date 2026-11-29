package partnerstream

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/jackc/pgx/v5"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func TestPendingRecordWarnings(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		event := &partnerpb.PartnerEvent{
			EventId: "event-1", AggregateId: "application-1", AggregateVersion: 1,
			Payload: &partnerpb.PartnerEvent_CollectionRequested{CollectionRequested: &partnerpb.CollectionRequested{}},
		}
		body, err := proto.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		record := &kgo.Record{Topic: topicFor(event), Key: []byte(event.AggregateId), Value: body}
		attempts := 0
		w := Worker{handle: func(context.Context, *partnerpb.PartnerEvent) error {
			attempts++
			if attempts == 63 {
				cancel()
				return context.Canceled
			}
			return pgx.ErrNoRows
		}}
		var output bytes.Buffer
		w.processRecord(ctx, slog.New(slog.NewJSONHandler(&output, nil)), record)
		var warnings []int
		for decoder := json.NewDecoder(&output); decoder.More(); {
			var entry struct {
				Level, Operation, Code string
				Attempt                int
			}
			if err := decoder.Decode(&entry); err != nil {
				t.Fatal(err)
			}
			if entry.Level != "WARN" || entry.Operation != "partner.stream.apply" || entry.Code != "ROW_NOT_FOUND" {
				t.Fatalf("unexpected entry: %+v", entry)
			}
			warnings = append(warnings, entry.Attempt)
		}
		if attempts != 63 || !slices.Equal(warnings, []int{1, 61}) {
			t.Fatalf("applied %d times, logged %d warnings at attempts %v", attempts, len(warnings), warnings)
		}
	})
}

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
