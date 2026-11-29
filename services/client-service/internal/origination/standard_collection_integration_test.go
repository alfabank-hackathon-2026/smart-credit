package origination

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
)

func TestDocumentedCollectionAndCounterofferRevocation(t *testing.T) {
	f, id, _ := documentedFixture(t)
	if _, err := f.s.db.Exec(t.Context(), `UPDATE agent_representations SET revoked_at=now() WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	err := pgx.BeginFunc(t.Context(), f.s.db, func(tx pgx.Tx) error {
		l, err := lockLink(t.Context(), tx, f.caseID, true)
		if err != nil {
			return err
		}
		if l.authorize(model.Principal{Role: "AGENT", UserID: f.in.Identity.AgentId}, f.in.Identity.PartnerId) == nil {
			t.Fatal("revoked agent retained collection access")
		}
		// The borrower can still answer private requests after agency revocation.
		if err = l.authorize(model.Principal{Role: "CLIENT", OrgID: f.org}, uuid.Nil); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.authorize(t.Context(), uuid.New()); err == nil {
		t.Fatal("revoked agent authorized counteroffer")
	}
}

func TestMixedStandardRequestAnswersSendOnceWithoutConfirmation(t *testing.T) {
	f, _, user := documentedFixture(t)
	request := uuid.New()
	must := func(query string, args ...any) {
		t.Helper()
		if _, err := f.s.db.Exec(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	// The base counteroffer fixture intentionally has an incomplete company.
	// A submitted legacy application needs the ordinary validated financials.
	must(`UPDATE applications SET company_snapshot=company_snapshot || '{"revenue_12m":{"amount_kopecks":20000000,"currency":"RUB"},"profit_12m":{"amount_kopecks":5000000,"currency":"RUB"},"obligations":{"amount_kopecks":0,"currency":"RUB"}}'::jsonb WHERE id=$1`, f.app)
	must(`UPDATE applications SET status='NEEDS_INFO',submitted_at=now(),client_event_version=1 WHERE id=$1`, f.app)
	must(`UPDATE partner_applications SET allowed_items=ARRAY['form.term_months'],direct_items=ARRAY['field:APPLICATION_AMOUNT'] WHERE application_id=$1`, f.app)
	must(`INSERT INTO info_requests(id,application_id,message,required_fields,required_document_types,created_at,is_active) VALUES($1,$2,'bank request',ARRAY['APPLICATION_AMOUNT','APPLICATION_TERM_MONTHS'],'{}',now(),true)`, request, f.app)
	f.s.users = testUsers{"agent": {Role: "AGENT", UserID: f.in.Identity.AgentId}}
	// Membership is fenced by the ordinary agent-service endpoint. The fixture
	// avoids a remote service here while retaining all transactional checks.
	answer := func(who model.Principal, key, value string, agency bool) {
		t.Helper()
		var l linked
		if err := pgx.BeginFunc(t.Context(), f.s.db, func(tx pgx.Tx) error {
			var err error
			l, err = lockLink(t.Context(), tx, f.app, false)
			if err != nil {
				return err
			}
			return f.s.syncStandardTasks(t.Context(), tx, l)
		}); err != nil {
			t.Fatal(err)
		}
		var version int64
		if err := f.s.db.QueryRow(t.Context(), `SELECT version FROM partner_collection_tasks WHERE application_id=$1 AND requirement_id=$2`, f.app, key).Scan(&version); err != nil {
			t.Fatal(err)
		}
		// Call the exact item write and aggregate completion inside the same locks,
		// as mutate does, to assert mixed field aggregation independently of HTTP.
		err := pgx.BeginFunc(t.Context(), f.s.db, func(tx pgx.Tx) error {
			l, err := lockLink(t.Context(), tx, f.app, false)
			if err != nil {
				return err
			}
			if err = l.authorize(who, f.in.Identity.PartnerId); err != nil {
				return err
			}
			task, err := readTask(t.Context(), tx, f.app, key)
			if err != nil {
				return err
			}
			if agency && task.public(l).Recipient != api.CollectionTaskRecipientASSIGNEDAGENT {
				t.Fatal("agent received private position")
			}
			if err = f.s.answer(t.Context(), tx, l, task, who, upload{text: &value}); err != nil {
				return err
			}
			if _, err = tx.Exec(t.Context(), `UPDATE partner_collection_tasks SET answered=true,version=version+1 WHERE application_id=$1 AND requirement_id=$2 AND version=$3`, f.app, key, version); err != nil {
				return err
			}
			return f.s.completeStandardRequest(t.Context(), tx, l, request, who)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	answer(model.Principal{Role: "AGENT", UserID: f.in.Identity.AgentId}, "field:APPLICATION_TERM_MONTHS", "12", true)
	if n := f.count(t, `SELECT count(*) FROM outbox WHERE event_type='InfoProvided'`); n != 0 {
		t.Fatal("mixed answer sent before private position")
	}
	answer(model.Principal{Role: "CLIENT", UserID: user, OrgID: f.org}, "field:APPLICATION_AMOUNT", `{"amount_kopecks":12000000,"currency":"RUB"}`, false)
	if n := f.count(t, `SELECT count(*) FROM outbox WHERE event_type='InfoProvided'`); n != 1 {
		t.Fatalf("expected one automatic bank response, got %d", n)
	}
	const intakeEvents = `SELECT count(*) FROM partner_stream_outbox WHERE topic='partner.intake.client'`
	before := f.count(t, intakeEvents)
	err := pgx.BeginFunc(t.Context(), f.s.db, func(tx pgx.Tx) error {
		return assistance.WithdrawPartnerDelegations(t.Context(), tx, f.app)
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := f.count(t, intakeEvents); after != before {
		t.Fatal("closing an ordinary request emitted a partner intake event")
	}
	if n := f.count(t, `SELECT count(*) FROM partner_collection_tasks WHERE delegated_agent IS NOT NULL`); n != 0 {
		t.Fatal("ordinary request retained a delegation")
	}
}
