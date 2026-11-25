package outboxworker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func relayConfig() config.OutboxConfig {
	return config.OutboxConfig{
		PollInterval: time.Millisecond, OperationTimeout: time.Second,
		FinishTimeout: time.Second, LeaseDuration: 30 * time.Second, RetryDelay: 2 * time.Second,
	}
}

func TestRelayRunOnce(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		worked   bool
		calls    []string
	}{
		{"success", true, []string{"claim", "publish", "mark"}},
		{"empty", false, []string{"claim"}},
		{"claim error", false, []string{"claim"}},
		{"publish error", true, []string{"claim", "publish", "release"}},
		{"mark error", true, []string{"claim", "publish", "mark", "release"}},
		{"lease lost", true, []string{"claim", "publish", "mark"}},
		{"release error", true, []string{"claim", "publish", "release"}},
		{"cancel after ack", true, []string{"claim", "publish", "mark"}},
		{"cancel during publish", true, []string{"claim", "publish", "release"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			worker, ctx, calls, failure, releaseFailure := workerFixture(t, tc.scenario)
			worked, err := worker.RunOnce(ctx)
			if worked != tc.worked || !reflect.DeepEqual(*calls, tc.calls) {
				t.Fatalf("worked=%v calls=%v err=%v", worked, *calls, err)
			}
			switch tc.scenario {
			case "success", "empty", "cancel after ack":
				if err != nil {
					t.Fatal(err)
				}
			case "lease lost":
				if !errors.Is(err, ErrLeaseLost) {
					t.Fatalf("err=%v", err)
				}
			case "cancel during publish":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err=%v", err)
				}
			default:
				if !errors.Is(err, failure) {
					t.Fatalf("err=%v", err)
				}
			}
			if tc.scenario == "release error" && !errors.Is(err, releaseFailure) {
				t.Fatalf("lost release error: %v", err)
			}
		})
	}
}

func workerFixture(t *testing.T, scenario string) (*Worker, context.Context, *[]string, error, error) {
	t.Helper()
	cfg := relayConfig()
	event := model.OutboxEvent{ID: uuid.New(), AggregateID: uuid.New(), Topic: "agent.events", Payload: []byte("protobuf"), Attempts: 1}
	failure, releaseFailure := errors.New("temporary failure"), errors.New("release failure")
	var calls []string
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	checkFinish := func(ctx context.Context) {
		t.Helper()
		if ctx.Err() != nil {
			t.Fatal("cleanup inherited cancellation")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("cleanup has no deadline")
		}
	}
	store := &StoreMock{
		ClaimNextFunc: func(ctx context.Context, lease time.Duration) (model.OutboxEvent, bool, error) {
			calls = append(calls, "claim")
			if _, ok := ctx.Deadline(); !ok || lease != cfg.LeaseDuration {
				t.Fatal("missing claim deadline or lease")
			}
			if scenario == "claim error" {
				return model.OutboxEvent{}, false, failure
			}
			return event, scenario != "empty", nil
		},
		MarkPublishedFunc: func(ctx context.Context, got model.OutboxEvent) (bool, error) {
			checkFinish(ctx)
			calls = append(calls, "mark")
			if !reflect.DeepEqual(got, event) {
				t.Fatal("acknowledged a different event")
			}
			if scenario == "mark error" {
				return false, failure
			}
			return scenario != "lease lost", nil
		},
		ReleaseFunc: func(ctx context.Context, got model.OutboxEvent, delay time.Duration) error {
			checkFinish(ctx)
			calls = append(calls, "release")
			if got.ID != event.ID || got.Attempts != event.Attempts || delay != cfg.RetryDelay {
				t.Fatal("wrong release")
			}
			if scenario == "release error" {
				return releaseFailure
			}
			return nil
		},
	}
	publisher := &PublisherMock{PublishFunc: func(publishCtx context.Context, got model.OutboxEvent) error {
		calls = append(calls, "publish")
		if !reflect.DeepEqual(got, event) {
			t.Fatal("changed event before publication")
		}
		switch scenario {
		case "publish error", "release error":
			return failure
		case "cancel after ack":
			cancel()
		case "cancel during publish":
			cancel()
			return ctx.Err()
		}
		if _, ok := publishCtx.Deadline(); !ok {
			t.Fatal("publication has no deadline")
		}
		return nil
	}}
	return New(store, publisher, cfg), ctx, &calls, failure, releaseFailure
}

func TestRelayRunDrainsAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	store := &StoreMock{
		ClaimNextFunc: func(context.Context, time.Duration) (model.OutboxEvent, bool, error) {
			calls++
			if calls == 1 {
				return model.OutboxEvent{ID: uuid.New()}, true, nil
			}
			cancel()
			return model.OutboxEvent{}, false, nil
		},
		MarkPublishedFunc: func(context.Context, model.OutboxEvent) (bool, error) { return true, nil },
	}
	publisher := &PublisherMock{PublishFunc: func(context.Context, model.OutboxEvent) error { return nil }}
	cfg := relayConfig()
	cfg.PollInterval = time.Hour
	New(store, publisher, cfg).Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if calls != 2 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestRelayCancellationReleasesWithBoundedContext(t *testing.T) {
	cfg := relayConfig()
	cfg.OperationTimeout = time.Millisecond
	released := false
	store := &StoreMock{
		ClaimNextFunc: func(context.Context, time.Duration) (model.OutboxEvent, bool, error) {
			return model.OutboxEvent{ID: uuid.New()}, true, nil
		},
		ReleaseFunc: func(ctx context.Context, _ model.OutboxEvent, _ time.Duration) error {
			if ctx.Err() != nil {
				t.Fatal("release canceled")
			}
			released = true
			return nil
		},
	}
	publisher := &PublisherMock{PublishFunc: func(ctx context.Context, _ model.OutboxEvent) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	worked, err := New(store, publisher, cfg).RunOnce(t.Context())
	if !worked || !released || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("worked=%v released=%v err=%v", worked, released, err)
	}
}

func TestRelayDoesNotRunAfterShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	New(&StoreMock{}, &PublisherMock{}, relayConfig()).Run(ctx, nil)
}
