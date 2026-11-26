package bankevents

import (
	"context"
	"errors"
	"fmt"

	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/stream"
)

const (
	topic = "bank.events"
)

type Receiver interface {
	Execute(context.Context, *eventspb.Event) (bool, error)
}

func New(brokers []string, group string, receiver Receiver) (*stream.Consumer, error) {
	if receiver == nil {
		return nil, errors.New("bank event receiver required")
	}
	return stream.New(brokers, group, topic, func(ctx context.Context, record *kgo.Record) (string, string, error) {
		if record.Topic != topic {
			return "", "", fmt.Errorf("unexpected Kafka topic %q", record.Topic)
		}
		if len(record.Value) > 1024*1024 {
			return "", "", errors.New("bank event exceeds 1 MiB")
		}
		event := new(eventspb.Event)
		if err := proto.Unmarshal(record.Value, event); err != nil {
			return "", "", fmt.Errorf("decode protobuf event: %w", err)
		}
		if string(record.Key) != event.GetAggregateId() {
			return event.GetEventId(), event.GetAggregateId(), errors.New("kafka key differs from aggregate_id")
		}
		applied, err := receiver.Execute(ctx, event)
		if state := event.GetApplicationPublicStatePublished(); err == nil && applied && state != nil {
			telemetry.ObserveCreditTransition(ctx, state.GetStatus().String())
		}
		return event.GetEventId(), event.GetAggregateId(), err
	})
}
