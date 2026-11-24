package loan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

var (
	ErrNotFound     = errors.New("loan not found")
	ErrInvalidPage  = errors.New("invalid loan page parameters")
	ErrSnapshotGone = errors.New("loan snapshot changed")
)

type Position struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

type cursor struct {
	Scope    string   `json:"scope"`
	Revision string   `json:"revision"`
	After    Position `json:"after"`
}

type Repository interface {
	List(context.Context, uuid.UUID, common.LoanStatus, *Position, int) ([]common.Loan, int64, error)
	Get(context.Context, uuid.UUID, uuid.UUID) (model.LoanSnapshot, error)
}

type Reader struct{ repo Repository }

func New(repo Repository) *Reader { return &Reader{repo: repo} }

func (r *Reader) List(ctx context.Context, orgID uuid.UUID, status common.LoanStatus, token *string, limit *int) (common.LoanPage, int64, error) {
	if status != "" && !status.Valid() {
		return common.LoanPage{}, 0, ErrInvalidPage
	}
	scope := orgID.String() + "/loans/" + string(status)
	size, previous, err := parsePage(scope, token, limit)
	if err != nil {
		return common.LoanPage{}, 0, err
	}
	var after *Position
	if previous != nil {
		after = &previous.After
	}
	rows, revision, err := r.repo.List(ctx, orgID, status, after, size+1)
	if err != nil {
		return common.LoanPage{}, 0, err
	}
	version := strconv.FormatInt(revision, 10)
	if previous != nil && previous.Revision != version {
		return common.LoanPage{}, 0, ErrSnapshotGone
	}
	items, next := finishPage(rows, size, scope, version, func(row common.Loan) Position {
		return Position{At: row.OpenedAt, ID: row.Id}
	})
	return common.LoanPage{Items: items, NextCursor: next}, revision, nil
}

func (r *Reader) Get(ctx context.Context, orgID, id uuid.UUID) (model.LoanSnapshot, error) {
	if id == uuid.Nil {
		return model.LoanSnapshot{}, ErrInvalidPage
	}
	return r.repo.Get(ctx, orgID, id)
}

func HistoryPage[T any](scope string, version int64, rows []T, token *string, limit *int, position func(T) Position) ([]T, *string, error) {
	size, previous, err := parsePage(scope, token, limit)
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(rows, func(a, b T) int { return compare(position(a), position(b)) })
	// Local pending requests can change between pages while the bank version stays the same.
	payload, err := json.Marshal(rows)
	if err != nil {
		return nil, nil, fmt.Errorf("fingerprint loan history: %w", err)
	}
	revision := fmt.Sprintf("%d:%x", version, sha256.Sum256(payload))
	if previous != nil {
		if previous.Revision != revision {
			return nil, nil, ErrSnapshotGone
		}
		first, found := slices.BinarySearchFunc(rows, previous.After, func(row T, key Position) int {
			return compare(position(row), key)
		})
		if !found {
			return nil, nil, ErrInvalidPage
		}
		rows = rows[first+1:]
	}
	items, next := finishPage(rows, size, scope, revision, position)
	return items, next, nil
}

func parsePage(scope string, token *string, limit *int) (int, *cursor, error) {
	size := 20
	if limit != nil {
		size = *limit
	}
	if size < 1 || size > 100 {
		return 0, nil, ErrInvalidPage
	}
	if token == nil {
		return size, nil, nil
	}
	if len(*token) > 1024 {
		return 0, nil, ErrInvalidPage
	}
	raw, err := base64.RawURLEncoding.DecodeString(*token)
	var previous cursor
	if err != nil || json.Unmarshal(raw, &previous) != nil || previous.Scope != scope ||
		previous.Revision == "" || previous.After.ID == uuid.Nil || previous.After.At.IsZero() {
		return 0, nil, ErrInvalidPage
	}
	return size, &previous, nil
}

func compare(a, b Position) int {
	if dateOrder := a.At.Compare(b.At); dateOrder != 0 {
		return dateOrder
	}
	return bytes.Compare(a.ID[:], b.ID[:])
}

func finishPage[T any](rows []T, size int, scope, revision string, position func(T) Position) ([]T, *string) {
	if rows == nil {
		rows = []T{}
	}
	if len(rows) <= size {
		return rows, nil
	}
	items := rows[:size]
	raw, _ := json.Marshal(cursor{Scope: scope, Revision: revision, After: position(items[size-1])})
	next := base64.RawURLEncoding.EncodeToString(raw)
	return items, &next
}
