package documentanalysis

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	parser "github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

const (
	maxAttempts  = 3
	pollInterval = 2 * time.Second
	workTimeout  = 75 * time.Second
	leaseRefresh = 25 * time.Second
	dbTimeout    = 10 * time.Second
)

type Worker struct {
	db                       *pgxpool.Pool
	store                    storage.Store
	assistantTarget          string
	extractorURL             string
	documentChunkConcurrency int
}

func New(db *pgxpool.Pool, store storage.Store) *Worker {
	return &Worker{db: db, store: store}
}

func (w *Worker) WithExtractor(url string) *Worker {
	w.extractorURL = url
	return w
}

func (w *Worker) WithAssistant(target string) *Worker {
	w.assistantTarget = target
	return w
}

func (w *Worker) WithDocumentChunkConcurrency(n int) *Worker {
	w.documentChunkConcurrency = n
	return w
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	var cursor uuid.UUID
	scanHistory := true
	for ctx.Err() == nil {
		didWork, err := telemetry.Work(ctx, logger, "documentanalysis", w.ProcessOne)
		if err == nil && didWork {
			continue
		}
		if err == nil && scanHistory {
			next, err := w.queueHistoricalOriginal(ctx, cursor)
			switch {
			case err != nil:
				logger.ErrorContext(ctx, "recover historical document analysis", "error", err)
			case next != uuid.Nil:
				cursor = next
				continue
			default:
				scanHistory = false
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Scan a bounded page only while the normal queue is idle. At most one historical
// original enters the queue before the worker checks for new uploads again.
func (w *Worker) queueHistoricalOriginal(ctx context.Context, after uuid.UUID) (uuid.UUID, error) {
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	var next uuid.UUID
	err := w.db.QueryRow(ctx, `WITH page AS MATERIALIZED (
		SELECT id,application_id FROM application_documents WHERE id>$1 ORDER BY id LIMIT 64
	), candidate AS MATERIALIZED (
		SELECT s.* FROM page p JOIN document_analysis_sources s ON s.application_document_id=p.id
		JOIN document_objects o ON o.application_id=p.application_id AND o.bucket=s.storage_bucket AND o.object_key=s.storage_key
			AND o.sha256=s.sha256 AND o.size_bytes=s.size_bytes AND o.deleted_at IS NULL AND o.delete_requested_at IS NULL
		WHERE o.bucket<>'' AND o.object_key<>'' AND s.size_bytes BETWEEN 1 AND $3
			AND NOT EXISTS (SELECT 1 FROM document_analysis_jobs j WHERE j.document_id=p.id AND j.profile_version=$2)
		ORDER BY p.id LIMIT 1
	), registered AS (
		INSERT INTO document_analysis_jobs (document_id,application_document_id,org_id,sha256,profile_version,
			company_inn,document_type,content_type,period_from,period_to)
		SELECT document_id,application_document_id,org_id,sha256,$2,company_inn,document_type,content_type,period_from,period_to
		FROM candidate ON CONFLICT DO NOTHING
	)
	SELECT COALESCE((SELECT document_id FROM candidate), (SELECT id FROM page ORDER BY id DESC LIMIT 1),
		'00000000-0000-0000-0000-000000000000'::uuid)`, after, parser.ProfileVersion, storage.MaxOriginalSize).Scan(&next)
	return next, err
}

type lease struct {
	id, revision int64
	attempt      int
	state        string
}

// ProcessOne leases at most one original. Neither the storage read nor parsing holds a DB connection.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	var job lease
	claimCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	err := w.db.QueryRow(claimCtx, `WITH candidate AS (
		SELECT id FROM document_analysis_jobs WHERE profile_version=$1 AND
		((state='queued' AND available_at<=now()) OR (state='processing' AND lease_until<=now()))
		ORDER BY available_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE document_analysis_jobs j SET
		state=CASE WHEN attempts >= $2 THEN 'failed' ELSE 'processing' END,
		lease_until=CASE WHEN attempts < $2 THEN now()+interval '90 seconds' END,
		completed_at=CASE WHEN attempts >= $2 THEN now() END,
		error_code=CASE WHEN attempts >= $2 THEN 'RETRY_EXHAUSTED' END,
		attempts=LEAST(attempts+1,$2), revision=nextval('document_analysis_revisions')
	FROM candidate c WHERE j.id=c.id RETURNING j.id,j.revision,j.attempts,j.state`,
		parser.ProfileVersion, maxAttempts).Scan(&job.id, &job.revision, &job.attempt, &job.state)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || job.state == "failed" {
		return err == nil, err
	}

	return true, w.processLease(ctx, job)
}

func (w *Worker) processLease(ctx context.Context, job lease) error {
	var input parser.Input
	var bucket, key, hash string
	var size int64
	sourceCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	err := w.db.QueryRow(sourceCtx, `SELECT storage_bucket,storage_key,size_bytes,sha256,
		document_type,content_type,company_inn,period_from,period_to
		FROM current_document_analysis_jobs WHERE id=$1 AND revision=$2 AND lease_until>now()`,
		job.id, job.revision).Scan(&bucket, &key, &size, &hash, &input.DocumentType, &input.ContentType, &input.CompanyINN, &input.PeriodFrom, &input.PeriodTo)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		return w.finish(ctx, job, "cancelled", "SOURCE_CHANGED", nil)
	}
	if err != nil {
		return err
	}

	workCtx, loseLease := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.maintainLease(workCtx, job, loseLease)
	}()
	defer func() { loseLease(nil); <-done }()
	storageCtx, stopRead := context.WithTimeout(workCtx, workTimeout)
	data, err := storage.ReadOriginal(storageCtx, w.store, bucket, key, hash, size)
	stopRead()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, storage.ErrIntegrity) {
		return w.finish(ctx, job, "failed", "ORIGINAL_INTEGRITY", nil)
	}
	if err != nil {
		return w.retry(ctx, job, "STORAGE_UNAVAILABLE")
	}

	report, parseErr := w.analyzeOriginal(workCtx, data, input, job.attempt)
	if workCtx.Err() != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return w.retry(ctx, job, "ANALYSIS_TIMEOUT")
	}
	if parseErr != nil {
		return w.retry(ctx, job, "EXTRACTOR_UNAVAILABLE")
	}
	payload, err := json.Marshal(report)
	if err != nil {
		return w.finish(ctx, job, "failed", "INVALID_RESULT", nil)
	}
	return w.finish(ctx, job, report.State, "", payload)
}

func (w *Worker) analyzeOriginal(ctx context.Context, data []byte, input parser.Input, attempt int) (parser.Report, error) {
	scratch, err := os.MkdirTemp("", "smart-credit-analysis-*")
	if err != nil {
		return parser.Report{}, err
	}
	defer os.RemoveAll(scratch)
	input.ScratchDir = scratch
	report, err := w.readDocument(ctx, data, input)
	if err != nil {
		return parser.Report{}, err
	}
	if w.assistantTarget == "" || (report.OpenText == nil && report.ExtractedText == "") || (report.Format != "Apache Tika" && report.Format != "document-text") {
		return restoreInlineText(ctx, report)
	}
	err = w.parseFields(ctx, &report)
	if err == nil {
		report.OpenText = nil
		return report, nil
	}
	if ctx.Err() != nil || (attempt < maxAttempts && status.Code(err) != codes.FailedPrecondition) {
		return parser.Report{}, err
	}
	if recovered, fallbackErr := w.fallbackDocument(ctx, data, input, report); fallbackErr == nil {
		report = recovered
	}
	report.Checks = append(report.Checks, parser.Check{Code: "document_model_unavailable", Label: "Реквизиты документа", Status: checkUnknown, Message: "Автоматический разбор реквизитов недоступен. Сверьте данные по тексту оригинала."})
	return restoreInlineText(ctx, report)
}

// The text-based fallback used by existing clients still requires an inline transcript.
func restoreInlineText(ctx context.Context, report parser.Report) (parser.Report, error) {
	if report.OpenText == nil {
		return report, nil
	}
	src, err := report.OpenText()
	if err != nil {
		return parser.Report{}, err
	}
	defer src.Close()
	var text strings.Builder
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return parser.Report{}, err
		}
		n, err := src.Read(buf)
		text.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return parser.Report{}, err
		}
	}
	report.ExtractedText = text.String()
	report.OpenText = nil
	return report, nil
}

// A model call has its own deadline, but a multi-part job may outlive its initial lease.
func (w *Worker) maintainLease(ctx context.Context, job lease, cancel context.CancelCauseFunc) {
	ticker := time.NewTicker(leaseRefresh)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewCtx, stop := context.WithTimeout(ctx, dbTimeout)
			tag, err := w.db.Exec(renewCtx, `UPDATE document_analysis_jobs j SET lease_until=now()+interval '90 seconds'
              WHERE j.id=$1 AND j.revision=$2 AND j.state='processing' AND j.lease_until>now()
              AND EXISTS (SELECT 1 FROM current_document_analysis_jobs s WHERE s.id=j.id)`, job.id, job.revision)
			stop()
			if err != nil {
				cancel(err)
				return
			}
			if tag.RowsAffected() != 1 {
				cancel(errors.New("document analysis lease expired or source changed"))
				return
			}
		}
	}
}

func (w *Worker) retry(ctx context.Context, job lease, code string) error {
	state := "queued"
	if job.attempt >= maxAttempts {
		state = "failed"
	}
	return w.finish(ctx, job, state, code, nil)
}

// Fence expired leases and changed ownership/version again when publishing. The read view
// applies the same live source predicate on every request, including after publication.
func (w *Worker) finish(ctx context.Context, job lease, state, code string, report []byte) error {
	ctx, cancel := context.WithTimeout(ctx, workTimeout)
	defer cancel()
	delaySeconds := 1 << job.attempt
	_, err := w.db.Exec(ctx, `WITH source AS (
		SELECT EXISTS(SELECT 1 FROM current_document_analysis_jobs WHERE id=$1 AND revision=$2) AS valid
	) UPDATE document_analysis_jobs j SET
		state=CASE WHEN source.valid THEN $3::text ELSE 'cancelled' END,
		error_code=CASE WHEN source.valid THEN NULLIF($4::text,'') ELSE 'SOURCE_CHANGED' END,
		report=CASE WHEN source.valid THEN $5::jsonb END,
		completed_at=CASE WHEN NOT source.valid OR $3::text<>'queued' THEN now() END,
		available_at=CASE WHEN $3::text='queued' THEN now()+make_interval(secs=>$6::double precision) ELSE now() END,
		revision=nextval('document_analysis_revisions'),lease_until=NULL
	FROM source WHERE j.id=$1 AND j.state='processing' AND j.revision=$2 AND j.lease_until>now()`,
		job.id, job.revision, state, code, report, float64(delaySeconds))
	return err
}
