package application

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestConcurrentUploadsWithOneConnectionIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	cfg := f.db.Config()
	cfg.MaxConns = 1
	cfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	repo := New(Adapt(pool), f.repo.storage)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_, err := repo.AddDocument(ctx, model.AddApplicationDocumentParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, IdempotencyKey: uuid.New(), DocumentType: "BANK_STATEMENT", FileName: "statement.txt", Content: []byte("statement")})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var documents, objects int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM application_documents),(SELECT count(*) FROM document_objects)`).Scan(&documents, &objects); err != nil || documents != 2 || objects != 2 {
		t.Fatalf("uploads: documents=%d objects=%d err=%v", documents, objects, err)
	}
}

func TestPartialDraftFieldsSurviveReloadIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	amount := int64(10000)
	if _, err := f.repo.Update(t.Context(), model.UpdateApplicationParams{OrgID: f.params.OrgID, ApplicationID: f.draft.ID, ExpectedVersion: f.draft.Version, Patch: model.ApplicationPatch{AmountKopecks: &amount, AmountCurrency: "RUB"}}); err != nil {
		t.Fatal(err)
	}
	card, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if card.Form != nil || card.DraftFields == nil || card.DraftFields.Amount == nil || card.DraftFields.Amount.AmountKopecks != amount || card.DraftFields.TermMonths != nil || card.DraftFields.Purpose != nil {
		t.Fatalf("partial fields lost or unknown values invented: %+v", card.DraftFields)
	}
}
