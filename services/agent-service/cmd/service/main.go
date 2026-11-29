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
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/container"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/httpserver"
)

func main() {
	logger, stopTelemetry, err := telemetry.Start("agent-service")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)

	err = run(ctx, logger)
	stop()
	if err != nil {
		logger.Error("agent-service stopped with error", "error", err)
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

	dependencies, err := container.New(ctx, cfg)
	if err != nil {
		return fmt.Errorf("create container: %w", err)
	}
	defer dependencies.Close()
	unregisterPool := telemetry.ObservePool(dependencies.DB)
	defer unregisterPool()
	unregisterDatabase := telemetry.ObserveDatabase(dependencies.DB, false)
	defer unregisterDatabase()

	server := httpserver.New(httpserver.Config{
		Address:           cfg.HTTP.Address,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
		MaxHeaderBytes:    cfg.HTTP.MaxHeaderBytes,
	}, dependencies.HTTPHandler)
	serverErrors := make(chan error, 1)
	workerCtx, stopWorkers := context.WithCancel(ctx)
	defer stopWorkers()
	var workers sync.WaitGroup
	go func() {
		serverErrors <- server.Run()
	}()

	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.Dispatch.Run(workerCtx, logger)
	}()

	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.Expiration.Run(workerCtx, logger)
	}()

	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.ClientAssistance.Run(workerCtx, logger)
	}()

	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.Outbox.Run(workerCtx, logger)
	}()

	workers.Add(1)
	go func() {
		defer workers.Done()
		dependencies.Activation.Run(workerCtx, logger)
	}()

	workers.Add(1)
	go func() { defer workers.Done(); dependencies.PartnerEvents.Run(workerCtx, logger) }()

	workers.Add(1)
	go func() { defer workers.Done(); dependencies.Partner.Run(workerCtx, logger) }()
	workers.Add(1)
	go func() { defer workers.Done(); dependencies.Counteroffer.Run(workerCtx, logger) }()
	logger.Info("agent-service started", "address", cfg.HTTP.Address)

	select {
	case err := <-serverErrors:
		stopWorkers()
		workers.Wait()
		return err
	case <-ctx.Done():
		logger.Info("agent-service shutdown started")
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

	logger.Info("agent-service stopped")
	return nil
}
