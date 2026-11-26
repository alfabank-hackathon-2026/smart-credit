package outboxworker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

var ErrLeaseLost = errors.New("outbox event lease lost")

type Worker struct {
	store     Store
	publisher Publisher
	cfg       config.OutboxConfig
}

func New(store Store, publisher Publisher, cfg config.OutboxConfig) *Worker {
	return &Worker{store: store, publisher: publisher, cfg: cfg}
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}

	for ctx.Err() == nil {
		worked, err := telemetry.Work(ctx, logger, "agent.outbox", w.RunOnce)
		if worked && err == nil {
			continue
		}

		timer := time.NewTimer(w.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (w *Worker) RunOnce(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, w.cfg.OperationTimeout)
	defer cancel()

	event, found, err := w.store.ClaimNext(ctx, w.cfg.LeaseDuration)
	if err != nil || !found {
		return false, err
	}

	if err := w.publisher.Publish(ctx, event); err != nil {
		return true, errors.Join(fmt.Errorf("publish agent outbox event: %w", err), w.release(parent, event))
	}

	// A broker acknowledgement remains valid when the request or shutdown was canceled.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(parent), w.cfg.FinishTimeout)
	defer finishCancel()
	marked, err := w.store.MarkPublished(finishCtx, event)
	if err != nil {
		return true, errors.Join(fmt.Errorf("finish agent outbox event: %w", err), w.release(parent, event))
	}

	if !marked {
		return true, ErrLeaseLost
	}

	return true, nil
}

func (w *Worker) release(parent context.Context, event model.OutboxEvent) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), w.cfg.FinishTimeout)
	defer cancel()

	return w.store.Release(ctx, event, w.cfg.RetryDelay)
}
