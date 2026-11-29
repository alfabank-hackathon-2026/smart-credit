package origination

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
)

type reviewFixture struct {
	privatePath, publicPath string
	s                       *Service
	app, caseID, org, help  uuid.UUID
	in                      api.InternalCounterofferDecision
	event                   *pb.PartnerEvent
	token                   string
}

func newReviewFixture(t *testing.T) reviewFixture {
	t.Helper()
	db := testutil.Postgres(t)
	ctx := t.Context()
	org, user, product := uuid.New(), uuid.New(), uuid.New()
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO companies(org_id,inn,name,okved,registered_at) VALUES($1,'7707083893','Demo','62.01','2020-01-02')`, org)
	mustExec(`INSERT INTO products(id,version,code,name,purpose_tags,min_amount_kopecks,max_amount_kopecks,min_term_months,max_term_months,required_document_types) VALUES($1,1,'DEMO','Demo',ARRAY['WORKING_CAPITAL'],100,100000000,1,36,'{}')`, product)
	store := testutil.Documents(t)
	draft, err := application.New(application.Adapt(db), store).Create(ctx, model.CreateApplicationParams{OrgID: org, UserID: user, ProductID: product, IdempotencyID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	caseID, partner, agent, assignment, need, help, grant := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	mustExec(`UPDATE applications SET status='TERMS_NEGOTIATION',requested_amount_kopecks=12000000,requested_term_months=2,purpose_tag='WORKING_CAPITAL',submitted_at=now(),client_event_version=1 WHERE id=$1`, draft.ID)
	mustExec(`INSERT INTO credit_needs(id,org_id,source_application_id,source_application_version,product_id) VALUES($1,$2,$3,1,$4)`, need, org, draft.ID, product)
	mustExec(`INSERT INTO client_assistances(id,request_id,org_id,need_id,application_id,requested_by,consent_version) VALUES($1,$2,$3,$4,$5,$6,1)`, help, uuid.New(), org, need, draft.ID, user)
	mustExec(`INSERT INTO client_assistance_grants(id,assistance_id,assignment_id,agent_id,org_id,need_id,application_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, grant, help, assignment, agent, org, need, draft.ID)
	mustExec(`INSERT INTO partner_applications(application_id,case_id,invitation_id,org_id,partner_id,originator_id,fixed_at,dossier_version,assistance_id,direct_items,allowed_items) VALUES($1,$2,$3,$4,$5,$6,now(),1,$7,'{}','{}')`, draft.ID, caseID, uuid.New(), org, partner, agent, help)
	// Agent decisions require a registered documentary authority, including for
	// historical partner links that predate representation_id.
	mustExec(`INSERT INTO borrower_mandates(org_id,user_id,verified_inn) VALUES($1,$2,'7707083893')`, org, user)
	mustExec(`INSERT INTO agent_representations(id,org_id,representative_user_id,partner_id,case_id,evidence_pdf,evidence_sha256,evidence_reference,allowed_items,verified_by,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,'signed test authority','{}',$8,now()+interval '1 day')`, uuid.New(), org, user, partner, caseID, []byte("%PDF-test"), strings.Repeat("0", 64), uuid.New())
	raw, err := os.ReadFile("../../../../api/examples/partner-counteroffer-review.json")
	if err != nil {
		t.Fatal(err)
	}
	var examples map[string]json.RawMessage
	if err = json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	event := new(pb.PartnerEvent)
	if err = protojson.Unmarshal(examples["bank_event"], event); err != nil {
		t.Fatal(err)
	}
	v := event.GetCounterofferStatePublished().Review
	// Use the complete, scheduled contract fixture, retaining only the first pending proposal.
	v.Version = 1
	v.Decisions = nil
	v.Revisions = v.Revisions[:1]
	v.Current = proto.Clone(v.Revisions[0]).(*pb.CounterofferRevision)
	expires := timestamppb.New(time.Now().Add(time.Hour))
	for _, r := range []*pb.CounterofferRevision{v.Current, v.Revisions[0]} {
		r.ApplicationId = draft.ID.String()
		r.CaseId = caseID.String()
		r.PartnerId = partner.String()
		r.Status = pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT
		r.FinalOfferId = nil
		r.ExpiresAt = expires
	}
	event.AggregateId = draft.ID.String()
	event.EventId = uuid.NewString()
	event.AggregateVersion = 1
	event.OccurredAt = timestamppb.Now()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	priv, pub := filepath.Join(dir, "private.pem"), filepath.Join(dir, "public.pem")
	if err = os.WriteFile(priv, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(pub, pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&key.PublicKey)}), 0o600); err != nil {
		t.Fatal(err)
	}
	verifier, err := partneridentity.NewVerifier(pub, "test", "agent-service", "client-service", "counteroffer-review")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := partneridentity.NewSigner(priv, "test", "agent-service", "client-service", "counteroffer-review")
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Token()
	if err != nil {
		t.Fatal(err)
	}
	svc := New(db, store, nil, nil, nil, "").WithCounteroffer(verifier, nil)
	f := reviewFixture{s: svc, app: draft.ID, caseID: caseID, org: org, help: help, event: event, token: token, privatePath: priv, publicPath: pub, in: api.InternalCounterofferDecision{Identity: api.CounterofferAgentIdentity{AgentId: agent, PartnerId: partner, AssignmentId: assignment, GrantId: grant, GrantVersion: 1}, Decision: api.CounterofferDecisionInput{NegotiationId: uuid.MustParse(v.Current.NegotiationId), ProposalVersion: v.Current.ProposalVersion, Action: "APPROVE"}}}
	if err = svc.HandleCounteroffer(ctx, event); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f reviewFixture) authorize(ctx context.Context, key uuid.UUID) (*pb.CounterofferDecision, error) {
	var d *pb.CounterofferDecision
	err := pgx.BeginFunc(ctx, f.s.db, func(tx pgx.Tx) error {
		var err error
		d, err = authorizeReview(ctx, tx, f.caseID, key, `"1"`, 1, f.in)
		return err
	})
	return d, err
}

func (f reviewFixture) count(t *testing.T, query string) int {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(t.Context(), query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAvailabilityWithoutClientLink(t *testing.T) {
	f := newReviewFixture(t)
	app := uuid.NewString()
	av := &pb.CounterofferAvailabilityChanged{
		ApplicationId: app, CaseId: uuid.NewString(), PartnerId: f.in.Identity.PartnerId.String(),
		Version: 1, BlockReason: pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_NO_ASSIGNEE,
		CheckedAt: timestamppb.Now(),
	}
	event := &pb.PartnerEvent{
		EventId: uuid.NewString(), AggregateId: app, AggregateVersion: 1,
		CorrelationId: uuid.NewString(), OccurredAt: timestamppb.Now(),
		Payload: &pb.PartnerEvent_CounterofferAvailabilityChanged{CounterofferAvailabilityChanged: av},
	}
	ctx := t.Context()
	if err := f.s.HandleEvent(ctx, event); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("fresh availability must wait for the link: %v", err)
	}
	av.CheckedAt = timestamppb.New(time.Now().Add(-2 * time.Minute))
	for range 2 {
		if err := f.s.HandleEvent(ctx, event); err != nil {
			t.Fatalf("expired availability for an unknown case blocked delivery: %v", err)
		}
	}
	if f.count(t, "SELECT count(*) FROM client_counteroffer_inbox WHERE topic='partner.counteroffer.agent'") != 0 {
		t.Fatal("unknown availability created a projection")
	}
	av.ApplicationId, event.AggregateId = f.app.String(), f.app.String()
	if err := f.s.HandleEvent(ctx, event); err == nil {
		t.Fatal("accepted mismatched case for a known application")
	}
	av.CaseId = f.caseID.String()
	if err := f.s.HandleEvent(ctx, event); err != nil {
		t.Fatalf("availability for the linked case: %v", err)
	}
	if f.count(t, "SELECT count(*) FROM client_counteroffer_inbox WHERE topic='partner.counteroffer.agent'") != 1 {
		t.Fatal("linked availability was skipped")
	}
}

func TestCounterofferDurableReplayAndBankResult(t *testing.T) {
	f := newReviewFixture(t)
	key := uuid.New()
	d, err := f.authorize(t.Context(), key)
	if err != nil || d.Result != pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_PENDING {
		t.Fatal(d, err)
	}
	// Discard the first response, just as on a network disconnect after commit.
	again, err := f.authorize(t.Context(), key)
	if err != nil || !proto.Equal(d, again) {
		t.Fatal("lost response replay", again, err)
	}
	if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 1 || f.count(t, `SELECT count(*) FROM partner_stream_outbox WHERE topic='partner.counteroffer.decisions'`) != 1 {
		t.Fatal("duplicate durable command")
	}
	changed := f
	comment := "different"
	changed.in.Decision.Comment = &comment
	if _, err = changed.authorize(t.Context(), key); !errors.Is(err, reviewKey) {
		t.Fatal("changed body", err)
	}
	err = pgx.BeginFunc(t.Context(), f.s.db, func(tx pgx.Tx) error {
		_, err := authorizeReview(t.Context(), tx, f.caseID, key, `"2"`, 2, f.in)
		return err
	})
	if !errors.Is(err, reviewKey) {
		t.Fatal("changed If-Match", err)
	}
	result := proto.Clone(f.event).(*pb.PartnerEvent)
	result.EventId = uuid.NewString()
	result.AggregateVersion = 2
	v := result.GetCounterofferStatePublished().Review
	v.Version = 2
	final := uuid.NewString()
	v.Current.Status = pb.CounterofferStatus_COUNTEROFFER_STATUS_APPROVED
	v.Current.FinalOfferId = &final
	v.Revisions[0] = proto.Clone(v.Current).(*pb.CounterofferRevision)
	applied := proto.Clone(d).(*pb.CounterofferDecision)
	applied.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_APPLIED
	applied.FinalOfferId = &final
	v.Decisions = []*pb.CounterofferDecision{applied}
	if err = f.s.HandleCounteroffer(t.Context(), result); err != nil {
		t.Fatal(err)
	}
	again, err = f.authorize(t.Context(), key)
	if err != nil || !proto.Equal(applied, again) {
		t.Fatal("late result replay", again, err)
	}
	if _, err = f.s.db.Exec(t.Context(), `UPDATE client_assistance_grants SET revoked_at=clock_timestamp(),version=version+1 WHERE id=$1`, f.in.Identity.GrantId); err != nil {
		t.Fatal(err)
	}
	if _, err = f.authorize(t.Context(), key); !errors.Is(err, reviewRevoked) {
		t.Fatal("receipt leaked after revoke", err)
	}
	if f.count(t, `SELECT count(*) FROM outbox WHERE event_type IN ('OfferAccepted','ContractSigned')`) != 0 {
		t.Fatal("agent approval acted for borrower")
	}
}

func TestCounterofferHTTPServiceIdentityAndLossRecovery(t *testing.T) {
	f := newReviewFixture(t)
	var lost atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && !lost.Swap(true) {
			record := httptest.NewRecorder()
			f.s.ServeHTTP(record, r)
			if record.Code != 202 {
				t.Errorf("initial commit: %d %s", record.Code, record.Body.String())
			}
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		f.s.ServeHTTP(w, r)
	}))
	defer server.Close()
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	path := server.URL + "/internal/client/partner-cases/" + f.caseID.String() + "/counteroffer-review/"
	for _, token := range []string{"", "public-user-token", f.token} {
		req, _ := http.NewRequest(http.MethodGet, path+"access", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		want := 401
		if token == f.token {
			want = 200
		}
		if res.StatusCode != want {
			t.Fatalf("identity: %d %s", res.StatusCode, data)
		}
	}
	body, _ := json.Marshal(f.in)
	key := uuid.NewString()
	var receipt api.CounterofferDecision
	for attempt := 0; attempt < 3; attempt++ {
		req, _ := http.NewRequest(http.MethodPost, path+"decisions", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+f.token)
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", `"1"`)
		res, err := client.Do(req)
		if attempt == 0 {
			if err == nil {
				res.Body.Close()
				t.Fatal("expected lost response")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var next api.CounterofferDecision
		err = json.NewDecoder(res.Body).Decode(&next)
		res.Body.Close()
		if err != nil || res.StatusCode != 202 || next.Result != "PENDING" {
			t.Fatal(res.StatusCode, next, err)
		}
		if receipt.DecisionId != uuid.Nil && next.DecisionId != receipt.DecisionId {
			t.Fatal("new decision on retry")
		}
		receipt = next
	}
}

func TestCounterofferConcurrentCommands(t *testing.T) {
	f := newReviewFixture(t)
	key := uuid.New()
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := f.authorize(t.Context(), key)
			if err != nil {
				errs <- err
				return
			}
			ids <- d.DecisionId
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	first := ""
	for id := range ids {
		if first != "" && id != first {
			t.Fatal("parallel retries allocated decisions")
		}
		first = id
	}
	if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 1 {
		t.Fatal("duplicate commands")
	}
	// Different keys are separate authorized commands. The bank serializes their
	// application against its own review version and can release only one offer.
	separate := make(chan *pb.CounterofferDecision, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := f.authorize(t.Context(), uuid.New())
			if err != nil {
				t.Error(err)
				return
			}
			separate <- d
		}()
	}
	wg.Wait()
	close(separate)
	unique := map[string]bool{}
	for d := range separate {
		unique[d.DecisionId] = true
	}
	if len(unique) != 2 || f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 3 {
		t.Fatal("parallel independent commands were conflated")
	}
}

func TestCounterofferRevokeOrdersAgainstCommandCommit(t *testing.T) {
	for _, grantFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "revoke_before_commit", false: "revoke_after_commit"}[grantFirst], func(t *testing.T) {
			f := newReviewFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			tx, err := f.s.db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			done := make(chan error, 1)
			if grantFirst {
				if _, err = tx.Exec(ctx, `UPDATE client_assistance_grants SET revoked_at=clock_timestamp(),version=version+1 WHERE id=$1`, f.in.Identity.GrantId); err != nil {
					t.Fatal(err)
				}
				go func() { _, err := f.authorize(ctx, uuid.New()); done <- err }()
			} else {
				if _, err = authorizeReview(ctx, tx, f.caseID, uuid.New(), `"1"`, 1, f.in); err != nil {
					t.Fatal(err)
				}
				go func() {
					_, err := f.s.db.Exec(ctx, `UPDATE client_assistance_grants SET revoked_at=clock_timestamp(),version=version+1 WHERE id=$1`, f.in.Identity.GrantId)
					done <- err
				}()
			}
			select {
			case err := <-done:
				t.Fatal("operation failed to wait on real database lock", err)
			case <-time.After(75 * time.Millisecond):
			}
			if err = tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			err = <-done
			if grantFirst && !errors.Is(err, reviewRevoked) || !grantFirst && err != nil {
				t.Fatal("commit order", err)
			}
			want := 1
			if grantFirst {
				want = 0
			}
			if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != want {
				t.Fatal("wrong command count")
			}
		})
	}
}

func TestCounterofferAssistanceClosureBlocksReplayAndRoute(t *testing.T) {
	f := newReviewFixture(t)
	_, err := assistance.New(f.s.db).Cancel(t.Context(), model.AssistanceCommand{Actor: model.Principal{OrgID: f.org, UserID: uuid.New()}, Key: uuid.New()}, f.help, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.authorize(t.Context(), uuid.New()); !errors.Is(err, reviewRevoked) {
		t.Fatal("closed assistance authorized", err)
	}
	var payload []byte
	if err = f.s.db.QueryRow(t.Context(), `SELECT payload FROM partner_stream_outbox WHERE topic='partner.counteroffer.client' ORDER BY seq DESC LIMIT 1`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	e := new(pb.PartnerEvent)
	if err = proto.Unmarshal(payload, e); err != nil {
		t.Fatal(err)
	}
	r := e.GetCounterofferRouted()
	if r.Review != nil || r.Route.Recipient != pb.CounterofferRoute_BLOCKED {
		t.Fatal("closure route leaked terms")
	}
}

func TestCounterofferEventMonotonicityAndNoGrantRestoration(t *testing.T) {
	f := newReviewFixture(t)
	ctx := t.Context()
	agent := f.in.Identity.AgentId.String()
	availability := &pb.CounterofferAvailabilityChanged{ApplicationId: f.app.String(), CaseId: f.caseID.String(), PartnerId: f.in.Identity.PartnerId.String(), AccessRevision: 0, Version: 1, AssignedAgentId: &agent, Available: true, CheckedAt: timestamppb.Now()}
	event := &pb.PartnerEvent{EventId: uuid.NewString(), AggregateId: f.app.String(), AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: uuid.NewString(), Payload: &pb.PartnerEvent_CounterofferAvailabilityChanged{CounterofferAvailabilityChanged: availability}}
	if err := f.s.HandleCounteroffer(ctx, event); err != nil {
		t.Fatal(err)
	}
	route := func() *pb.CounterofferRouted {
		t.Helper()
		var b []byte
		if err := f.s.db.QueryRow(ctx, `SELECT payload FROM partner_stream_outbox WHERE topic='partner.counteroffer.client' ORDER BY seq DESC LIMIT 1`).Scan(&b); err != nil {
			t.Fatal(err)
		}
		e := new(pb.PartnerEvent)
		if err := proto.Unmarshal(b, e); err != nil {
			t.Fatal(err)
		}
		return e.GetCounterofferRouted()
	}
	initial := route()
	if initial.Review == nil || initial.Route.GetAssignedAgentId() != agent {
		t.Fatal("live employee did not receive safe review")
	}
	// New checked_at at the same availability version is a fresh observation, not a reassignment.
	next := proto.Clone(event).(*pb.PartnerEvent)
	next.EventId = uuid.NewString()
	next.AggregateVersion = 2
	next.GetCounterofferAvailabilityChanged().CheckedAt = timestamppb.Now()
	if err := f.s.HandleCounteroffer(ctx, next); err != nil {
		t.Fatal(err)
	}
	if route().Route.Version != initial.Route.Version {
		t.Fatal("checked_at changed routing authority")
	}
	corrupted := proto.Clone(next).(*pb.PartnerEvent)
	corrupted.GetCounterofferAvailabilityChanged().Available = false
	corrupted.GetCounterofferAvailabilityChanged().BlockReason = pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_MEMBERSHIP_INACTIVE
	if err := f.s.HandleCounteroffer(ctx, corrupted); !errors.Is(err, reviewKey) {
		t.Fatal("changed event payload", err)
	}
	if _, err := f.s.db.Exec(ctx, `UPDATE client_assistance_grants SET revoked_at=clock_timestamp(),version=version+1 WHERE id=$1`, f.in.Identity.GrantId); err != nil {
		t.Fatal(err)
	}
	next.EventId = uuid.NewString()
	next.AggregateVersion = 3
	next.GetCounterofferAvailabilityChanged().Version = 2
	if err := f.s.HandleCounteroffer(ctx, next); err != nil {
		t.Fatal(err)
	}
	blocked := route()
	if blocked.Review != nil || blocked.Route.BlockReason != pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_GRANT_REVOKED {
		t.Fatal("availability resurrected revoked grant")
	}
	late := proto.Clone(f.event).(*pb.PartnerEvent)
	late.EventId = uuid.NewString()
	late.AggregateVersion = 2
	// A late financial snapshot cannot replace the client-owned blocked route.
	if err := f.s.HandleCounteroffer(ctx, late); err != nil {
		t.Fatal(err)
	}
	if route().Review != nil || route().Route.Version != blocked.Route.Version {
		t.Fatal("late bank route restored access")
	}
	if err := f.s.HandleCounteroffer(ctx, f.event); err != nil {
		t.Fatal("exact transport replay", err)
	}
}

func TestCounterofferNoReactivationOfStaleTerms(t *testing.T) {
	f := newReviewFixture(t)
	ctx := t.Context()
	key := uuid.New()
	d, err := f.authorize(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	next := proto.Clone(f.event).(*pb.PartnerEvent)
	next.EventId = uuid.NewString()
	next.AggregateVersion = 2
	v := next.GetCounterofferStatePublished().Review
	v.Version = 2
	d.Result = pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE
	v.Decisions = []*pb.CounterofferDecision{d}
	if err = f.s.HandleCounteroffer(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, err = f.authorize(ctx, uuid.New()); !errors.Is(err, reviewVersion) {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(ctx, f.s.db, func(tx pgx.Tx) error {
		_, err := authorizeReview(ctx, tx, f.caseID, uuid.New(), `"2"`, 2, f.in)
		return err
	})
	if !errors.Is(err, reviewState) {
		t.Fatal("stale proposal became approvable", err)
	}
	// A higher snapshot must retain the irreversible terminal outcome.
	next.EventId = uuid.NewString()
	next.AggregateVersion = 3
	v.Version = 3
	v.Decisions = nil
	if err = f.s.HandleCounteroffer(ctx, next); !errors.Is(err, reviewVersion) {
		t.Fatal("lost immutable decision", err)
	}
}

func TestCounterofferClientTransactionRollsBackWithOutboxFailure(t *testing.T) {
	f := newReviewFixture(t)
	if _, err := f.s.db.Exec(t.Context(), `ALTER TABLE partner_stream_outbox ADD CONSTRAINT test_no_decisions CHECK(topic<>'partner.counteroffer.decisions')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.authorize(t.Context(), uuid.New()); err == nil {
		t.Fatal("command committed without outbox")
	}
	if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 0 {
		t.Fatal("command escaped rolled back outbox transaction")
	}
}

func TestCounterofferScopeSpecificJWTAndClosedDependencies(t *testing.T) {
	f := newReviewFixture(t)
	for _, config := range [][3]string{{"agent-service", "client-service", "linked-case-access"}, {"agent-service", "agent-service", "counteroffer-review"}, {"client-service", "client-service", "counteroffer-review"}} {
		signer, err := partneridentity.NewSigner(f.privatePath, "test", config[0], config[1], config[2])
		if err != nil {
			t.Fatal(err)
		}
		token, err := signer.Token()
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/internal/client/partner-cases/"+f.caseID.String()+"/counteroffer-review/access", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		f.s.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatal("wrong service scope admitted", w.Code)
		}
	}
	f.s.reviewVerifier = nil
	req := httptest.NewRequest("GET", "/internal/client/partner-cases/"+f.caseID.String()+"/counteroffer-review/access", nil)
	req.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	f.s.ServeHTTP(w, req)
	if w.Code != 503 {
		t.Fatal("missing verifier did not close access", w.Code)
	}
}

func TestCounterofferReconcileHTTPOutsideLocksAndFailureCannotRestoreFromCache(t *testing.T) {
	f := newReviewFixture(t)
	ctx := t.Context()
	signer, err := partneridentity.NewSigner(f.privatePath, "test", "client-service", "agent-service", "counteroffer-availability")
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := partneridentity.NewVerifier(f.publicPath, "test", "client-service", "agent-service", "counteroffer-availability")
	if err != nil {
		t.Fatal(err)
	}
	var failed atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifier.Verify(r.Header.Get("Authorization")[7:]) {
			w.WriteHeader(401)
			return
		}
		if failed.Load() {
			w.WriteHeader(503)
			return
		}
		// NOWAIT proves client locks are not held during the reverse HTTP check.
		tx, err := f.s.db.Begin(r.Context())
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		defer func() { _ = tx.Rollback(r.Context()) }()
		if _, err = tx.Exec(r.Context(), `SELECT id FROM applications WHERE id=$1 FOR UPDATE NOWAIT`, f.app); err != nil {
			t.Error("HTTP under client application lock", err)
			w.WriteHeader(500)
			return
		}
		id := f.in.Identity.AgentId
		result(w, api.CounterofferAvailability{ApplicationId: f.app, CaseId: f.caseID, PartnerId: f.in.Identity.PartnerId, AccessRevision: 0, Version: 1, Available: true, AssignedAgentId: &id, CheckedAt: time.Now().UTC()})
	}))
	defer remote.Close()
	f.s.reviewSigner = signer
	f.s.agentURL = remote.URL
	if err = f.s.ReconcileCounteroffers(ctx); err != nil {
		t.Fatal(err)
	}
	read := func() *pb.CounterofferRouted {
		t.Helper()
		var b []byte
		if err = f.s.db.QueryRow(ctx, `SELECT payload FROM partner_stream_outbox WHERE topic='partner.counteroffer.client' ORDER BY seq DESC LIMIT 1`).Scan(&b); err != nil {
			t.Fatal(err)
		}
		e := new(pb.PartnerEvent)
		if err = proto.Unmarshal(b, e); err != nil {
			t.Fatal(err)
		}
		return e.GetCounterofferRouted()
	}
	if read().Review == nil {
		t.Fatal("live availability did not route review")
	}
	failed.Store(true)
	if err = f.s.ReconcileCounteroffers(ctx); err != nil {
		t.Fatal(err)
	}
	blocked := read()
	if blocked.Review != nil || blocked.Route.BlockReason != pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_ACCESS_CHECK_UNAVAILABLE {
		t.Fatal("unavailable check leaked review")
	}
	next := proto.Clone(f.event).(*pb.PartnerEvent)
	next.EventId = uuid.NewString()
	next.AggregateVersion = 2
	if err = f.s.HandleCounteroffer(ctx, next); err != nil {
		t.Fatal(err)
	}
	if read().Review != nil {
		t.Fatal("bank snapshot restored cached availability after failed check")
	}
	failed.Store(false)
	if err = f.s.ReconcileCounteroffers(ctx); err != nil {
		t.Fatal(err)
	}
	if read().Review == nil {
		t.Fatal("same availability version with fresh checked_at did not recover")
	}
}

func TestCounterofferMigrationUpgradeRollbackAndAuditProtection(t *testing.T) {
	db := testutil.Postgres(t)
	ctx := t.Context()
	raw, err := os.ReadFile("../../migrations/00031_counteroffer_review.sql")
	if err != nil {
		t.Fatal(err)
	}
	parts := bytes.Split(raw, []byte("-- +goose Down"))
	if len(parts) != 2 {
		t.Fatal("migration sections")
	}
	if _, err = db.Exec(ctx, string(parts[1])); err != nil {
		t.Fatal("empty rollback", err)
	}
	if _, err = db.Exec(ctx, string(parts[0])); err != nil {
		t.Fatal("reapply upgrade", err)
	}
	f := newReviewFixture(t)
	err = pgx.BeginFunc(ctx, f.s.db, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, string(parts[1])); return err })
	if err == nil {
		t.Fatal("downgrade erased live negotiation audit")
	}
	if f.count(t, `SELECT count(*) FROM client_counteroffer_reviews`) != 1 {
		t.Fatal("failed downgrade changed data")
	}
}

func TestCounterofferIdentityCannotCrossAssignmentOrAgency(t *testing.T) {
	f := newReviewFixture(t)
	for _, mutate := range []func(*api.CounterofferAgentIdentity){func(i *api.CounterofferAgentIdentity) { i.AgentId = uuid.New() }, func(i *api.CounterofferAgentIdentity) { i.PartnerId = uuid.New() }, func(i *api.CounterofferAgentIdentity) { i.AssignmentId = uuid.New() }} {
		other := f
		mutate(&other.in.Identity)
		if _, err := other.authorize(t.Context(), uuid.New()); !errors.Is(err, missing) {
			t.Fatal("foreign identity admitted", err)
		}
	}
	for _, mutate := range []func(*api.CounterofferAgentIdentity){func(i *api.CounterofferAgentIdentity) { i.GrantId = uuid.New() }, func(i *api.CounterofferAgentIdentity) { i.GrantVersion++ }, func(i *api.CounterofferAgentIdentity) { i.AccessRevision++ }} {
		other := f
		mutate(&other.in.Identity)
		if _, err := other.authorize(t.Context(), uuid.New()); !errors.Is(err, reviewRevoked) {
			t.Fatal("stale grant admitted", err)
		}
	}
	if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 0 {
		t.Fatal("unauthorized command stored")
	}
}

func TestCounterofferExpiryIsCheckedAfterWaitingForApplicationLock(t *testing.T) {
	f := newReviewFixture(t)
	ctx := t.Context()
	v := proto.Clone(f.event.GetCounterofferStatePublished().Review).(*pb.CounterofferReview)
	v.Route = nil
	expires := timestamppb.New(time.Now().Add(300 * time.Millisecond))
	v.Current.ExpiresAt = expires
	v.Revisions[0].ExpiresAt = expires
	raw, err := proto.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT id FROM applications WHERE id=$1 FOR UPDATE`, f.app); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE client_counteroffer_reviews SET snapshot=$2 WHERE application_id=$1`, f.app, raw); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.authorize(ctx, uuid.New()); done <- err }()
	select {
	case err = <-done:
		t.Fatal("command did not wait for application lock", err)
	case <-time.After(400 * time.Millisecond):
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	err = <-done
	if !errors.Is(err, problem{410, "COUNTEROFFER_EXPIRED"}) {
		t.Fatal("elapsed expiry was authorized", err)
	}
}

func TestCounterofferReassignmentOrdersAgainstCommandCommit(t *testing.T) {
	for _, first := range []bool{true, false} {
		t.Run(map[bool]string{true: "reassign_first", false: "command_first"}[first], func(t *testing.T) {
			f := newReviewFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			verifier, err := partneridentity.NewVerifier(f.publicPath, "test", "agent-service", "client-service", "linked-case-access")
			if err != nil {
				t.Fatal(err)
			}
			f.s.agency = verifier
			signer, err := partneridentity.NewSigner(f.privatePath, "test", "agent-service", "client-service", "linked-case-access")
			if err != nil {
				t.Fatal(err)
			}
			token, err := signer.Token()
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(f.s)
			defer server.Close()
			agent, assignment := uuid.New(), uuid.New()
			body, _ := json.Marshal(api.CaseAccessUpdate{Action: "REASSIGN", PartnerId: f.in.Identity.PartnerId, AccessRevision: 1, AssignedAgentId: &agent, AssignmentId: &assignment})
			reassign := func() error {
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/internal/client/partner-cases/"+f.caseID.String()+"/access", bytes.NewReader(body))
				if err != nil {
					return err
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Idempotency-Key", uuid.NewString())
				req.Header.Set("Content-Type", "application/json")
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					return err
				}
				defer res.Body.Close()
				if res.StatusCode != 200 {
					data, _ := io.ReadAll(res.Body)
					return fmt.Errorf("reassign HTTP %d %s", res.StatusCode, data)
				}
				return nil
			}
			if first {
				if err = reassign(); err != nil {
					t.Fatal(err)
				}
				if _, err = f.authorize(ctx, uuid.New()); !errors.Is(err, missing) {
					t.Fatal("old assignment authorized", err)
				}
			} else {
				tx, err := f.s.db.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback(ctx) }()
				key := uuid.New()
				if _, err = authorizeReview(ctx, tx, f.caseID, key, `"1"`, 1, f.in); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- reassign() }()
				select {
				case err = <-done:
					t.Fatal("reassignment bypassed command lock", err)
				case <-time.After(75 * time.Millisecond):
				}
				if err = tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				if err = <-done; err != nil {
					t.Fatal(err)
				}
				if f.count(t, `SELECT count(*) FROM client_counteroffer_commands`) != 1 {
					t.Fatal("later reassignment cancelled committed decision")
				}
				if _, err = f.authorize(ctx, key); !errors.Is(err, missing) {
					t.Fatal("replay leaked to old employee", err)
				}
			}
		})
	}
}
