package activationworker

import (
	"context"
	"log/slog"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
)

type Worker struct {
	runner           Runner
	pollInterval     time.Duration
	operationTimeout time.Duration
}

func New(runner Runner, pollInterval, operationTimeout time.Duration) *Worker {
	return &Worker{runner: runner, pollInterval: pollInterval, operationTimeout: operationTimeout}
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		operationCtx, cancel := context.WithTimeout(ctx, w.operationTimeout)
		worked, err := telemetry.Work(operationCtx, logger, "agent.activation", w.runner.RunOnce)
		cancel()
		if worked && err == nil {
			continue
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
