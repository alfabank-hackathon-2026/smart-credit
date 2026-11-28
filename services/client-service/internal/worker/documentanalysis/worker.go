package documentanalysis

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	parser "github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

const (
	maxAttempts  = 3
	pollInterval = 2 * time.Second
	workTimeout  = 20 * time.Second
)

type Worker struct {
	db    *pgxpool.Pool
	store storage.Store
}

func New(db *pgxpool.Pool, store storage.Store) *Worker {
	return &Worker{db: db, store: store}
}

func (w *Worker) Run(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		didWork, err := telemetry.Work(ctx, logger, "documentanalysis", w.ProcessOne)
		if err == nil && didWork {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type lease struct {
	id, revision int64
	attempt      int
	state        string
}

// ProcessOne leases at most one original. Neither the storage read nor parsing holds a DB connection.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	var job lease
	err := w.db.QueryRow(ctx, `WITH candidate AS (
		SELECT id FROM document_analysis_jobs WHERE profile_version=$1 AND
		((state='queued' AND available_at<=now()) OR (state='processing' AND lease_until<=now()))
		ORDER BY available_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE document_analysis_jobs j SET
		state=CASE WHEN attempts >= $2 THEN 'failed' ELSE 'processing' END,
		lease_until=CASE WHEN attempts < $2 THEN now()+interval '45 seconds' END,
		completed_at=CASE WHEN attempts >= $2 THEN now() END,
		error_code=CASE WHEN attempts >= $2 THEN 'RETRY_EXHAUSTED' END,
		attempts=LEAST(attempts+1,$2), revision=nextval('document_analysis_revisions')
	FROM candidate c WHERE j.id=c.id RETURNING j.id,j.revision,j.attempts,j.state`,
		parser.ProfileVersion, maxAttempts).Scan(&job.id, &job.revision, &job.attempt, &job.state)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil || job.state == "failed" {
		return err == nil, err
	}

	var input parser.Input
	var bucket, key, hash string
	var size int64
	err = w.db.QueryRow(ctx, `SELECT storage_bucket,storage_key,size_bytes,sha256,
		document_type,content_type,company_inn,period_from,period_to
		FROM current_document_analysis_jobs WHERE id=$1 AND revision=$2 AND lease_until>now()`,
		job.id, job.revision).Scan(&bucket, &key, &size, &hash, &input.DocumentType, &input.ContentType, &input.CompanyINN, &input.PeriodFrom, &input.PeriodTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, w.finish(ctx, job, "cancelled", "SOURCE_CHANGED", nil)
	}
	if err != nil {
		return true, err
	}

	workCtx, cancel := context.WithTimeout(ctx, workTimeout)
	defer cancel()
	data, err := storage.ReadOriginal(workCtx, w.store, bucket, key, hash, size)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if errors.Is(err, storage.ErrIntegrity) {
		return true, w.finish(ctx, job, "failed", "ORIGINAL_INTEGRITY", nil)
	}
	if err != nil {
		return true, w.retry(ctx, job, "STORAGE_UNAVAILABLE")
	}

	report := parser.Analyze(data, input)
	if workCtx.Err() != nil {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		return true, w.retry(ctx, job, "ANALYSIS_TIMEOUT")
	}
	payload, err := json.Marshal(report)
	if err != nil {
		return true, w.finish(ctx, job, "failed", "INVALID_RESULT", nil)
	}
	return true, w.finish(ctx, job, report.State, "", payload)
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
