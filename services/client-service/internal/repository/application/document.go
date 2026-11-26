package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

const statusNeedsInfo = "NEEDS_INFO"

const documentIdempotencyRoutePrefix = "POST /client/applications/"

func (r *Repository) AddDocument(ctx context.Context, params model.AddApplicationDocumentParams) (model.ApplicationDocument, error) {
	contentHash := sha256.Sum256(params.Content)
	idempotencyRoute := documentIdempotencyRoutePrefix + params.ApplicationID.String() + "/documents"
	hashParts := []string{
		params.ApplicationID.String(), params.DocumentType, params.FileName, hex.EncodeToString(contentHash[:]),
	}
	if params.RequirementID != nil || params.CoverageFrom != nil || params.CoverageTo != nil {
		hashParts = append(hashParts, valueOrEmpty(params.RequirementID), referenceDateString(params.CoverageFrom), referenceDateString(params.CoverageTo))
	}
	requestJSON, _ := json.Marshal(hashParts)
	requestHash := sha256.Sum256(requestJSON)
	if params.RequirementID == nil && params.CoverageFrom == nil && params.CoverageTo == nil {
		requestHash = sha256.Sum256([]byte(strings.Join(hashParts, ":")))
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("begin document upload: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var reserved int
	err = tx.QueryRow(ctx, `
		INSERT INTO idempotency_keys (
			actor_id, route, idempotency_key, request_hash, response_status,
			response_body, application_id, expires_at
		) VALUES ($1, $2, $3, $4, 201, '{}'::jsonb, NULL, now() + interval '24 hours')
		ON CONFLICT (actor_id, route, idempotency_key) DO NOTHING
		RETURNING 1`, params.UserID, idempotencyRoute, params.IdempotencyKey, requestHash[:]).Scan(&reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		var storedHash []byte
		var responseBody []byte
		err = tx.QueryRow(ctx, `
			SELECT request_hash, response_body
			FROM idempotency_keys
			WHERE actor_id = $1 AND route = $2 AND idempotency_key = $3
			FOR UPDATE`, params.UserID, idempotencyRoute, params.IdempotencyKey).Scan(&storedHash, &responseBody)
		if err != nil {
			return model.ApplicationDocument{}, fmt.Errorf("load document idempotency record: %w", err)
		}
		if !bytesEqual(storedHash, requestHash[:]) {
			return model.ApplicationDocument{}, domain.ErrIdempotencyConflict
		}
		var document model.ApplicationDocument
		if err := json.Unmarshal(responseBody, &document); err != nil {
			return model.ApplicationDocument{}, fmt.Errorf("decode document idempotency response: %w", err)
		}
		if document.ID == uuid.Nil {
			return model.ApplicationDocument{}, errors.New("decode document idempotency response: empty document id")
		}
		return document, nil
	}
	if err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("reserve document idempotency key: %w", err)
	}

	if err := validateDocumentUpload(ctx, tx, params); err != nil {
		return model.ApplicationDocument{}, err
	}

	documentID := uuid.New()
	document := model.ApplicationDocument{
		ID: documentID, DocumentType: params.DocumentType, FileName: params.FileName,
		Sha256: hex.EncodeToString(contentHash[:]), IsMock: true,
		SizeBytes: int64(len(params.Content)), RequirementID: params.RequirementID, CoverageFrom: params.CoverageFrom, CoverageTo: params.CoverageTo,
	}
	document.ObjectKey = documentObjectKey(params.OrgID, params.ApplicationID, documentID)
	document.Bucket = r.bucket
	document.ContentType = mimetype.Detect(params.Content).String()

	// The object is written before the metadata row: a metadata row without an
	// object would be worse than an orphan object, and orphans are swept later.
	if err := r.store.Put(ctx, storage.Object{
		Ref:         storage.Ref{Bucket: document.Bucket, Key: document.ObjectKey},
		Content:     params.Content,
		ContentType: document.ContentType,
		SHA256Hex:   document.Sha256,
	}); err != nil {
		return model.ApplicationDocument{}, mapStorageError("store document", err)
	}
	keepObject := true
	defer func() {
		if !keepObject {
			return
		}
		// Compensation runs in a context that survives the failed request.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
		if err := r.store.Delete(cleanup, storage.Ref{Bucket: document.Bucket, Key: document.ObjectKey}); err != nil {
			r.enqueueDeleteJob(cleanup, params.OrgID, params.ApplicationID, document, "db_failure", err)
		}
	}()

	if err := tx.QueryRow(ctx, `
		INSERT INTO application_documents (
			id, application_id, document_type, file_name, storage_key, bucket, content_type,
			size_bytes, sha256, is_mock, uploaded_by, requirement_id, coverage_from, coverage_to
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, true, $10, $11, $12, $13)
		RETURNING uploaded_at`, document.ID, params.ApplicationID, document.DocumentType,
		document.FileName, document.ObjectKey, document.Bucket, document.ContentType,
		document.SizeBytes, document.Sha256, params.UserID, document.RequirementID, document.CoverageFrom, document.CoverageTo).Scan(&document.UploadedAt); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("save document metadata: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE applications
		SET version = version + 1, updated_at = greatest(now(), updated_at)
		WHERE id = $1 AND org_id = $2`, params.ApplicationID, params.OrgID); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("update application after document upload: %w", err)
	}
	responseBody, err := json.Marshal(document)
	if err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("encode document idempotency response: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE idempotency_keys
		SET response_body = $4, application_id = $5
		WHERE actor_id = $1 AND route = $2 AND idempotency_key = $3`,
		params.UserID, idempotencyRoute, params.IdempotencyKey, responseBody, params.ApplicationID); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("save document idempotency response: %w", err)
	}
	// A failed COMMIT response may mean the transaction committed. Never delete
	// the object on an ambiguous outcome: offline reconciliation checks DB refs.
	keepObject = false
	if err := tx.Commit(ctx); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("commit document upload: %w", err)
	}
	return document, nil
}

// documentObjectKey is generated by the backend and never built from the
// user-supplied file name. The key is immutable and unique.
func documentObjectKey(orgID, applicationID, documentID uuid.UUID) string {
	return path.Join("org", orgID.String(), "applications", applicationID.String(), "documents", documentID.String())
}

func mapStorageError(operation string, err error) error {
	if errors.Is(err, storage.ErrUnavailable) || errors.Is(err, storage.ErrRejected) || errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("%w: %s: %v", domain.ErrStorageUnavailable, operation, err)
	}
	return fmt.Errorf("%s: %w", operation, err)
}

// enqueueDeleteJob records a failed compensation in a new transaction: it must
// survive the rollback of the upload transaction.
func (r *Repository) enqueueDeleteJob(ctx context.Context, orgID, applicationID uuid.UUID, document model.ApplicationDocument, reason string, cause error) {
	_, _ = r.db.Exec(ctx, `
		INSERT INTO document_delete_jobs (id, application_id, document_id, bucket, object_key, reason, last_error)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		uuid.New(), applicationID, document.ID, document.Bucket, document.ObjectKey, reason, cause.Error())
}

func validateDocumentUpload(ctx context.Context, tx Tx, params model.AddApplicationDocumentParams) error {
	var status string
	var pending *string
	var companyRaw, productRaw []byte
	var ref *time.Time
	var amount *int64
	var term *int
	var purpose *string
	var requested []*commonpb.Requirement
	var productDocumentTypes []string
	var infoDocumentTypes []string
	err := tx.QueryRow(ctx, `
		SELECT a.status,
		       COALESCE(ARRAY(
			       SELECT jsonb_array_elements_text(a.product_snapshot->'required_document_types')
		       ), '{}'::text[]),
		       COALESCE((
			       SELECT ir.required_document_types
			       FROM info_requests ir
			       WHERE ir.application_id = a.id AND ir.is_active
			       ORDER BY ir.created_at DESC, ir.id DESC
			       LIMIT 1
		       ), '{}'::text[]), a.pending_action,a.company_snapshot,a.product_snapshot,a.requirements_reference_date,a.requested_amount_kopecks,a.requested_term_months,a.purpose_tag,
 COALESCE((SELECT ir.requirements FROM info_requests ir WHERE ir.application_id=a.id AND ir.is_active LIMIT 1),'[]'::jsonb)
 FROM applications a
		WHERE a.id = $1 AND a.org_id = $2
		FOR UPDATE`, params.ApplicationID, params.OrgID).Scan(&status, &productDocumentTypes, &infoDocumentTypes, &pending, &companyRaw, &productRaw, &ref, &amount, &term, &purpose, &requested)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrApplicationNotFound
	}
	if err != nil {
		return fmt.Errorf("load application for document upload: %w", err)
	}
	if pending != nil || (status != statusDraft && status != statusNeedsInfo) {
		return domain.ErrApplicationDocumentState
	}
	var product productSnapshotJSON
	if err := json.Unmarshal(productRaw, &product); err != nil {
		return err
	}
	if product.RequirementsPolicyVersion != nil {
		if params.RequirementID == nil || params.CoverageFrom == nil || params.CoverageTo == nil || params.CoverageFrom.After(*params.CoverageTo) {
			return &requirements.RuleError{Code: requirements.InvalidDocumentCoverage}
		}
		if status == statusDraft {
			var company model.Company
			if err := decodeCompanySnapshot(companyRaw, &company); err != nil {
				return err
			}
			plan, err := buildPlan(company, product, &model.ApplicationForm{AmountKopecks: valueOrZero(amount), TermMonths: valueOrZero(term), Purpose: valueOrEmpty(purpose)}, nil, ref)
			if err != nil {
				return err
			}
			requested = plan.GetItems()
		}
		var requirement *commonpb.Requirement
		for _, item := range requested {
			if item.GetId() == *params.RequirementID {
				requirement = item
				break
			}
		}
		if requirement == nil || requirement.GetKind() != commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT {
			return &requirements.RuleError{Code: requirements.UnknownRequirement}
		}
		candidate := &commonpb.DocumentMetadata{DocumentId: "candidate", RequirementId: *params.RequirementID, DocumentType: commonpb.DocumentType(commonpb.DocumentType_value["DOCUMENT_TYPE_"+params.DocumentType]), CoveragePeriod: coverageProto(params.CoverageFrom, params.CoverageTo)}
		if len(requirements.MatchDocuments(requirement, []*commonpb.DocumentMetadata{candidate})) == 0 {
			return &requirements.RuleError{Code: requirements.InvalidDocumentCoverage}
		}
	} else {
		if params.RequirementID != nil || params.CoverageFrom != nil || params.CoverageTo != nil {
			return &requirements.RuleError{Code: requirements.UnknownRequirement}
		}
		if !contains(productDocumentTypes, params.DocumentType) && !contains(infoDocumentTypes, params.DocumentType) {
			return domain.ErrApplicationDocumentType
		}
	}
	return nil
}

//func writeDocument(path string, content []byte) error {
//	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
//		return err
//	}
//	temporary, err := os.CreateTemp(filepath.Dir(path), ".document-*")
//	if err != nil {
//		return err
//	}
//	temporaryPath := temporary.Name()
//	defer func() {
//		_ = temporary.Close()
//		_ = os.Remove(temporaryPath)
//	}()
//	if err := temporary.Chmod(0o600); err != nil {
//		return err
//	}
//	if _, err := temporary.Write(content); err != nil {
//		return err
//	}
//	if err := temporary.Close(); err != nil {
//		return err
//	}
//	return os.Rename(temporaryPath, path)
//}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func bytesEqual(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
