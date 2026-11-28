package application

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func markPresented(ctx context.Context, tx Tx, app, eventID uuid.UUID, ids []uuid.UUID, hashes []string) error {
	_, err := tx.Exec(ctx, `UPDATE application_documents d SET bank_transferred_sha256=t.hash
		FROM unnest($2::uuid[],$3::text[]) t(id,hash)
		WHERE d.application_id=$1 AND d.id=t.id AND d.sha256=t.hash AND d.bank_transferred_sha256 IS DISTINCT FROM t.hash`, app, ids, hashes)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM document_transmission_backfill WHERE event_id=$1`, eventID)
	return err
}

type historicalTransfer struct {
	id, app uuid.UUID
	kind    string
	payload []byte
}

func (r *Repository) RestoreDocumentTransfers(ctx context.Context) error {
	return r.restoreDocumentTransfers(ctx, nil)
}

// A previous writer can commit after startup recovery. On a bank read miss,
// replay this application's pending events, then recheck the same access predicate.
func (r *Repository) readTransferredDocument(ctx context.Context, params model.GetDocumentContentParams, read func() error) error {
	err := read()
	if params.OrgID != uuid.Nil || !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := r.restoreDocumentTransfers(ctx, &params.ApplicationID); err != nil {
		return err
	}
	return read()
}

func (r *Repository) restoreDocumentTransfers(ctx context.Context, app *uuid.UUID) error {
	for {
		count, err := r.restoreTransferBatch(ctx, app)
		if err != nil || count == 0 {
			return err
		}
	}
}

func (r *Repository) restoreTransferBatch(ctx context.Context, app *uuid.UUID) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT o.event_id,o.aggregate_id,o.event_type,o.payload
		FROM (SELECT event_id FROM document_transmission_backfill WHERE NOT invalid
		      UNION SELECT event_id FROM document_reply_backfill WHERE $1::uuid IS NULL OR application_id=$1) b
		JOIN outbox o USING(event_id) WHERE $1::uuid IS NULL OR o.aggregate_id=$1
		ORDER BY o.event_id LIMIT 32 FOR UPDATE OF o`, app)
	if err != nil {
		return 0, err
	}
	var batch []historicalTransfer
	for rows.Next() {
		var entry historicalTransfer
		if err := rows.Scan(&entry.id, &entry.app, &entry.kind, &entry.payload); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, entry)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, entry := range batch {
		if err := entry.restore(ctx, tx); err != nil {
			return 0, err
		}
	}
	return len(batch), tx.Commit(ctx)
}

func (e historicalTransfer) restore(ctx context.Context, tx Tx) error {
	var event eventspb.Event
	var docs []*commonpb.DocumentMetadata
	valid := proto.Unmarshal(e.payload, &event) == nil && event.GetEventId() == e.id.String() && event.GetAggregateId() == e.app.String()
	if valid {
		switch {
		case e.kind == "ApplicationSubmitted" && event.GetApplicationSubmitted() != nil:
			docs = event.GetApplicationSubmitted().GetDocuments()
		case e.kind == "InfoProvided" && event.GetInfoProvided() != nil:
			docs = event.GetInfoProvided().GetDocuments()
		default:
			valid = false
		}
	}
	if !valid {
		// Keep malformed historical references available for operator inspection. They grant no access.
		if _, err := tx.Exec(ctx, `DELETE FROM document_reply_backfill WHERE event_id=$1`, e.id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE document_transmission_backfill SET invalid=true WHERE event_id=$1`, e.id)
		return err
	}
	ids := make([]uuid.UUID, 0, len(docs))
	hashes := make([]string, 0, len(docs))
	for _, doc := range docs {
		if id, err := uuid.Parse(doc.GetDocumentId()); err == nil && len(doc.GetSha256()) == 64 {
			ids = append(ids, id)
			hashes = append(hashes, doc.GetSha256())
		}
	}
	if info := event.GetInfoProvided(); info != nil {
		requestID, _ := uuid.Parse(info.GetRequestId())
		if err := recordDocumentReplies(ctx, tx, e.app, e.id, requestID, ids, hashes, false); err != nil {
			return err
		}
	}
	return markPresented(ctx, tx, e.app, e.id, ids, hashes)
}
