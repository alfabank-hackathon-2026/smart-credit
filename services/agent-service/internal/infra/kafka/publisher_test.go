package kafkapublisher

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func TestPublisherPreservesEnvelopeAndKey(t *testing.T) {
	event := model.OutboxEvent{
		ID: uuid.New(), AggregateID: uuid.New(), Topic: topic, AggregateVersion: 3, Attempts: 2,
		Payload: []byte{1, 2, 3, 0, 255}, Traceparent: "00-11111111111111111111111111111111-2222222222222222-01", Tracestate: "vendor=value",
	}
	failure := errors.New("broker unavailable")
	for _, response := range []error{nil, failure} {
		client := &BrokerMock{ProduceSyncFunc: func(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
			if len(records) != 1 {
				t.Fatalf("records=%d", len(records))
			}
			record := records[0]
			if record.Topic != topic || string(record.Key) != event.AggregateID.String() || !bytes.Equal(record.Value, event.Payload) {
				t.Fatalf("changed record: %+v", record)
			}
			headers := map[string]string{}
			for _, header := range record.Headers {
				headers[header.Key] = string(header.Value)
			}
			if len(headers) != 2 || !strings.Contains(headers["traceparent"], "11111111111111111111111111111111") || headers["tracestate"] != event.Tracestate {
				t.Fatalf("headers=%v", headers)
			}
			return kgo.ProduceResults{{Record: record, Err: response}}
		}}
		err := (&Publisher{client: client}).Publish(t.Context(), event)
		if !errors.Is(err, response) {
			t.Fatalf("err=%v want=%v", err, response)
		}
	}
}

func TestPublisherRejectsInvalidEvent(t *testing.T) {
	event := model.OutboxEvent{ID: uuid.New(), AggregateID: uuid.New(), Topic: topic, Payload: []byte("payload")}
	for _, change := range []func(*model.OutboxEvent){
		func(e *model.OutboxEvent) { e.Topic = "client.events" },
		func(e *model.OutboxEvent) { e.ID = uuid.Nil },
		func(e *model.OutboxEvent) { e.AggregateID = uuid.Nil },
		func(e *model.OutboxEvent) { e.Payload = nil },
	} {
		invalid := event
		change(&invalid)
		if err := (&Publisher{client: &BrokerMock{}}).Publish(t.Context(), invalid); err == nil {
			t.Fatal("published an invalid event")
		}
	}
}

func TestPublisherCanStartWithoutKafka(t *testing.T) {
	p, err := New([]string{"127.0.0.1:1"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	err = p.Publish(ctx, model.OutboxEvent{ID: uuid.New(), AggregateID: uuid.New(), Topic: topic, Payload: []byte("payload")})
	if err == nil {
		t.Fatal("unavailable broker acknowledged publication")
	}
}

func TestPublisherConfigurationAndClose(t *testing.T) {
	if _, err := New(nil, time.Second); err == nil {
		t.Fatal("accepted missing brokers")
	}
	if _, err := New([]string{"127.0.0.1:1"}, 0); err == nil {
		t.Fatal("accepted missing timeout")
	}
	closed := false
	p := &Publisher{client: &BrokerMock{CloseFunc: func() { closed = true }}}
	p.Close()
	if !closed {
		t.Fatal("producer not closed")
	}
}
