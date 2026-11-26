package assistance

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ReconcileTerminalHistory republishes legacy facts only when their bank event
// establishes the outcome. The original grant, agent and occurrence time are retained.
func (r *Repository) ReconcileTerminalHistory(ctx context.Context) error {
	for {
		var count int
		err := pgx.BeginFunc(ctx, r.db, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `
				WITH proven AS (
					SELECT m.id, CASE t.status WHEN 'DISBURSED' THEN 'APPLICATION_DISBURSED'
						ELSE 'APPLICATION_REJECTED' END AS stage
					FROM assistance_milestones m
					JOIN client_assistances s ON s.id=m.assistance_id AND s.close_reason='APPLICATION_TERMINAL'
					JOIN timeline_entries t ON t.event_id=m.resource_id AND t.application_id=m.application_id
						AND t.action='BANK_STATE'
					JOIN applications a ON a.id=m.application_id
					WHERE m.stage='APPLICATION_TERMINAL' AND (t.status='DISBURSED' OR
						(t.status='REJECTED' AND a.status='REJECTED' AND a.public_reason ~ '[^[:space:]]'
							AND EXISTS (SELECT 1 FROM processed_events e WHERE e.event_id=t.event_id
								AND e.topic='bank.events' AND e.aggregate_version=a.bank_event_version)))
					ORDER BY m.id LIMIT 100 FOR UPDATE OF m SKIP LOCKED
				)
				UPDATE assistance_milestones m SET stage=p.stage, snapshot=jsonb_set(m.snapshot,'{stage}',to_jsonb(p.stage))
				FROM proven p WHERE m.id=p.id RETURNING m.assistance_id, m.resource_id`)
			if err != nil {
				return err
			}
			type fact struct{ assistanceID, eventID uuid.UUID }
			facts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (fact, error) {
				var f fact
				err := row.Scan(&f.assistanceID, &f.eventID)
				return f, err
			})
			if err != nil {
				return err
			}
			for _, f := range facts {
				a, err := scan(tx.QueryRow(ctx, "SELECT "+mutationFields+" FROM client_assistances WHERE id=$1 FOR UPDATE", f.assistanceID))
				if err != nil {
					return err
				}
				if err := recordEvent(ctx, tx, a, f.eventID, nil); err != nil {
					return err
				}
			}
			count = len(facts)
			return nil
		})
		if err != nil {
			return fmt.Errorf("reconcile terminal assistance history: %w", err)
		}
		if count == 0 {
			return nil
		}
	}
}
