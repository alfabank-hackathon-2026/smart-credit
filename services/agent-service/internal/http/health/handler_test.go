package health

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
)

func TestHealthDuringOutage(t *testing.T) {
	h := New(nil, nil, time.Second)
	response, err := h.Health(t.Context(), generated.AgentHealthRequestObject{})

	if _, ok := response.(generated.AgentHealth204Response); !ok || err != nil {
		t.Fatalf("response=%T err=%v", response, err)
	}
}

func TestReadiness(t *testing.T) {
	unavailable := errors.New("unavailable")
	for _, tc := range []struct {
		name      string
		db, kafka error
		ready     bool
	}{
		{"ready", nil, nil, true},
		{"database unavailable", unavailable, nil, false},
		{"consumer blocked", nil, unavailable, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &PingerMock{PingFunc: func(context.Context) error { return tc.db }}
			consumer := &ReadinessMock{ReadyFunc: func(context.Context) error { return tc.kafka }}
			h := New(db, consumer, time.Second)
			response, err := h.Ready(t.Context(), generated.AgentReadyRequestObject{})
			_, ready := response.(generated.AgentReady204Response)

			if err != nil || ready != tc.ready {
				t.Fatalf("response=%T err=%v", response, err)
			}

			if tc.db != nil && len(consumer.ReadyCalls()) != 0 {
				t.Fatal("checked Kafka after database failure")
			}
		})
	}
}
