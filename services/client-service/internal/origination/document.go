package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	cpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/documentjobs"
)

func matchesPDF(d common.DocumentMetadata, data []byte) bool {
	hash := sha256.Sum256(data)
	return d.Id != uuid.Nil && documentdelivery.ValidPDFUpload(data) && hex.EncodeToString(hash[:]) == d.Sha256 && (d.SizeBytes == nil || *d.SizeBytes == int64(len(data)))
}

func (s *Service) stage(ctx context.Context, app uuid.UUID, d common.DocumentMetadata, data []byte) (string, error) {
	key := "documents/" + uuid.NewString()
	// This row survives an interrupted metadata transaction so the existing orphan worker can recover the upload.
	_, err := s.db.Exec(ctx, `INSERT INTO document_objects(bucket,object_key,application_id,size_bytes,sha256,content_type) VALUES($1,$2,$3,$4,$5,'application/pdf')`, s.store.Bucket(), key, app, len(data), d.Sha256)
	if err != nil {
		return "", err
	}
	return key, s.store.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "application/pdf")
}

func (s *Service) attach(ctx context.Context, tx pgx.Tx, app, user uuid.UUID, d common.DocumentMetadata, key string, requirement *string, revision *int64) error {
	var from, to *time.Time
	if d.CoveragePeriod != nil {
		from = &d.CoveragePeriod.From.Time
		to = &d.CoveragePeriod.To.Time
	}
	// Updating the staging row binds it to the ordinary borrower application
	// and serializes metadata attachment with orphan cleanup.
	res, err := tx.Exec(ctx, `UPDATE document_objects SET application_id=$1 WHERE bucket=$2 AND object_key=$3 AND deleted_at IS NULL`, app, s.store.Bucket(), key)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return fmt.Errorf("staged file unavailable")
	}
	res, err = tx.Exec(ctx, `INSERT INTO application_documents(id,application_id,document_type,file_name,storage_key,size_bytes,sha256,is_mock,uploaded_by,uploaded_at,requirement_id,coverage_from,coverage_to,storage_bucket,content_type)
       SELECT $1,$2,$3,$4,object_key,size_bytes,sha256,true,$5,$6,$7,$8,$9,bucket,content_type FROM document_objects WHERE bucket=$10 AND object_key=$11 AND deleted_at IS NULL FOR SHARE`, d.Id, app, d.DocumentType, d.FileName, user, d.UploadedAt, d.RequirementId, from, to, s.store.Bucket(), key)
	if err != nil {
		return err
	}
	if res.RowsAffected() != 1 {
		return fmt.Errorf("staged file unavailable")
	}
	_, err = tx.Exec(ctx, `INSERT INTO partner_delivered_documents(application_id,document_id,requirement_id,request_revision) SELECT $1,$2,$3,$4 WHERE EXISTS(SELECT 1 FROM partner_applications WHERE application_id=$1)`, app, d.Id, requirement, revision)
	if err != nil {
		return err
	}
	return documentjobs.Enqueue(ctx, tx, d.Id, s.analysisMode)
}

func documentProto(d common.DocumentMetadata) *cpb.DocumentMetadata {
	v := &cpb.DocumentMetadata{DocumentId: d.Id.String(), DocumentType: cpb.DocumentType(cpb.DocumentType_value["DOCUMENT_TYPE_"+string(d.DocumentType)]), FileName: d.FileName, Sha256: d.Sha256, UploadedAt: timestamppb.New(d.UploadedAt), SizeBytes: d.SizeBytes, ContentType: d.ContentType, IsMock: true}
	if d.RequirementId != nil {
		v.RequirementId = *d.RequirementId
	}
	if d.CoveragePeriod != nil {
		v.CoveragePeriod = &cpb.DatePeriod{From: d.CoveragePeriod.From.String(), To: d.CoveragePeriod.To.String()}
	}
	return v
}

type upload struct {
	object string
	name   string
	data   []byte
	text   *string
}

func readAnswer(w http.ResponseWriter, r *http.Request) (upload, error) {
	var out upload
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return out, problem{415, "UNSUPPORTED_MEDIA_TYPE"}
	}
	if media == "application/json" {
		var body struct {
			Value string `json:"value"`
		}
		if err = readJSON(r, &body); err != nil || strings.TrimSpace(body.Value) == "" || utf8.RuneCountInString(body.Value) > 8192 {
			return out, invalid
		}
		out.text = &body.Value
		return out, nil
	}
	if media != "multipart/form-data" {
		return out, problem{415, "PDF_REQUIRED"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, documentdelivery.MaxSize+(32<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		return out, invalid
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "file" {
		return out, invalid
	}
	out.name = filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
	if strings.TrimSpace(out.name) == "" || out.name == "." || strings.ContainsAny(out.name, "\r\n\x00") || len(out.name) > 256 {
		return out, invalid
	}
	out.data, err = io.ReadAll(io.LimitReader(part, documentdelivery.MaxSize+1))
	if err != nil || len(out.data) > documentdelivery.MaxSize {
		return out, problem{413, "FILE_TOO_LARGE"}
	}
	if _, err = reader.NextPart(); err != io.EOF {
		return out, invalid
	}
	if !documentdelivery.ValidPDFUpload(out.data) {
		return out, problem{415, "PDF_REQUIRED"}
	}
	return out, nil
}
