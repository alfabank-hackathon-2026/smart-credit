package publicstate

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/events/loanstate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

func Publish(ctx context.Context, q transaction.Queryer, eventID, caseID any, version int64, payload []byte) (pgconn.CommandTag, error) {
	event := new(eventspb.Event)
	if err := proto.Unmarshal(payload, event); err != nil {
		return pgconn.CommandTag{}, err
	}
	if state := event.GetApplicationPublicStatePublished(); state != nil && state.Status == eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION {
		// Waiting remains neutral even if a caller attached an old snapshot.
		// Do not read assessment, loan or security enrichment for this state.
		event.Payload = &eventspb.Event_ApplicationPublicStatePublished{ApplicationPublicStatePublished: &eventspb.ApplicationPublicStatePublished{
			Status:     eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION,
			StageLabel: "Условия согласовываются",
		}}
		var err error
		payload, err = proto.Marshal(event)
		if err != nil {
			return pgconn.CommandTag{}, err
		}
	} else if state != nil {
		var data []byte
		err := q.QueryRow(ctx, `SELECT a.public_result FROM assessments a JOIN cases c ON c.id=a.case_id WHERE c.id=$1 AND a.input_revision=c.scoring_input_revision AND a.assessment_generation=c.assessment_generation`, caseID).Scan(&data)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return pgconn.CommandTag{}, err
		}
		state.AssessmentJson = data
		var loanID *string
		err = q.QueryRow(ctx, "SELECT loan_id::text FROM cases WHERE id=$1", caseID).Scan(&loanID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return pgconn.CommandTag{}, err
		}
		state.LoanId = loanID
		state.Securities = nil
		rows, err := q.Query(ctx, "SELECT id,submission,status,public_reason FROM application_securities WHERE application_id=$1 ORDER BY position,id", caseID)
		if err != nil {
			return pgconn.CommandTag{}, err
		}
		for rows.Next() {
			var item domain.Security
			var raw []byte
			var id uuid.UUID
			var status string
			var reason *string
			if err = rows.Scan(&id, &raw, &status, &reason); err != nil {
				rows.Close()
				return pgconn.CommandTag{}, err
			}
			if err = json.Unmarshal(raw, &item); err != nil {
				rows.Close()
				return pgconn.CommandTag{}, err
			}
			item.ID = id
			item.Status = status
			item.PublicReason = reason
			public, convertErr := loanstate.Security(item)
			if convertErr != nil {
				rows.Close()
				return pgconn.CommandTag{}, convertErr
			}
			state.Securities = append(state.Securities, public)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return pgconn.CommandTag{}, err
		}

		payload, err = proto.Marshal(event)
		if err != nil {
			return pgconn.CommandTag{}, err
		}
	}
	traceparent, tracestate := telemetry.TraceHeaders(ctx)
	return q.Exec(ctx, `INSERT INTO outbox(event_id,aggregate_id,aggregate_version,event_type,payload,traceparent,tracestate) VALUES($1,$2,$3,'ApplicationPublicStatePublished',$4,$5,$6)`, eventID, caseID, version, payload, traceparent, tracestate)
}
