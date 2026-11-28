package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gabriel-vasile/mimetype"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/documentjobs"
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

	documentID := uuid.New()
	if r.storage == nil {
		return model.ApplicationDocument{}, storage.ErrUnavailable
	}
	storageKey := "documents/" + uuid.NewString()
	bucket := r.storage.Bucket()
	contentType := mimetype.Detect(params.Content).String()
	// Record the object before PUT, outside the metadata transaction. A crash
	// leaves a discoverable orphan; the cleanup worker skips the locked row.
	if _, err := r.db.Exec(ctx, `INSERT INTO document_objects(bucket,object_key,application_id,size_bytes,sha256,content_type) VALUES($1,$2,$3,$4,$5,$6)`, bucket, storageKey, params.ApplicationID, len(params.Content), hex.EncodeToString(contentHash[:]), contentType); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("register document object: %w", err)
	}
	putAttempted := false
	defer func() {
		if !putAttempted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_, _ = r.db.Exec(cleanup, `DELETE FROM document_objects WHERE bucket=$1 AND object_key=$2`, bucket, storageKey)
		}
	}()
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
		var owner uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT org_id FROM applications WHERE id=$1`, params.ApplicationID).Scan(&owner); err != nil || owner != params.OrgID {
			return model.ApplicationDocument{}, domain.ErrApplicationNotFound
		}
		return document, nil
	}
	if err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("reserve document idempotency key: %w", err)
	}

	if err := validateDocumentUpload(ctx, tx, params); err != nil {
		return model.ApplicationDocument{}, err
	}

	var locked string
	if err := tx.QueryRow(ctx, `SELECT object_key FROM document_objects WHERE bucket=$1 AND object_key=$2 FOR UPDATE`, bucket, storageKey).Scan(&locked); err != nil {
		return model.ApplicationDocument{}, err
	}
	commitAttempted := false
	putSucceeded := false
	defer func() {
		// A failed COMMIT can have an uncertain outcome. Leave its object for the
		// worker to reconcile against durable metadata instead of deleting it.
		if !commitAttempted && putSucceeded {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = r.storage.Delete(cleanupCtx, bucket, storageKey)
		}
	}()
	putAttempted = true
	if err := r.storage.Put(ctx, storageKey, bytes.NewReader(params.Content), int64(len(params.Content)), contentType); err != nil {
		return model.ApplicationDocument{}, err
	}

	putSucceeded = true

	document := model.ApplicationDocument{
		ID: documentID, DocumentType: params.DocumentType, FileName: params.FileName,
		Sha256: hex.EncodeToString(contentHash[:]), IsMock: true, StorageKey: storageKey, StorageBucket: bucket, ContentType: contentType,
		SizeBytes: int64(len(params.Content)), RequirementID: params.RequirementID, CoverageFrom: params.CoverageFrom, CoverageTo: params.CoverageTo,
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO application_documents (
			id, application_id, document_type, file_name, storage_key,
			size_bytes, sha256, is_mock, uploaded_by, requirement_id, coverage_from, coverage_to, storage_bucket, content_type
		) VALUES ($1, $2, $3, $4, $5, $6, $7, true, $8, $9, $10, $11, $12, $13)
		RETURNING uploaded_at`, document.ID, params.ApplicationID, document.DocumentType,
		document.FileName, document.StorageKey, document.SizeBytes, document.Sha256, params.UserID, document.RequirementID, document.CoverageFrom, document.CoverageTo, bucket, contentType).Scan(&document.UploadedAt); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("save document metadata: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE applications
		SET version = version + 1, updated_at = greatest(now(), updated_at)
		WHERE id = $1 AND org_id = $2`, params.ApplicationID, params.OrgID); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("update application after document upload: %w", err)
	}

	if err := documentjobs.Enqueue(ctx, tx, document.ID, r.analysisMode); err != nil {
		return model.ApplicationDocument{}, err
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
	commitAttempted = true
	if err := tx.Commit(ctx); err != nil {
		return model.ApplicationDocument{}, fmt.Errorf("commit document upload: %w", err)
	}
	return document, nil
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
	if params.RequirementID == nil && params.CoverageFrom == nil && params.CoverageTo == nil {
		for _, kind := range product.SecurityKinds {
			if string(domain.SecurityDocumentType(kind)) == params.DocumentType {
				return nil
			}
		}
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

// ValidateDocumentUpload shares document rules with staged agent uploads.
func ValidateDocumentUpload(ctx context.Context, tx Tx, params model.AddApplicationDocumentParams) error {
	return validateDocumentUpload(ctx, tx, params)
}
