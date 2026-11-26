package httpapi

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	events "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/bankevents"
	assistancerepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
)

func TestBankOutcomeInAssistanceHistory(t *testing.T) {
	for _, tc := range []struct {
		status events.ClientStatus
		reason string
		stage  string
	}{
		{events.ClientStatus_CLIENT_STATUS_DISBURSED, "", "APPLICATION_DISBURSED"},
		{events.ClientStatus_CLIENT_STATUS_REJECTED, "Недостаточно выручки", "APPLICATION_REJECTED"},
		{events.ClientStatus_CLIENT_STATUS_REJECTED, "  ", "APPLICATION_TERMINAL"},
		{events.ClientStatus_CLIENT_STATUS_CLOSED, "Клиент отозвал заявку", "APPLICATION_TERMINAL"},
	} {
		t.Run(tc.status.String()+"/"+tc.stage, func(t *testing.T) {
			f := newAssistanceFixture(t)
			app, _ := insertAssistanceDraft(t, f)
			body := fmt.Sprintf(`{"application_id":%q,"expected_application_version":2,"consent_version":1}`, app)
			a := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, "POST", requestPath, body, "client", uuid.New(), "", 201))
			in := activationInput(a)
			path := "/internal/client/assistances/" + a.AssistanceId.String() + "/activate-grant"
			callAssistance(t, accessRouter(f, in.AgentId), "POST", path, activationBody(t, in), "service", uuid.New(), "", 200)
			if _, err := f.db.Exec(t.Context(), `UPDATE applications SET status='SUBMITTED', submitted_at=now(),
				requested_term_months=12, client_event_version=1 WHERE id=$1`, app); err != nil {
				t.Fatal(err)
			}

			event := &events.Event{
				EventId: uuid.NewString(), AggregateId: app.String(), AggregateType: "APPLICATION",
				AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: uuid.NewString(),
				Payload: &events.Event_ApplicationPublicStatePublished{ApplicationPublicStatePublished: &events.ApplicationPublicStatePublished{
					Status: tc.status, PublicReason: tc.reason, StageLabel: "Итог банка",
				}},
			}
			projection := bankevents.NewProjection(f.db)
			for _, want := range []bool{true, false} {
				if applied, err := projection.Execute(t.Context(), event); err != nil || applied != want {
					t.Fatalf("project outcome: applied=%v, want %v, err=%v", applied, want, err)
				}
			}
			version := func() int64 {
				t.Helper()
				var v int64
				if err := f.db.QueryRow(t.Context(), "SELECT event_version FROM client_assistances WHERE id=$1", a.AssistanceId).Scan(&v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			before := version()
			facts := readAssistanceEvent(t, f.db, a.AssistanceId, before).GetAssistanceGrantRevoked().GetAssistance().GetMilestones()
			if len(facts) != 1 || facts[0].Stage != tc.stage || facts[0].AgentId != in.AgentId.String() {
				t.Fatalf("unexpected grant closure facts %v", facts)
			}

			// An older producer recorded only the generic stage for each of these results.
			if _, err := f.db.Exec(t.Context(), `UPDATE assistance_milestones SET stage='APPLICATION_TERMINAL',
				snapshot=jsonb_set(snapshot,'{stage}','"APPLICATION_TERMINAL"') WHERE assistance_id=$1`, a.AssistanceId); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := assistancerepo.New(f.db).ReconcileTerminalHistory(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			wantVersion := before
			if tc.stage != "APPLICATION_TERMINAL" {
				wantVersion++
				repaired := readAssistanceEvent(t, f.db, a.AssistanceId, wantVersion).GetAssistanceRequestCancelled().GetAssistance().GetMilestones()
				if len(repaired) != 1 || repaired[0].Stage != tc.stage || repaired[0].ResourceId != event.EventId || !repaired[0].OccurredAt.AsTime().Equal(facts[0].OccurredAt.AsTime()) {
					t.Fatalf("unexpected reconciled facts %v", repaired)
				}
			}
			if got := version(); got != wantVersion {
				t.Fatalf("published through version %d, want %d", got, wantVersion)
			}
		})
	}
}
