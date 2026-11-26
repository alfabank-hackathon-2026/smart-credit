package expirationworker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestWorkerDrainsQueueAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	runner := &RunnerMock{RunOnceFunc: func(ctx context.Context) (bool, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing operation deadline")
		}

		if calls == 1 {
			return true, nil
		}

		cancel()

		return false, nil
	}}

	New(runner, time.Hour, time.Second).Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if calls != 2 {
		t.Fatalf("calls=%d want=2", calls)
	}
}

func TestWorkerOperationTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runner := &RunnerMock{RunOnceFunc: func(ctx context.Context) (bool, error) {
		<-ctx.Done()
		cancel()

		return false, ctx.Err()
	}}

	New(runner, time.Hour, time.Millisecond).Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if len(runner.RunOnceCalls()) != 1 {
		t.Fatal("unexpected operation count")
	}
}

func TestWorkerDoesNotRunAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	runner := &RunnerMock{}
	New(runner, time.Second, time.Second).Run(ctx, nil)
	if len(runner.RunOnceCalls()) != 0 {
		t.Fatal("worker ran after shutdown")
	}
}

func TestWorkerRetriesAfterFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	runner := &RunnerMock{RunOnceFunc: func(context.Context) (bool, error) {
		calls++
		if calls == 1 {
			return true, errors.New("temporary failure")
		}

		cancel()

		return false, nil
	}}

	New(runner, time.Millisecond, time.Second).Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if calls != 2 {
		t.Fatalf("calls=%d want=2", calls)
	}
}
