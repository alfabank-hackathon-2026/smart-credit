package documentjobs

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
)

func Enabled(mode string) bool {
	return mode == "on" || mode == "shadow"
}

type transaction interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

// Enqueue runs only inside the transaction that creates or applies the file.
// Applying an unchanged prepared file keeps its result and transfers ownership.
func Enqueue(ctx context.Context, tx transaction, id uuid.UUID, mode string) error {
	if !Enabled(mode) {
		return nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO document_analysis_jobs (
 document_id,application_document_id,prepared_document_id,org_id,sha256,profile_version,
 company_inn,document_type,content_type,period_from,period_to)
 SELECT document_id,application_document_id,prepared_document_id,org_id,sha256,$2,
 company_inn,document_type,content_type,period_from,period_to
 FROM document_analysis_sources WHERE document_id=$1
 ON CONFLICT (document_id,sha256,profile_version,org_id,company_inn,document_type,content_type,period_from,period_to)
 DO UPDATE SET application_document_id=EXCLUDED.application_document_id,prepared_document_id=EXCLUDED.prepared_document_id`,
		id, documentanalysis.ProfileVersion)
	if err != nil {
		return fmt.Errorf("register document analysis: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("document analysis source unavailable")
	}
	return nil
}
