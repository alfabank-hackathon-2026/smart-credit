package partnerintake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated/origination"
)

// List returns the bank's confirmed handoffs that still precede formal submission.
func (r *Repository) List(ctx context.Context, limit int, cursor string) (origination.BankPartnerIntakePage, error) {
	p := origination.BankPartnerIntakePage{Items: []origination.BankPartnerIntakeItem{}}
	if limit < 1 || limit > 100 {
		return p, ErrInvalid
	}
	after := uuid.Nil
	if cursor != "" {
		b, e := base64.RawURLEncoding.DecodeString(cursor)
		if e != nil {
			return p, ErrInvalid
		}
		after, e = uuid.FromBytes(b)
		if e != nil {
			return p, ErrInvalid
		}
	}
	rows, err := r.db.Query(ctx, `
		SELECT p.application_id, p.dossier_version, p.received_at,
		       NULLIF(p.collection #>> '{supplied_fields,company,name}', ''),
		       NULLIF(p.collection #>> '{supplied_fields,company,inn}', ''),
		       product.name
		FROM partner_intakes p
		LEFT JOIN products product ON product.id = p.product_id AND product.version = p.product_version
		WHERE p.application_id > $1 AND NOT EXISTS (SELECT 1 FROM cases c WHERE c.id = p.application_id)
		ORDER BY p.application_id LIMIT $2`, after, limit+1)
	if err != nil {
		return p, err
	}
	defer rows.Close()
	for rows.Next() {
		var item origination.BankPartnerIntakeItem
		if err = rows.Scan(&item.ApplicationId, &item.DossierVersion, &item.ReceivedAt,
			&item.CompanyName, &item.CompanyInn, &item.ProductName); err != nil {
			return p, err
		}
		if len(p.Items) == limit {
			last := p.Items[limit-1].ApplicationId
			next := base64.RawURLEncoding.EncodeToString(last[:])
			p.NextCursor = &next
			break
		}
		p.Items = append(p.Items, item)
	}
	return p, rows.Err()
}

func (r *Repository) Request(ctx context.Context, app, actor, key uuid.UUID, item partner.CollectionItemSpec) (partner.BankCollectionTask, error) {
	var result partner.BankCollectionTask
	if e := partnercheck.Validate(item); e != nil || actor == uuid.Nil || key == uuid.Nil {
		return result, ErrInvalid
	}
	input, err := json.Marshal(item)
	if err != nil {
		return result, err
	}
	hash := sha256.Sum256(input)
	route := "/backoffice/applications/" + app.String() + "/partner-collection/requests"
	err = pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
		view, e := load(ctx, tx, app, true)
		if e != nil {
			return e
		}
		var saved []byte
		e = tx.QueryRow(ctx, `SELECT request_hash,response_body FROM idempotency_keys WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3`, actor, route, key).Scan(&saved, &result)
		if e == nil {
			if !bytes.Equal(saved, hash[:]) {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(e, pgx.ErrNoRows) {
			return e
		}
		if view.CollectionOptions == nil || !allows(*view.CollectionOptions, item) {
			return ErrInvalid
		}
		result = partner.BankCollectionTask{Item: item, Status: partner.BankCollectionTaskStatusOPEN, RequestRevision: 1}
		push := true
		index := len(view.Tasks)
		for i, old := range view.Tasks {
			if old.Item.RequirementId != item.RequirementId {
				continue
			}
			index = i
			if !reflect.DeepEqual(old.Item, item) {
				return ErrConflict
			}
			if old.Status == partner.BankCollectionTaskStatusOPEN {
				result = old
				push = false
			} else {
				result.RequestRevision = old.RequestRevision + 1
			}
			break
		}
		if push {
			if index == len(view.Tasks) {
				view.Tasks = append(view.Tasks, result)
			} else {
				view.Tasks[index] = result
			}
			if e = save(ctx, tx, view); e != nil {
				return e
			}
			if e = sendRequest(ctx, tx, app, result, key.String()); e != nil {
				return e
			}
		}
		_, e = tx.Exec(ctx, `INSERT INTO idempotency_keys(actor_id,route,idempotency_key,request_hash,response_status,response_body,expires_at)
 VALUES($1,$2,$3,$4,200,$5,now()+interval '24 hours')`, actor, route, key, hash[:], result)
		return e
	})
	return result, err
}
