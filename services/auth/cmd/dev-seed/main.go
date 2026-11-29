package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/devseed"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	preparedCredit := flag.Bool("prepared-credit", false, "Provision the named credit scenario clients")
	flag.Parse()
	var credentials devseed.Credentials
	if !*preparedCredit {
		var err error
		credentials, err = devCredentials()
		if err != nil {
			return err
		}
	}
	databaseURL := os.Getenv("AUTH_DATABASE_URL")
	if databaseURL == "" {
		return fmt.Errorf("AUTH_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("invalid AUTH_DATABASE_URL")
	}
	defer db.Close()
	var accounts []devseed.Account
	if *preparedCredit {
		accounts, err = devseed.RunPreparedCredit(ctx, db, os.Getenv("AUTH_PREPARED_PROFILE_PASSWORD"))
	} else {
		accounts, err = devseed.Run(ctx, db, credentials)
	}
	if err != nil {
		return err
	}
	for _, account := range accounts {
		fmt.Printf("%s %s %s\n", account.Role, account.Email, account.ID)
	}
	return nil
}

func devCredentials() (devseed.Credentials, error) {
	reset := os.Getenv("AUTH_DEV_SEED_RESET_PASSWORDS")
	if reset != "" && reset != "1" {
		return devseed.Credentials{}, fmt.Errorf("AUTH_DEV_SEED_RESET_PASSWORDS must be 1 when set")
	}
	servicing := os.Getenv("AUTH_DEV_SERVICING_PROFILES")
	if servicing != "" && servicing != "1" {
		return devseed.Credentials{}, fmt.Errorf("AUTH_DEV_SERVICING_PROFILES must be 1 when set")
	}
	credentials := devseed.Credentials{
		AnalystPassword:   os.Getenv("AUTH_DEV_ANALYST_PASSWORD"),
		AdminPassword:     os.Getenv("AUTH_DEV_ADMIN_PASSWORD"),
		ClientPassword:    os.Getenv("AUTH_DEV_CLIENT_PASSWORD"),
		AgentPassword:     os.Getenv("AUTH_DEV_AGENT_PASSWORD"),
		ResetPasswords:    reset == "1",
		ServicingProfiles: servicing == "1",
	}
	return credentials, credentials.Validate()
}
