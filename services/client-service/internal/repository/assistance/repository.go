package assistance

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/counterofferroute"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Repository struct {
	db                   *pgxpool.Pool
	requirePartnerOrigin bool
}

func (r *Repository) RequirePartnerOrigin() { r.requirePartnerOrigin = true }

func New(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func (r *Repository) CreateNeed(ctx context.Context, cmd model.AssistanceCommand, input api.CreateNeed) (api.Need, error) {
	return execute(ctx, r.db, cmd, "needs", http.StatusCreated, input, nil, func(tx pgx.Tx) (api.Need, error) {
		need := api.Need{
			NeedId: uuid.New(), NeedVersion: 1,
			Purpose: input.Purpose, PurposeDescription: input.PurposeDescription,
			RequestedAmountKopecks: input.RequestedAmountKopecks, RequestedTermMonths: input.RequestedTermMonths,
			MaxPaymentKopecks: input.MaxPaymentKopecks, MinimumUsefulAmountKopecks: input.MinimumUsefulAmountKopecks,
		}
		_, err := tx.Exec(ctx, `INSERT INTO credit_needs (
			id, org_id, purpose, purpose_description, requested_amount_kopecks,
			requested_term_months, max_payment_kopecks, minimum_useful_amount_kopecks
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, need.NeedId, cmd.Actor.OrgID, input.Purpose,
			input.PurposeDescription, input.RequestedAmountKopecks, input.RequestedTermMonths,
			input.MaxPaymentKopecks, input.MinimumUsefulAmountKopecks)
		return need, err
	})
}

const fields = `id, request_id, org_id, need_id, application_id, request_version, consent_version, created_at, closed_at, close_reason`

const mutationFields = fields + ", NULL::jsonb, NULL::timestamptz"

func scan(row pgx.Row) (api.Assistance, error) {
	var a api.Assistance
	err := row.Scan(&a.AssistanceId, &a.AssistanceRequestId, &a.OrgId, &a.Scope.NeedId, &a.Scope.ApplicationId, &a.RequestVersion, &a.ConsentVersion, &a.CreatedAt, &a.ClosedAt, &a.CloseReason, &a.Assignment, &a.AssignmentProjectionUpdatedAt)
	a.Lifecycle = api.AssistanceLifecycleOPEN
	if a.ClosedAt != nil {
		a.Lifecycle = api.AssistanceLifecycleCLOSED
	}
	return a, err
}

const assistanceRead = `SELECT ` + fields + `, state.snapshot, state.updated_at
        FROM client_assistances a
        LEFT JOIN LATERAL (
            SELECT snapshot, updated_at FROM client_assignment_states
            WHERE assistance_id = a.id
            ORDER BY offered_at DESC, assignment_id DESC LIMIT 1
        ) state ON a.closed_at IS NULL`

func (r *Repository) Get(ctx context.Context, org, id uuid.UUID) (api.Assistance, error) {
	a, err := scan(r.db.QueryRow(ctx, assistanceRead+` WHERE a.org_id = $1 AND a.id = $2`, org, id))
	return a, notFound(err)
}

func (r *Repository) List(ctx context.Context, org uuid.UUID, application, after *uuid.UUID, limit int) ([]api.Assistance, error) {
	var createdAt *time.Time
	if after != nil {
		err := r.db.QueryRow(ctx, `SELECT created_at FROM client_assistances
			WHERE org_id = $1 AND id = $2 AND ($3::uuid IS NULL OR application_id = $3)`,
			org, after, application).Scan(&createdAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrInvalidAssistancePage
		}
		if err != nil {
			return nil, err
		}
	}
	rows, err := r.db.Query(ctx, assistanceRead+`
		WHERE a.org_id = $1 AND ($2::uuid IS NULL OR a.application_id = $2)
			AND ($3::timestamptz IS NULL OR (a.created_at, a.id) < ($3, $4::uuid))
		ORDER BY a.created_at DESC, a.id DESC LIMIT $5`, org, application, createdAt, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (api.Assistance, error) { return scan(row) })
}

func (r *Repository) Request(ctx context.Context, cmd model.AssistanceCommand, input model.AssistanceRequest) (api.Assistance, error) {
	return execute(ctx, r.db, cmd, "assistance-requests", http.StatusCreated, input, checkRequestReplay, func(tx pgx.Tx) (api.Assistance, error) {
		scope, err := resolveScope(ctx, tx, cmd.Actor.OrgID, input)
		if err != nil {
			return api.Assistance{}, notFound(err)
		}
		if r.requirePartnerOrigin && scope.ApplicationId != nil {
			// The confirmed invitation creates the grant directly. A second request
			// must never enter the generic agent queue.
			var linked bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications WHERE org_id=$1 AND application_id=$2)`, cmd.Actor.OrgID, *scope.ApplicationId).Scan(&linked); err != nil {
				return api.Assistance{}, err
			}
			if !linked {
				return api.Assistance{}, domain.ErrAssistanceNotFound
			}
			return api.Assistance{}, domain.ErrAssistanceOpen
		}
		a, err := scan(tx.QueryRow(ctx, `INSERT INTO client_assistances(id,request_id,org_id,need_id,application_id,requested_by,consent_version)
        VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING RETURNING `+mutationFields, uuid.New(), uuid.New(), cmd.Actor.OrgID, scope.NeedId, scope.ApplicationId, cmd.Actor.UserID, input.ConsentVersion))
		if errors.Is(err, pgx.ErrNoRows) {
			return a, domain.ErrAssistanceOpen
		}
		if err != nil {
			return a, err
		}
		return a, recordEvent(ctx, tx, a, cmd.Key, nil)
	})
}

func resolveScope(ctx context.Context, tx pgx.Tx, org uuid.UUID, input model.AssistanceRequest) (api.Scope, error) {
	if input.ApplicationID != nil {
		return fromDraft(ctx, tx, org, *input.ApplicationID, *input.ExpectedApplicationVersion)
	}
	scope := api.Scope{NeedId: *input.NeedID}
	var version int64
	var draftVersion *int64
	err := tx.QueryRow(ctx, `SELECT version,source_application_id,source_application_version FROM credit_needs WHERE org_id=$1 AND id=$2`, org, scope.NeedId).Scan(&version, &scope.ApplicationId, &draftVersion)
	if err != nil {
		return scope, err
	}
	if scope.ApplicationId != nil {
		if err = lockDraft(ctx, tx, org, *scope.ApplicationId, *draftVersion); err != nil {
			return scope, err
		}
	}
	err = tx.QueryRow(ctx, `SELECT version FROM credit_needs WHERE org_id=$1 AND id=$2 FOR UPDATE`, org, scope.NeedId).Scan(&version)
	if err == nil && version != *input.ExpectedNeedVersion {
		return scope, domain.ErrAssistanceVersion
	}
	return scope, err
}

func lockDraft(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, expected int64) error {
	var version int64
	var state string
	err := tx.QueryRow(ctx, `SELECT version,status FROM applications WHERE org_id=$1 AND id=$2 FOR UPDATE`, org, id).Scan(&version, &state)
	if err != nil {
		return err
	}
	if state != "DRAFT" {
		return domain.ErrAssistanceDraft
	}
	if version != expected {
		return domain.ErrAssistanceVersion
	}
	return nil
}

func fromDraft(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, expected int64) (api.Scope, error) {
	scope := api.Scope{ApplicationId: &id}
	if err := lockDraft(ctx, tx, org, id, expected); err != nil {
		return scope, err
	}
	err := tx.QueryRow(ctx, `INSERT INTO credit_needs AS n(id,org_id,source_application_id,source_application_version,product_id,purpose,purpose_description,requested_amount_kopecks,requested_term_months,max_payment_kopecks,minimum_useful_amount_kopecks)
        SELECT $1,org_id,id,version,product_id,purpose_tag,nullif(purpose_description,''),requested_amount_kopecks,requested_term_months,
        (assessment_input #>> '{preferences,max_payment_kopecks}')::bigint,(assessment_input #>> '{preferences,minimum_useful_amount_kopecks}')::bigint
        FROM applications WHERE id=$2 AND org_id=$3
        ON CONFLICT(source_application_id) DO UPDATE SET source_application_version=excluded.source_application_version,
        version=n.version+CASE WHEN n.source_application_version=excluded.source_application_version THEN 0 ELSE 1 END,
        product_id=excluded.product_id,purpose=excluded.purpose,purpose_description=excluded.purpose_description,
        requested_amount_kopecks=excluded.requested_amount_kopecks,requested_term_months=excluded.requested_term_months,
        max_payment_kopecks=excluded.max_payment_kopecks,minimum_useful_amount_kopecks=excluded.minimum_useful_amount_kopecks
        RETURNING id`, uuid.New(), id, org).Scan(&scope.NeedId)
	return scope, err
}

type transaction interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func (r *Repository) Cancel(ctx context.Context, cmd model.AssistanceCommand, id uuid.UUID, version int64) (api.Assistance, error) {
	return execute(ctx, r.db, cmd, "cancel/"+id.String(), http.StatusOK, version, nil, func(tx pgx.Tx) (api.Assistance, error) {
		a, err := scan(tx.QueryRow(ctx, "SELECT "+mutationFields+" FROM client_assistances WHERE org_id=$1 AND id=$2 FOR UPDATE", cmd.Actor.OrgID, id))
		if err != nil {
			return a, notFound(err)
		}
		if a.RequestVersion != version {
			return a, domain.ErrAssistanceVersion
		}
		if a.ClosedAt != nil {
			return a, domain.ErrAssistanceClosed
		}
		return closeRequest(ctx, tx, a.AssistanceId, api.AssistanceCloseReasonCLIENTCANCELLED, cmd.Key)
	})
}

func CloseDraft(ctx context.Context, tx transaction, org, application uuid.UUID) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM client_assistances WHERE org_id=$1 AND application_id=$2 AND closed_at IS NULL FOR UPDATE`, org, application).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = closeRequest(ctx, tx, id, api.AssistanceCloseReasonDRAFTDELETED, application)
	return err
}

func closeRequest(ctx context.Context, tx transaction, id uuid.UUID, reason api.AssistanceCloseReason, correlation uuid.UUID) (api.Assistance, error) {
	a, err := scan(tx.QueryRow(ctx, `UPDATE client_assistances SET request_version=request_version+1,closed_at=clock_timestamp(),close_reason=$2 WHERE id=$1 RETURNING `+mutationFields, id, reason))
	if err != nil {
		return a, err
	}
	for _, table := range []string{"assistance_recommendations", "assistance_change_sets"} {
		query := `UPDATE ` + table + ` SET snapshot=jsonb_set(jsonb_set(snapshot,'{status}','"CANCELLED"'),'{version}',to_jsonb((snapshot->>'version')::bigint+1)) WHERE assistance_id=$1 AND snapshot->>'status'='AWAITING_CLIENT'`
		if _, err := tx.Exec(ctx, query, id); err != nil {
			return a, err
		}
	}
	if _, err := tx.Exec(ctx, `WITH removed AS (DELETE FROM assistance_prepared_documents WHERE assistance_id=$1 AND applied_at IS NULL RETURNING storage_bucket,storage_key) UPDATE document_objects o SET delete_requested_at=now() FROM removed d WHERE o.bucket=d.storage_bucket AND o.object_key=d.storage_key`, id); err != nil {
		return a, err
	}
	if a.Scope.ApplicationId != nil {
		if err := WithdrawPartnerDelegations(ctx, tx, *a.Scope.ApplicationId); err != nil {
			return a, err
		}
	}
	g := api.Grant{}
	err = tx.QueryRow(ctx, "UPDATE client_assistance_grants SET revoked_at=clock_timestamp(),version=version+1 WHERE assistance_id=$1 AND revoked_at IS NULL RETURNING id,version,assignment_id,agent_id,activated_at", id).Scan(&g.GrantId, &g.GrantVersion, &g.AssignmentId, &g.AgentId, &g.ActivatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, recordEvent(ctx, tx, a, correlation, nil)
	}
	if err != nil {
		return a, err
	}
	return a, recordEvent(ctx, tx, a, correlation, &g)
}

func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrAssistanceNotFound
	}
	return err
}

// WithdrawPartnerDelegations updates both the live borrower/agent view and the
// bank's routing projection on an assistance closure or reassignment.
func WithdrawPartnerDelegations(ctx context.Context, tx transaction, app uuid.UUID) error {
	if err := counterofferroute.Block(ctx, tx, app); err != nil {
		return err
	}
	var items []struct {
		ID       string `json:"requirement_id"`
		Revision int64  `json:"revision"`
		Version  int64  `json:"version"`
	}
	err := tx.QueryRow(ctx, `WITH removed AS (
	    UPDATE partner_collection_tasks SET delegated_agent=NULL,version=version+1
	    WHERE application_id=$1 AND delegated_agent IS NOT NULL RETURNING requirement_id,revision,version
	) SELECT COALESCE(jsonb_agg(to_jsonb(removed)),'[]'::jsonb) FROM removed`, app).Scan(&items)
	if err != nil {
		return err
	}
	for _, v := range items {
		msg := &partnerpb.CollectionRouted{ApplicationId: app.String(), RequirementId: v.ID, RequestRevision: v.Revision, TaskVersion: v.Version, Recipient: partnerpb.CollectionRouted_BORROWER_DIRECT}
		if err := partnerstream.Enqueue(ctx, tx, "partner.intake.client", &partnerpb.PartnerEvent{AggregateId: app.String(), Payload: &partnerpb.PartnerEvent_CollectionRouted{CollectionRouted: msg}}); err != nil {
			return err
		}
	}
	return nil
}
