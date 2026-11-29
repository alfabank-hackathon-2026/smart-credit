package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/container"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/infra/httpserver"
)

func main() {
	logger, stopTelemetry, err := telemetry.Start("client-service")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err = run(ctx, logger)
	stop()
	if err != nil {
		logger.Error("client-service stopped with error", "error", err)
		stopTelemetry()
		os.Exit(1)
	}
	stopTelemetry()
}

func run(ctx context.Context, logger *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	dependencies, err := container.New(ctx, cfg, logger)
	if err != nil {
		return fmt.Errorf("create container: %w", err)
	}
	defer dependencies.Close()
	unregisterPool := telemetry.ObservePool(dependencies.DB)
	defer unregisterPool()
	unregisterDatabase := telemetry.ObserveDatabase(dependencies.DB, false)
	defer unregisterDatabase()

	server := httpserver.New(cfg.HTTP, dependencies.HTTPHandler)
	serverErrors := make(chan error, 1)
	go func() { serverErrors <- server.Run() }()
	workerCtx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()
	var workers sync.WaitGroup
	if dependencies.Counteroffer != nil {
		workers.Add(1)
		go func() { defer workers.Done(); dependencies.Counteroffer.RunCounteroffer(workerCtx, logger) }()
	}
	if dependencies.Partner != nil {
		workers.Add(1)
		go func() { defer workers.Done(); dependencies.Partner.Run(workerCtx, logger) }()
	}
	workers.Add(2)
	go func() { defer workers.Done(); dependencies.Outbox.RunAssistance(workerCtx, logger) }()
	go func() { defer workers.Done(); dependencies.AgentEvents.Run(workerCtx, logger) }()
	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.Outbox.Run(workerCtx, logger)
	}()
	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.BankEvents.Run(workerCtx, logger)
	}()
	workers.Add(1)
	go func() { defer workers.Done(); dependencies.DocumentCleanup.Run(workerCtx, logger) }()
	if dependencies.DocumentAnalysis != nil {
		workers.Add(1)
		go func() {
			defer workers.Done()
			dependencies.DocumentAnalysis.Run(workerCtx, logger)
		}()
	}
	logger.Info("client-service started", "address", cfg.HTTP.Address)

	select {
	case err := <-serverErrors:
		stopWorkers()
		workers.Wait()
		return err
	case <-ctx.Done():
		logger.Info("client-service shutdown started")
	}
	stopWorkers()
	workers.Wait()
	shutdownContext, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownContext); err != nil {
		closeErr := server.Close()
		if closeErr != nil {
			return errors.Join(err, closeErr)
		}
		return err
	}
	if err := <-serverErrors; err != nil {
		return err
	}
	logger.Info("client-service stopped")
	return nil
}
