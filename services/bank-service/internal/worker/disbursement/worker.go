package disbursementworker

import (
	"context"
	"log/slog"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
)

const (
	pollInterval     = time.Second
	operationTimeout = 5 * time.Second
)

type Runner interface {
	RunOnce(context.Context) (bool, error)
}

type Worker struct {
	runner Runner
}

func New(runner Runner) *Worker {
	return &Worker{runner: runner}
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		operationCtx, cancel := context.WithTimeout(ctx, operationTimeout)
		_, err := telemetry.Work(operationCtx, "disbursement", w.runner.RunOnce)
		cancel()
		if err != nil && ctx.Err() == nil {
			logger.Error("demo disbursement worker failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
