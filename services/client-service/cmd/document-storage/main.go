package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/ilyakaznacheev/cleanenv"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentmigration"
)

func run() error {
	if len(os.Args) != 2 || (os.Args[1] != "init" && os.Args[1] != "migrate") {
		return fmt.Errorf("usage: document-storage init|migrate; migrate requires CLIENT_DATABASE_URL and CLIENT_DOCUMENT_STORAGE_PATH")
	}
	var cfg storage.Config
	if err := cleanenv.ReadEnv(&cfg); err != nil {
		return err
	}
	store, err := storage.New(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := store.EnsurePrivate(ctx); err != nil {
		return err
	}
	if os.Args[1] == "init" {
		fmt.Println("Private document bucket is ready")
		return nil
	}
	directory := os.Getenv("CLIENT_DOCUMENT_STORAGE_PATH")
	if directory == "" || os.Getenv("CLIENT_DATABASE_URL") == "" {
		return fmt.Errorf("migration requires CLIENT_DOCUMENT_STORAGE_PATH and CLIENT_DATABASE_URL")
	}
	db, err := pgxpool.New(ctx, os.Getenv("CLIENT_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	count := 0
	for {
		moved, err := documentmigration.One(ctx, db, store, directory)
		if err != nil {
			return err
		}
		if !moved {
			break
		}
		count++
	}
	fmt.Printf("Verified and migrated %d documents; original files retained\n", count)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
