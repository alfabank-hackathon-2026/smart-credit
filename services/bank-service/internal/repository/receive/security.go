package receiverepository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

func syncSecurity(ctx context.Context, q transaction.Queryer, in receive.Input) error {
	builder := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	metadata := map[uuid.UUID]receive.DocumentSnapshot{}
	var stored []byte
	if err := q.QueryRow(ctx, "SELECT documents_snapshot FROM cases WHERE id=$1", in.ApplicationID).Scan(&stored); err != nil {
		return err
	}
	readMetadata := func(raw []byte) error {
		var docs []receive.DocumentSnapshot
		if len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, &docs); err != nil {
			return err
		}
		for _, doc := range docs {
			id, err := uuid.Parse(doc.DocumentID)
			if err != nil {
				return err
			}
			// Keep the review digest stable when a legacy document gains display metadata.
			doc.ContentType, doc.SizeBytes = nil, nil
			metadata[id] = doc
		}
		return nil
	}
	if in.ProfileSchemaVersion == 2 {
		if err := readMetadata(stored); err != nil {
			return err
		}
	}
	if err := readMetadata(in.DocumentsJSON); err != nil {
		return err
	}

	for index, item := range in.Securities {
		item.ID = uuid.Nil
		item.Status = ""
		item.PublicReason = nil
		referenced := make([]receive.DocumentSnapshot, 0, len(item.DocumentIDs))
		for _, id := range item.DocumentIDs {
			referenced = append(referenced, metadata[id])
		}
		docs, err := json.Marshal(referenced)
		if err != nil {
			return err
		}
		hash := sha256.Sum256(docs)
		b, e := json.Marshal(struct {
			domain.Security
			DocumentMetadataHash string `json:"document_metadata_hash"`
		}{item, hex.EncodeToString(hash[:])})
		if e != nil {
			return e
		}
		query, args, e := builder.Insert("application_securities").Columns("id", "application_id", "position", "kind", "submission", "status").Values(uuid.New(), in.ApplicationID, index, item.Kind, b, "PENDING").Suffix(`ON CONFLICT(application_id,position) DO UPDATE SET
   kind=EXCLUDED.kind,submission=EXCLUDED.submission,
   status=CASE WHEN application_securities.submission=EXCLUDED.submission THEN application_securities.status ELSE 'PENDING' END,
   public_reason=CASE WHEN application_securities.submission=EXCLUDED.submission THEN application_securities.public_reason ELSE NULL END`).ToSql()
		if e != nil {
			return e
		}
		if _, e = q.Exec(ctx, query, args...); e != nil {
			return e
		}
	}
	query, args, e := builder.Delete("application_securities").Where(sq.Eq{"application_id": in.ApplicationID}).Where(sq.GtOrEq{"position": len(in.Securities)}).ToSql()
	if e != nil {
		return e
	}
	_, e = q.Exec(ctx, query, args...)
	return e
}

func checkCreditCapabilities(ctx context.Context, q transaction.Queryer, in receive.Input) error {
	var modes, kinds []string
	query, args, e := sq.StatementBuilder.PlaceholderFormat(sq.Dollar).Select("financing_modes", "security_kinds").From("products").Where(sq.Eq{"id": in.ProductID, "version": in.ProductVersion}).ToSql()
	if e != nil {
		return e
	}
	if e = q.QueryRow(ctx, query, args...).Scan(&modes, &kinds); e != nil {
		return e
	}
	if modes == nil {
		modes = []string{"SINGLE"}
	}
	mode := in.FinancingMode
	if mode == "" {
		mode = "SINGLE"
	}
	found := false
	for _, m := range modes {
		if m == mode {
			found = true
		}
	}
	if !found {
		return domain.Invalid("FINANCING_MODE_UNAVAILABLE", "Режим недоступен для выбранного продукта")
	}
	for _, s := range in.Securities {
		found = false
		for _, k := range kinds {
			if k == s.Kind {
				found = true
			}
		}
		if !found {
			return domain.Invalid("SECURITY_KIND_UNAVAILABLE", "Вид обеспечения недоступен для продукта")
		}
	}
	return nil
}
