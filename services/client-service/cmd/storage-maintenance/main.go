// storage-maintenance is an offline operator tool, never a runtime fallback.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	"github.com/gabriel-vasile/mimetype"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const limit = 5 << 20

func main() {
	mode := flag.String("mode", "check", "check, smoke, legacy-check, migrate or reconcile")
	apply := flag.Bool("apply", false, "perform changes (requires stopped client-service)")
	flag.Parse()
	if err := run(*mode, *apply); err != nil {
		fmt.Fprintln(os.Stderr, "storage maintenance:", err)
		os.Exit(1)
	}
}

func run(mode string, apply bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	s := cfg.S3
	store, err := storage.NewS3(ctx, storage.S3Config{Endpoint: s.Endpoint, Region: s.Region, Bucket: s.Bucket, AccessKey: s.AccessKey, SecretKey: s.SecretKey, UsePathStyle: s.UsePathStyle, ChecksumMode: s.ChecksumMode, Timeout: s.Timeout, MaxAttempts: s.MaxAttempts})
	if err != nil {
		return err
	}
	if err := store.Healthy(ctx); err != nil {
		return err
	}
	if mode == "smoke" {
		return smoke(ctx, store, s.Bucket, s.Endpoint)
	}
	if mode == "check" {
		fmt.Println("S3 bucket reachable with configured credentials")
		return nil
	}
	db, err := pgxpool.New(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer db.Close()
	switch mode {
	case "legacy-check":
		var count int64
		if err := db.QueryRow(ctx, `SELECT count(*) FROM application_documents WHERE bucket IS NULL`).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("%d legacy document(s): stop writers and run the migration before deployment", count)
		}
		fmt.Println("No legacy rows")
		return nil
	case "migrate":
		return migrate(ctx, db, store, s.Bucket, cfg.DocumentStoragePath, apply)
	case "reconcile":
		return reconcile(ctx, db, store, s.Bucket, apply)
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
}

// Smoke uses a unique non-document key and the same SDK as production.
// It is deliberately separate from readiness and never touches user objects.
func smoke(ctx context.Context, store *storage.S3Store, bucket, endpoint string) (err error) {
	ref := storage.Ref{Bucket: bucket, Key: "_health/" + uuid.NewString()}
	content := []byte("smart-credit storage smoke\n")
	digest := sha256.Sum256(content)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if cleanupErr := store.Delete(cleanup, ref); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("cleanup smoke object: %w", cleanupErr))
		}
	}()
	if err := store.Put(ctx, storage.Object{Ref: ref, Content: content, ContentType: "text/plain", SHA256Hex: hex.EncodeToString(digest[:])}); err != nil {
		return fmt.Errorf("smoke PUT: %w", err)
	}
	body, info, err := store.Open(ctx, ref)
	if err != nil {
		return fmt.Errorf("smoke GET: %w", err)
	}
	copied, readErr := io.ReadAll(io.LimitReader(body, int64(len(content))+1))
	if err := errors.Join(readErr, body.Close()); err != nil {
		return err
	}
	if info.Size != int64(len(content)) {
		return errors.New("smoke GET size mismatch")
	}
	if err := verify(copied, int64(len(content)), hex.EncodeToString(digest[:])); err != nil {
		return err
	}
	// The bundled SeaweedFS uses path-style addressing. For other providers,
	// verify public access independently if virtual-host addressing is required.
	if endpoint == "http://object-storage:8333" {
		u, err := url.JoinPath(endpoint, bucket, ref.Key)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		response, err := client.Do(req)
		if err != nil {
			return err
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusForbidden && response.StatusCode != http.StatusUnauthorized {
			return fmt.Errorf("anonymous GET must be denied, got HTTP %d", response.StatusCode)
		}
	}
	if err := store.Delete(ctx, ref); err != nil {
		return fmt.Errorf("smoke DELETE: %w", err)
	}
	if _, err := store.Stat(ctx, ref); !errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("smoke deleted object must be absent, got %v", err)
	}
	fmt.Println("S3 smoke: PUT, GET, SHA-256, DELETE and absence verified; bundled SeaweedFS also checks anonymous access")
	return nil
}

type legacy struct {
	id, app, org uuid.UUID
	key, digest  string
	size         int64
}

func verify(content []byte, size int64, digest string) error {
	sum := sha256.Sum256(content)
	if int64(len(content)) != size || hex.EncodeToString(sum[:]) != digest {
		return errors.New("size or SHA-256 mismatch")
	}
	return nil
}

func migrate(ctx context.Context, db *pgxpool.Pool, store storage.Store, bucket, directory string, apply bool) error {
	rows, err := db.Query(ctx, `SELECT d.id,d.application_id,a.org_id,d.storage_key,d.sha256,d.size_bytes FROM application_documents d JOIN applications a ON a.id=d.application_id WHERE d.bucket IS NULL ORDER BY d.id`)
	if err != nil {
		return err
	}
	var items []legacy
	for rows.Next() {
		var d legacy
		if err := rows.Scan(&d.id, &d.app, &d.org, &d.key, &d.digest, &d.size); err != nil {
			rows.Close()
			return err
		}
		items = append(items, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Println("No legacy rows")
		return nil
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, d := range items {
		if d.key != path.Join(d.app.String(), d.id.String()) || d.size < 0 || d.size > limit {
			return fmt.Errorf("invalid legacy metadata: %s", d.id)
		}
		f, err := root.Open(d.key)
		if err != nil {
			return err
		}
		content, err := io.ReadAll(io.LimitReader(f, limit+1))
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err := verify(content, d.size, d.digest); err != nil {
			return fmt.Errorf("legacy %s: %w", d.id, err)
		}
		if !apply {
			fmt.Println("verified legacy", d.id)
			continue
		}
		key := path.Join("org", d.org.String(), "applications", d.app.String(), "documents", d.id.String())
		ref := storage.Ref{Bucket: bucket, Key: key}
		mime := mimetype.Detect(content).String()
		if err := store.Put(ctx, storage.Object{Ref: ref, Content: content, ContentType: mime, SHA256Hex: d.digest}); err != nil {
			return err
		}
		body, info, err := store.Open(ctx, ref)
		if err != nil {
			return err
		}
		copied, err := io.ReadAll(io.LimitReader(body, limit+1))
		closeErr = body.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if info.Size != d.size {
			return fmt.Errorf("S3 size mismatch: %s", d.id)
		}
		if err := verify(copied, d.size, d.digest); err != nil {
			return fmt.Errorf("S3 %s: %w", d.id, err)
		}
		tag, err := db.Exec(ctx, `UPDATE application_documents SET bucket=$2,storage_key=$3,content_type=$4 WHERE id=$1 AND bucket IS NULL AND storage_key=$5 AND sha256=$6 AND size_bytes=$7`, d.id, bucket, key, mime, d.key, d.digest, d.size)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("legacy metadata changed: %s", d.id)
		}
		fmt.Println("migrated", d.id)
	}
	return nil
}

// Run with all document writers stopped. Never delete unknown key formats or
// keys referenced by a document or an incomplete deletion job.
func reconcile(ctx context.Context, db *pgxpool.Pool, store *storage.S3Store, bucket string, apply bool) error {
	objects, err := store.List(ctx, bucket, "org/")
	if err != nil {
		return err
	}
	for _, item := range objects {
		parts := strings.Split(item.Key, "/")
		if len(parts) != 6 || parts[0] != "org" || parts[2] != "applications" || parts[4] != "documents" {
			continue
		}
		org, e1 := uuid.Parse(parts[1])
		app, e2 := uuid.Parse(parts[3])
		doc, e3 := uuid.Parse(parts[5])
		if e1 != nil || e2 != nil || e3 != nil || org == uuid.Nil || app == uuid.Nil || doc == uuid.Nil {
			continue
		}
		var referenced bool
		err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM application_documents WHERE bucket=$1 AND storage_key=$2) OR EXISTS(SELECT 1 FROM document_delete_jobs WHERE bucket=$1 AND object_key=$2 AND completed_at IS NULL)`, bucket, item.Key).Scan(&referenced)
		if err != nil {
			return err
		}
		if referenced {
			continue
		}
		fmt.Println("orphan candidate", item.Key)
		if apply {
			if err := store.Delete(ctx, item.Ref); err != nil {
				return err
			}
			fmt.Println("removed", item.Key)
		}
	}
	return nil
}
