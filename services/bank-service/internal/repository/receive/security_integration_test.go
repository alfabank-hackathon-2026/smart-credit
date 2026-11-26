package receiverepository

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

func TestSecurityChangesResetReviewAndPreserveID(t *testing.T) {
	url := os.Getenv("BANK_DATABASE_URL")
	if url == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	app, document := uuid.New(), uuid.New()
	if _, err = tx.Exec(ctx, insertOfferCaseTestQuery, app, uuid.New(), uuid.New(), uuid.New(), "MANUAL_REVIEW"); err != nil {
		t.Fatal(err)
	}
	docs := []receive.DocumentSnapshot{{DocumentID: document.String(), DocumentType: "GUARANTEE_AGREEMENT", SHA256: "old"}}
	raw, err := json.Marshal(docs)
	if err != nil {
		t.Fatal(err)
	}
	in := receive.Input{ApplicationID: app, DocumentsJSON: raw, Securities: []domain.Security{{Kind: "GUARANTEE", ProviderName: "Поручитель", Description: "Договор", DocumentIDs: []uuid.UUID{document}}}}
	if err = syncSecurity(ctx, tx, in); err != nil {
		t.Fatal(err)
	}
	read := func() (uuid.UUID, string) {
		t.Helper()
		var id uuid.UUID
		var status string
		if err := tx.QueryRow(ctx, "SELECT id,status FROM application_securities WHERE application_id=$1", app).Scan(&id, &status); err != nil {
			t.Fatal(err)
		}
		return id, status
	}
	id, status := read()
	if status != "PENDING" {
		t.Fatal(status)
	}
	verify := func() {
		t.Helper()
		if _, err := tx.Exec(ctx, "UPDATE application_securities SET status='VERIFIED' WHERE id=$1", id); err != nil {
			t.Fatal(err)
		}
	}
	verify()
	size, mime := int64(25), "text/plain"
	docs[0].SizeBytes, docs[0].ContentType = &size, &mime
	in.DocumentsJSON, err = json.Marshal(docs)
	if err != nil {
		t.Fatal(err)
	}
	if err = syncSecurity(ctx, tx, in); err != nil {
		t.Fatal(err)
	}
	same, status := read()
	if same != id || status != "VERIFIED" {
		t.Fatal(same, status)
	}
	in.Securities[0].Description = "Новая редакция договора"
	if err = syncSecurity(ctx, tx, in); err != nil {
		t.Fatal(err)
	}
	same, status = read()
	if same != id || status != "PENDING" {
		t.Fatal(same, status)
	}
	verify()
	docs[0].SHA256 = "new"
	in.DocumentsJSON, err = json.Marshal(docs)
	if err != nil {
		t.Fatal(err)
	}
	if err = syncSecurity(ctx, tx, in); err != nil {
		t.Fatal(err)
	}
	same, status = read()
	if same != id || status != "PENDING" {
		t.Fatal(same, status)
	}
}
