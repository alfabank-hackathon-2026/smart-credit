package application

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestLegacyDocumentTransferAfterStartupIntegration(t *testing.T) {
	for _, kind := range []string{"ApplicationSubmitted", "InfoProvided"} {
		t.Run(kind, func(t *testing.T) {
			f := newApplicationFixture(t)
			ctx := t.Context()
			if err := f.repo.RestoreDocumentTransfers(ctx); err != nil {
				t.Fatal(err)
			}
			upload := f.analysisUpload()
			sent, err := f.repo.AddDocument(ctx, upload)
			if err != nil {
				t.Fatal(err)
			}
			upload.IdempotencyKey = uuid.New()
			unsent, err := f.repo.AddDocument(ctx, upload)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.Exec(ctx, `UPDATE applications SET status='SUBMITTED', submitted_at=now(),
				requested_amount_kopecks=10000, requested_term_months=12, purpose_tag='WORKING_CAPITAL',
				client_event_version=1 WHERE id=$1`, f.draft.ID); err != nil {
				t.Fatal(err)
			}
			read := model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: sent.ID}
			docs := []*commonpb.DocumentMetadata{
				{DocumentId: sent.ID.String(), Sha256: sent.Sha256},
				{DocumentId: unsent.ID.String(), Sha256: strings.Repeat("0", 64)},
			}
			event := &eventspb.Event{EventId: uuid.NewString(), AggregateId: f.draft.ID.String(), AggregateVersion: 1}
			if kind == "ApplicationSubmitted" {
				event.Payload = &eventspb.Event_ApplicationSubmitted{ApplicationSubmitted: &eventspb.ApplicationSubmitted{Documents: docs}}
			} else {
				event.Payload = &eventspb.Event_InfoProvided{InfoProvided: &eventspb.InfoProvided{Documents: docs}}
			}
			payload, err := proto.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			// An older writer stores only the outbox event. Its uncommitted snapshot must stay private.
			tx, err := f.db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `INSERT INTO outbox(event_id,aggregate_id,aggregate_version,event_type,payload)
				VALUES($1,$2,1,$3,$4)`, event.EventId, f.draft.ID, kind, payload); err != nil {
				t.Fatal(err)
			}
			requireBankDocumentHidden(t, f.repo, read)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			// Exercise both bank entry points as the first request after commit.
			if kind == "InfoProvided" {
				result, err := f.repo.GetDocumentAnalysis(ctx, read)
				if err != nil || result.SHA256 != sent.Sha256 {
					t.Fatalf("analysis after legacy transfer: sha256=%s err=%v", result.SHA256, err)
				}
			}
			result, err := f.repo.GetDocumentContent(ctx, read)
			if err != nil || string(result.Content) != string(upload.Content) {
				t.Fatalf("original after legacy transfer: err=%v", err)
			}
			read.DocumentID = unsent.ID
			requireBankDocumentHidden(t, f.repo, read)
		})
	}
}

func requireBankDocumentHidden(t *testing.T, repo *Repository, params model.GetDocumentContentParams) {
	t.Helper()
	if _, err := repo.GetDocumentContent(t.Context(), params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("original before transfer: %v", err)
	}
	if _, err := repo.GetDocumentAnalysis(t.Context(), params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("analysis before transfer: %v", err)
	}
}
