package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/gabriel-vasile/mimetype"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

func (r *Repository) StageDocument(ctx context.Context, c model.WorkflowCommand, params model.AddApplicationDocumentParams) (common.DocumentMetadata, error) {
	var document common.DocumentMetadata
	requested := c.DocumentRequestID != uuid.Nil && c.DocumentItemID != uuid.Nil
	if c.Key == uuid.Nil || requested && c.Version <= 0 || (!c.Agent && !requested) {
		return document, domain.ErrInvalidDocumentUpload
	}
	if requested && (c.Agent || !documentdelivery.ValidPDFUpload(params.Content)) {
		return document, domain.ErrInvalidDocumentUpload
	}
	callbackComplete := false
	putSucceeded := false
	sum := sha256.Sum256(params.Content)
	raw, _ := json.Marshal(struct {
		Type, Name, Hash string
		Requirement      *string
		From, To         *time.Time
	}{params.DocumentType, params.FileName, hex.EncodeToString(sum[:]), params.RequirementID, params.CoverageFrom, params.CoverageTo})
	digest := sha256.Sum256(raw)
	var initialApp *uuid.UUID
	if err := r.db.QueryRow(ctx, `SELECT application_id FROM client_assistances WHERE id=$1`, c.AssistanceID).Scan(&initialApp); err != nil || initialApp == nil && !requested {
		return document, domain.ErrAssistanceNotFound
	}
	if initialApp != nil {
		params.ApplicationID = *initialApp
	}
	if r.store == nil {
		return document, storage.ErrUnavailable
	}
	key := "documents/" + uuid.NewString()
	bucket := r.store.Bucket()
	mime := mimetype.Detect(params.Content).String()
	hash := hex.EncodeToString(sum[:])
	size := int64(len(params.Content))
	if _, err := r.db.Exec(ctx, `INSERT INTO document_objects(bucket,object_key,application_id,size_bytes,sha256,content_type,assistance_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, bucket, key, initialApp, size, hash, mime, c.AssistanceID); err != nil {
		return document, err
	}
	putAttempted := false
	defer func() {
		if !putAttempted {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_, _ = r.db.Exec(cleanup, `DELETE FROM document_objects WHERE bucket=$1 AND object_key=$2`, bucket, key)
		}
	}()
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		s, err := r.lock(ctx, tx, c)
		if err != nil {
			return err
		}
		if s.workspace.Assistance.ClosedAt != nil || s.grant == nil || !requested && (!c.Agent || s.workspace.Application == nil) {
			return domain.ErrAssistanceNotFound
		}
		app := s.workspace.Assistance.Scope.ApplicationId
		if app != nil {
			params.ApplicationID = *app
		}
		params.OrgID = s.workspace.Assistance.OrgId
		params.UserID = c.Actor.UserID
		route := "workflow/" + c.AssistanceID.String() + "/documents"
		var request model.DocumentRequest
		var itemIndex int
		if requested {
			request, itemIndex, err = lockDocumentRequirement(ctx, tx, c, &s, c.DocumentRequestID, c.DocumentItemID)
			if err != nil {
				return err
			}
			route += "/" + request.ID.String() + "/" + c.DocumentItemID.String()
		}
		tag, err := tx.Exec(ctx, `INSERT INTO idempotency_keys(actor_id,route,idempotency_key,request_hash,response_status,response_body,expires_at) VALUES($1,$2,$3,$4,200,'{}',now()+interval '24 hours') ON CONFLICT DO NOTHING`, c.Actor.UserID, route, c.Key, digest[:])
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var hash, body []byte
			if err := tx.QueryRow(ctx, `SELECT request_hash,response_body FROM idempotency_keys WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, c.Actor.UserID, route, c.Key).Scan(&hash, &body); err != nil {
				return err
			}
			if !bytes.Equal(hash, digest[:]) {
				return domain.ErrIdempotencyConflict
			}
			if err := json.Unmarshal(body, &document); err != nil {
				return err
			}
			var present bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assistance_prepared_documents WHERE id=$1 AND assistance_id=$2 AND grant_id=$3 AND (applied_at IS NOT NULL OR expires_at>now()))`, document.Id, c.AssistanceID, s.grant.GrantId).Scan(&present); err != nil {
				return err
			}
			if !present {
				return domain.ErrDocumentNotFound
			}
			return nil
		}
		if requested {
			item := &request.Items[itemIndex]
			if c.Version != request.Version {
				return domain.ErrAssistanceVersion
			}
			if err := validateRequestedUpload(*item, params); err != nil {
				return err
			}
			// Only a returned or expired version can be replaced. Existing IDs
			// and objects are never overwritten, including package attachments.
			if item.Status != "REQUESTED" && item.Status != "REJECTED" {
				var expired bool
				if len(item.Documents) > 0 {
					err := tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM assistance_prepared_documents WHERE id=$1 AND (applied_at IS NOT NULL OR expires_at>now()))`, item.Documents[len(item.Documents)-1].Id).Scan(&expired)
					if err != nil {
						return err
					}
				}
				if !expired {
					return domain.WorkflowStale("DOCUMENT_ALREADY_UPLOADED", "Дождитесь проверки агентом.")
				}
			}
		} else {
			if err := apprepo.ValidateDocumentUpload(ctx, tx, params); err != nil {
				return err
			}
		}
		var locked string
		if err := tx.QueryRow(ctx, `SELECT object_key FROM document_objects WHERE bucket=$1 AND object_key=$2 FOR UPDATE`, bucket, key).Scan(&locked); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE document_objects SET application_id=$3 WHERE bucket=$1 AND object_key=$2`, bucket, key, app); err != nil {
			return err
		}
		putAttempted = true
		if err := r.store.Put(ctx, key, bytes.NewReader(params.Content), size, mime); err != nil {
			return err
		}
		putSucceeded = true
		document = common.DocumentMetadata{Id: uuid.New(), DocumentType: common.DocumentType(params.DocumentType), FileName: params.FileName, Sha256: hash, SizeBytes: &size, ContentType: &mime, IsMock: true, UploadedAt: time.Now().UTC(), RequirementId: params.RequirementID, CoveragePeriod: profile.CoverageHTTP(params.CoverageFrom, params.CoverageTo)}
		var requestID, itemID *uuid.UUID
		var reviewStatus *string
		if requested {
			requestID, itemID = &c.DocumentRequestID, &c.DocumentItemID
			v := "UPLOADED"
			reviewStatus = &v
		}
		if _, err := tx.Exec(ctx, `INSERT INTO assistance_prepared_documents(id,assistance_id,grant_id,application_id,storage_bucket,storage_key,metadata,request_id,item_id,review_status,uploaded_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, document.Id, c.AssistanceID, s.grant.GrantId, app, bucket, key, document, requestID, itemID, reviewStatus, c.Actor.UserID); err != nil {
			return err
		}
		if requested {
			item := &request.Items[itemIndex]
			item.Documents = append(item.Documents, document)
			item.Status, item.Reason = "UPLOADED", ""
			request.Version++
			if err := saveDocumentRequest(ctx, tx, request); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO assistance_workflow_audit(id,assistance_id,actor_id,action,resource_id) VALUES($1,$2,$3,'document-upload',$4)`, uuid.New(), c.AssistanceID, c.Actor.UserID, document.Id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE idempotency_keys SET response_body=$4 WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, c.Actor.UserID, route, c.Key, document)
		callbackComplete = err == nil
		return err
	})
	if err != nil && !callbackComplete && putSucceeded {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = r.store.Delete(cleanup, bucket, key)
	}
	return document, err
}

func (r *Repository) ReadDocument(ctx context.Context, c model.WorkflowCommand, id uuid.UUID) (model.DocumentContent, error) {
	var result model.DocumentContent
	err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		s, err := r.lock(ctx, tx, c)
		if err != nil {
			return err
		}
		if s.workspace.Assistance.ClosedAt != nil {
			return domain.ErrDocumentNotFound
		}
		var bucket, key, hash string
		var size int64
		err = tx.QueryRow(ctx, `SELECT file_name,storage_bucket,storage_key,sha256,size_bytes FROM application_documents WHERE id=$1 AND application_id=$2`, id, s.workspace.Assistance.Scope.ApplicationId).Scan(&result.FileName, &bucket, &key, &hash, &size)
		if errors.Is(err, pgx.ErrNoRows) {
			var d common.DocumentMetadata
			err = tx.QueryRow(ctx, `SELECT storage_bucket,storage_key,metadata FROM assistance_prepared_documents WHERE id=$1 AND assistance_id=$2 AND application_id IS NOT DISTINCT FROM $3::uuid AND applied_at IS NULL AND expires_at>now()`, id, c.AssistanceID, s.workspace.Assistance.Scope.ApplicationId).Scan(&bucket, &key, &d)
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrDocumentNotFound
			}
			if err != nil {
				return err
			}
			result.FileName = d.FileName
			hash = d.Sha256
			if d.SizeBytes != nil {
				size = *d.SizeBytes
			}
		} else if err != nil {
			return err
		}
		if r.store == nil || size <= 0 || size > 5*1024*1024 {
			return storage.ErrUnavailable
		}
		reader, err := r.store.Get(ctx, bucket, key)
		if err != nil {
			return storage.ErrUnavailable
		}
		defer reader.Close()
		content, err := io.ReadAll(io.LimitReader(reader, size+1))
		sum := sha256.Sum256(content)
		if err != nil || int64(len(content)) != size || hex.EncodeToString(sum[:]) != hash {
			return storage.ErrUnavailable
		}
		result.Content = content
		return nil
	})
	return result, err
}
