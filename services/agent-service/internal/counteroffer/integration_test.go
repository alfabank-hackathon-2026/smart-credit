package counteroffer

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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
)

// These tests use real PostgreSQL transactions and real HTTP. Client-service is
// a contract test double; they do not prove its future grant/outbox transaction.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AGENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AGENT_TEST_DATABASE_URL for PostgreSQL integration")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "counteroffer_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	paths, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err = db.Exec(t.Context(), up); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return db
}

func credentials(t *testing.T, issuer, audience, scope string) (*partneridentity.Signer, *partneridentity.Verifier) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	priv, pub := filepath.Join(dir, "private.pem"), filepath.Join(dir, "public.pem")
	if err = os.WriteFile(priv, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(pub, pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&k.PublicKey)}), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := partneridentity.NewSigner(priv, "test", issuer, audience, scope)
	if err != nil {
		t.Fatal(err)
	}
	v, err := partneridentity.NewVerifier(pub, "test", issuer, audience, scope)
	if err != nil {
		t.Fatal(err)
	}
	return s, v
}

type actorVerifier struct{}

func (actorVerifier) Verify(ctx context.Context, token string) (jwt.Principal, error) {
	id, err := uuid.Parse(token)
	return jwt.Principal{UserID: id, Role: "AGENT"}, err
}

type fixture struct {
	revokeAfterCommit bool

	db                                                                     *pgxpool.Pool
	s                                                                      *Service
	handler                                                                http.Handler
	caseID, app, agency, agent, colleague, manager, assignment, grant, neg uuid.UUID
	availabilitySigner                                                     *partneridentity.Signer
	event                                                                  *pb.PartnerEvent
	mu                                                                     sync.Mutex
	active                                                                 bool
	down                                                                   bool
	lose                                                                   bool
	posts                                                                  int
	receipts                                                               map[string]partner.CounterofferDecision
	digests                                                                map[string]string
	entered                                                                chan struct{}
	release                                                                chan struct{}
	revokeAtPost                                                           bool
}

func setup(t *testing.T) *fixture {
	f := &fixture{db: testPool(t), caseID: uuid.New(), app: uuid.New(), agency: uuid.New(), agent: uuid.New(), colleague: uuid.New(), manager: uuid.New(), assignment: uuid.New(), grant: uuid.New(), neg: uuid.New(), active: true, receipts: map[string]partner.CounterofferDecision{}, digests: map[string]string{}}
	execSQL(t, f.db, "INSERT INTO settlement_partners VALUES($1,'Agency')", f.agency)
	for _, id := range []uuid.UUID{f.agent, f.colleague, f.manager} {
		role := "MEMBER"
		if id == f.manager {
			role = "MANAGER"
		}
		execSQL(t, f.db, "INSERT INTO agents(id,is_active) VALUES($1,true)", id)
		execSQL(t, f.db, "INSERT INTO settlement_members(partner_id,agent_id,role) VALUES($1,$2,$3)", f.agency, id, role)
	}
	prospect := uuid.New()
	execSQL(t, f.db, "INSERT INTO partner_prospects(id,partner_id,inn,details) VALUES($1,$2,'7707083893','{}')", prospect, f.agency)
	link := partner.CaseLink{ApplicationId: f.app, AssignmentId: f.assignment, AssistanceId: uuid.New(), OrgId: uuid.New()}
	execSQL(t, f.db, "INSERT INTO partner_cases(id,partner_id,prospect_id,originator,assignee,status,link,access_revision,grant_id) VALUES($1,$2,$3,$4,$4,'LINKED',$5,1,$6)", f.caseID, f.agency, prospect, f.agent, link, f.grant)
	execSQL(t, f.db, "INSERT INTO settlement_attributions(application_id,case_id,partner_id,originating_agent_id,fixed_at,tariff) VALUES($1,$2,$3,$4,now(),'{}')", f.app, f.caseID, f.agency, f.agent)
	signer, check := credentials(t, "agent-service", "client-service", "counteroffer-review")
	availabilitySigner, checkAvailability := credentials(t, "client-service", "agent-service", "counteroffer-availability")
	f.availabilitySigner = availabilitySigner
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !check.Verify(token) {
			httpjson.Problem(w, 401, "UNAUTHORIZED")
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.down {
			w.WriteHeader(503)
			return
		}
		if r.Method == "GET" {
			access := partner.CounterofferAccess{CaseId: f.caseID, ApplicationId: f.app, PartnerId: f.agency, AccessRevision: 1, Active: f.active, CheckedAt: time.Now().UTC()}
			if f.active {
				v := int64(1)
				access.AssignedAgentId = &f.agent
				access.AssignmentId = &f.assignment
				access.GrantId = &f.grant
				access.GrantVersion = &v
			} else {
				reason := partner.GRANTREVOKED
				access.BlockReason = &reason
			}
			respond(w, 200, access)
			return
		}
		f.posts++
		if f.entered != nil {
			close(f.entered)
			f.entered = nil
			release := f.release
			f.mu.Unlock()
			<-release
			f.mu.Lock()
		}
		if f.revokeAtPost {
			f.active = false
		}
		if !f.active {
			httpjson.Problem(w, 403, "COUNTEROFFER_ACCESS_REVOKED")
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var command partner.InternalCounterofferDecision
		if json.Unmarshal(raw, &command) != nil || command.Identity.AgentId != f.agent || command.Identity.PartnerId != f.agency || command.Identity.AssignmentId != f.assignment || command.Identity.AccessRevision != 1 || command.Identity.GrantId != f.grant || command.Identity.GrantVersion != 1 {
			httpjson.Problem(w, 400, "INVALID_REQUEST")
			return
		}
		key := r.Header.Get("Idempotency-Key")
		digest := r.Header.Get("If-Match") + string(raw)
		receipt, ok := f.receipts[key]
		if ok {
			if f.digests[key] != digest {
				httpjson.Problem(w, 409, "IDEMPOTENCY_CONFLICT")
				return
			}
		} else {
			if r.Header.Get("If-Match") != "\"7\"" {
				httpjson.Problem(w, 409, "COUNTEROFFER_VERSION_CONFLICT")
				return
			}
			receipt = partner.CounterofferDecision{DecisionId: uuid.New(), NegotiationId: command.Decision.NegotiationId, ProposalVersion: command.Decision.ProposalVersion, Action: command.Decision.Action, Comment: command.Decision.Comment, AgentId: f.agent, DecidedAt: time.Now().UTC(), Result: "PENDING"}
			f.receipts[key] = receipt
			f.digests[key] = digest
		}
		if f.revokeAfterCommit {
			f.active = false
		}
		if f.lose {
			f.lose = false
			w.WriteHeader(202)
			_, _ = w.Write([]byte("{"))
			return
		}
		respond(w, 202, receipt)
	}))
	t.Cleanup(upstream.Close)
	f.s = New(f.db, signer, checkAvailability, upstream.URL, 2*time.Second)
	f.handler = f.s.Wrap(http.NotFoundHandler(), actorVerifier{})
	f.event = f.routed(1, 1, 7)
	if err := f.s.Consume(t.Context(), f.event); err != nil {
		t.Fatal(err)
	}
	return f
}

func execSQL(t *testing.T, db *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) routed(transport, route, review int64) *pb.PartnerEvent {
	now := time.Now().UTC().Truncate(time.Microsecond)
	agent := f.agent.String()
	product := uuid.NewString()
	r := &pb.CounterofferRevision{
		NegotiationId: f.neg.String(), ApplicationId: f.app.String(), CaseId: f.caseID.String(), PartnerId: f.agency.String(), ProposalVersion: 1, Status: pb.CounterofferStatus_COUNTEROFFER_STATUS_PENDING_AGENT, CreatedAt: timestamppb.New(now), ExpiresAt: timestamppb.New(now.Add(time.Hour)), BankExplanation: "COUNTEROFFER_STATUS_объяснение",
		OriginalTerms: &pb.CounterofferOriginalTerms{ProductId: product, ProductVersion: 1, ProductName: "Product", Amount: &commonpb.Money{AmountKopecks: 9007199254740991, Currency: "RUB"}, TermMonths: 12, FinancingMode: commonpb.FinancingMode_FINANCING_MODE_SINGLE},
		ProposedTerms: &pb.CounterofferTerms{ProductId: product, ProductVersion: 1, ProductName: "Product", Amount: &commonpb.Money{AmountKopecks: 10000000, Currency: "RUB"}, TermMonths: 12, RateBps: 1800, CreditTerms: &commonpb.CreditTerms{FinancingMode: commonpb.FinancingMode_FINANCING_MODE_SINGLE, RepaymentMethod: commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED, InterestDayCount: commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED, PaymentSchedule: []*commonpb.CreditPayment{{Number: 1, DueDate: "2026-12-29", Period: "2026-12", PaymentKopecks: 10100000, PrincipalKopecks: 10000000, InterestKopecks: 100000}}, ScheduleDate: proto.String("2026-11-29")}},
	}
	routing := &pb.CounterofferRoute{Version: route, Recipient: pb.CounterofferRoute_ASSIGNED_AGENT, AssignedAgentId: &agent, CheckedAt: timestamppb.New(now)}
	v := &pb.CounterofferReview{Version: review, Current: r, Revisions: []*pb.CounterofferRevision{proto.Clone(r).(*pb.CounterofferRevision)}, Route: routing}
	return &pb.PartnerEvent{EventId: uuid.NewString(), AggregateId: f.app.String(), AggregateVersion: transport, Payload: &pb.PartnerEvent_CounterofferRouted{CounterofferRouted: &pb.CounterofferRouted{ApplicationId: f.app.String(), CaseId: f.caseID.String(), PartnerId: f.agency.String(), ProposalVersion: 1, ReviewVersion: review, Route: routing, Review: v}}}
}

func (f *fixture) path() string {
	return "/agent/partner-cases/" + f.caseID.String() + "/counteroffer-review"
}

func (f *fixture) input() partner.CounterofferDecisionInput {
	return partner.CounterofferDecisionInput{NegotiationId: f.neg, ProposalVersion: 1, Action: "APPROVE"}
}

func (f *fixture) hit(method, path string, actor uuid.UUID, body any, key uuid.UUID, version int64) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+actor.String())
	req.Header.Set("Content-Type", "application/json")
	if key != uuid.Nil {
		req.Header.Set("Idempotency-Key", key.String())
	}
	if version > 0 {
		req.Header.Set("If-Match", fmt.Sprintf("\"%d\"", version))
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

func status(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("HTTP %d, want %d: %s", w.Code, want, w.Body.String())
	}
}

func readDecision(t *testing.T, w *httptest.ResponseRecorder) partner.CounterofferDecision {
	t.Helper()
	var d partner.CounterofferDecision
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestReviewAccessReceiptAndBankResult(t *testing.T) {
	f := setup(t)
	w := f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0)
	status(t, w, 200)
	if w.Header().Get("ETag") != "\"7\"" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing cache/ETag")
	}
	var review partner.CounterofferReview
	if err := json.Unmarshal(w.Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	expected, err := HTTPReview(f.event.GetCounterofferRouted().Review)
	if err != nil || !reflect.DeepEqual(review, expected) {
		t.Fatal("safe terms changed", err)
	}
	for _, actor := range []uuid.UUID{f.colleague, f.manager, uuid.New()} {
		status(t, f.hit("GET", f.path(), actor, nil, uuid.Nil, 0), 404)
	}
	key := uuid.New()
	w = f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7)
	status(t, w, 202)
	d := readDecision(t, w)
	if d.Result != "PENDING" || d.FinalOfferId != nil {
		t.Fatal("agent invented banking result")
	}
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 8), 409)
	changed := f.input()
	comment := "Revise rate"
	changed.Action = "REQUEST_CHANGES"
	changed.Comment = &comment
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, changed, key, 7), 409)
	w = f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7)
	status(t, w, 202)
	if readDecision(t, w).DecisionId != d.DecisionId {
		t.Fatal("receipt identity changed")
	}
	if f.posts != 1 {
		t.Fatal("local replay reissued command")
	}
	final := proto.Clone(f.event).(*pb.PartnerEvent)
	final.EventId = uuid.NewString()
	final.AggregateVersion = 2
	b := final.GetCounterofferRouted()
	b.ReviewVersion = 8
	b.Review.Version = 8
	d.Result = "TERMS_STALE"
	b.Review.Decisions = []*pb.CounterofferDecision{{DecisionId: d.DecisionId.String(), NegotiationId: d.NegotiationId.String(), ProposalVersion: 1, AgentId: f.agent.String(), Action: pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, DecidedAt: timestamppb.New(d.DecidedAt), Result: pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_TERMS_STALE}}
	if err = f.s.Consume(t.Context(), final); err != nil {
		t.Fatal(err)
	}
	w = f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7)
	status(t, w, 202)
	if readDecision(t, w).Result != "TERMS_STALE" {
		t.Fatal("bank result not projected")
	}
	f.mu.Lock()
	f.active = false
	f.mu.Unlock()
	status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 403)
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7), 403)
}

func TestResponseLossAndConcurrentReplay(t *testing.T) {
	f := setup(t)
	f.lose = true
	key := uuid.New()
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7), 503)
	f.mu.Lock()
	stored := f.receipts[key.String()]
	f.mu.Unlock()
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7) }()
	}
	for range 2 {
		w := <-results
		status(t, w, 202)
		if readDecision(t, w).DecisionId != stored.DecisionId {
			t.Fatal("lost response created new decision")
		}
	}
	var n int
	if err := f.db.QueryRow(t.Context(), "SELECT count(*) FROM counteroffer_receipts").Scan(&n); err != nil || n != 1 {
		t.Fatal("duplicate local receipt", n, err)
	}
}

func TestAccessUnavailableRevocationAndValidation(t *testing.T) {
	f := setup(t)
	f.down = true
	status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 503)
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 7), 503)
	f.down = false
	f.revokeAtPost = true
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 7), 403)
	var n int
	_ = f.db.QueryRow(t.Context(), "SELECT count(*) FROM counteroffer_receipts").Scan(&n)
	if n != 0 {
		t.Fatal("unauthorised receipt saved")
	}
	for _, body := range []any{map[string]any{"actor_id": f.agent, "action": "APPROVE", "negotiation_id": f.neg, "proposal_version": 1}, partner.CounterofferDecisionInput{Action: "REQUEST_CHANGES", NegotiationId: f.neg, ProposalVersion: 1}, partner.CounterofferDecisionInput{Action: "REQUEST_CHANGES", NegotiationId: f.neg, ProposalVersion: 1, Comment: proto.String("  ")}} {
		status(t, f.hit("POST", f.path()+"/decisions", f.agent, body, uuid.New(), 7), 400)
	}
}

func TestRoutedInboxMonotonicityAndNoPrivateProjection(t *testing.T) {
	f := setup(t)
	if err := f.s.Consume(t.Context(), f.event); err != nil {
		t.Fatal(err)
	}
	altered := proto.Clone(f.event).(*pb.PartnerEvent)
	altered.GetCounterofferRouted().Review.Current.BankExplanation = "changed"
	altered.GetCounterofferRouted().Review.Revisions[0].BankExplanation = "changed"
	if err := f.s.Consume(t.Context(), altered); !errors.Is(err, errPayload) {
		t.Fatal("event id payload conflict accepted", err)
	}
	blocked := proto.Clone(f.event).(*pb.PartnerEvent)
	blocked.EventId = uuid.NewString()
	blocked.AggregateVersion = 3
	b := blocked.GetCounterofferRouted()
	b.Route.Version = 3
	b.Route.Recipient = pb.CounterofferRoute_BLOCKED
	b.Route.AssignedAgentId = nil
	b.Route.BlockReason = pb.CounterofferBlockReason_COUNTEROFFER_BLOCK_REASON_GRANT_REVOKED
	b.Review = nil
	if err := f.s.Consume(t.Context(), blocked); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := f.db.QueryRow(t.Context(), "SELECT review FROM counteroffer_reviews WHERE case_id=$1", f.caseID).Scan(&raw); err != nil || raw != nil {
		t.Fatal("blocked financial projection retained", err)
	}
	late := proto.Clone(f.event).(*pb.PartnerEvent)
	late.EventId = uuid.NewString()
	late.AggregateVersion = 2
	if err := f.s.Consume(t.Context(), late); err != nil {
		t.Fatal(err)
	}
	status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 404)
	late.AggregateVersion = 4
	late.EventId = uuid.NewString()
	late.GetCounterofferRouted().ReviewVersion = 8
	late.GetCounterofferRouted().Review.Version = 8
	if err := f.s.Consume(t.Context(), late); err != nil {
		t.Fatal(err)
	}
	status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 404)
	wrong := proto.Clone(late).(*pb.PartnerEvent)
	wrong.EventId = uuid.NewString()
	wrong.AggregateVersion = 5
	wrong.GetCounterofferRouted().PartnerId = uuid.NewString()
	if err := f.s.Consume(t.Context(), wrong); err == nil {
		t.Fatal("foreign attribution accepted")
	}
	leaking := proto.Clone(blocked).(*pb.PartnerEvent)
	leaking.EventId = uuid.NewString()
	leaking.AggregateVersion = 6
	leaking.GetCounterofferRouted().Review = f.event.GetCounterofferRouted().Review
	if err := f.s.Consume(t.Context(), leaking); err == nil {
		t.Fatal("blocked terms accepted")
	}
	restored := proto.Clone(f.event).(*pb.PartnerEvent)
	restored.EventId = uuid.NewString()
	restored.AggregateVersion = 7
	restored.GetCounterofferRouted().Route.Version = 4
	restored.GetCounterofferRouted().Review.Route.Version = 4
	// A newer access route with an old financial snapshot cannot undo the bank watermark.
	if err := f.s.Consume(t.Context(), restored); err != nil {
		t.Fatal(err)
	}
	status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 404)
	restored.EventId = uuid.NewString()
	restored.AggregateVersion = 8
	restored.GetCounterofferRouted().ReviewVersion = 8
	restored.GetCounterofferRouted().Review.Version = 8
	// Unknown protobuf extensions are dropped by the typed safe HTTP projection.
	restored.GetCounterofferRouted().Review.ProtoReflect().SetUnknown(protowire.AppendString(protowire.AppendTag(nil, 999, protowire.BytesType), "PRIVATE_DOCUMENT_SCORE_ASSESSMENT"))
	if err := f.s.Consume(t.Context(), restored); err != nil {
		t.Fatal(err)
	}
	w := f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "PRIVATE_") {
		t.Fatal("private unknown field leaked")
	}
}

func TestAvailabilityTriggersReconcileAndInternalJWT(t *testing.T) {
	f := setup(t)
	path := "/internal/agent/partner-cases/" + f.caseID.String() + "/counteroffer-review/availability"
	status(t, f.hit("GET", path, f.agent, nil, uuid.Nil, 0), 401)
	read := func() partner.CounterofferAvailability {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		token, err := f.availabilitySigner.Token()
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)
		status(t, w, 200)
		var a partner.CounterofferAvailability
		if err = json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := read()
	if !a.Available || a.Version != 1 {
		t.Fatal("initial availability", a)
	}
	execSQL(t, f.db, "UPDATE agents SET is_active=false WHERE id=$1", f.agent)
	b := read()
	if b.Available || b.Version <= a.Version || b.BlockReason == nil || *b.BlockReason != "MEMBERSHIP_INACTIVE" {
		t.Fatal("activity change not projected", b)
	}
	status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 404)
	execSQL(t, f.db, "UPDATE agents SET is_active=true WHERE id=$1", f.agent)
	execSQL(t, f.db, "UPDATE settlement_members SET active=false WHERE agent_id=$1", f.agent)
	c := read()
	if c.Available || c.Version <= b.Version {
		t.Fatal("membership change lost", c)
	}
	execSQL(t, f.db, "UPDATE settlement_members SET active=true WHERE agent_id=$1", f.agent)
	if err := f.s.Reconcile(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if found, err := f.s.flushAvailability(t.Context()); !found || err != nil {
		t.Fatal(found, err)
	}
	var payload []byte
	if err := f.db.QueryRow(t.Context(), "SELECT payload FROM partner_stream_outbox WHERE topic='partner.counteroffer.agent'").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var e pb.PartnerEvent
	if err := proto.Unmarshal(payload, &e); err != nil {
		t.Fatal(err)
	}
	v := e.GetCounterofferAvailabilityChanged()
	if !v.Available || v.Version != read().Version || e.AggregateId != f.app.String() {
		t.Fatal("invalid availability event", &e)
	}
	// The internal read performs no client callback, even if client-service is down.
	f.down = true
	if !read().Available {
		t.Fatal("agent availability depends on client grant")
	}
}

func TestDecisionLocksFenceAssignmentAndDeactivation(t *testing.T) {
	for _, change := range []string{"assignment", "membership", "activity", "insert_missing_activity"} {
		t.Run(change, func(t *testing.T) {
			f := setup(t)
			if change == "insert_missing_activity" {
				execSQL(t, f.db, "DELETE FROM agents WHERE id=$1", f.agent)
			}
			entered, release := make(chan struct{}), make(chan struct{})
			f.entered = entered
			f.release = release
			result := make(chan *httptest.ResponseRecorder, 1)
			go func() { result <- f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 7) }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("decision did not reach client")
			}
			query := "UPDATE partner_cases SET assignee=$2,access_revision=2 WHERE id=$1"
			args := []any{f.caseID, f.colleague}
			switch change {
			case "membership":
				query = "UPDATE settlement_members SET active=false WHERE agent_id=$1"
				args = []any{f.agent}
			case "activity":
				query = "UPDATE agents SET is_active=false WHERE id=$1"
				args = []any{f.agent}
			case "insert_missing_activity":
				query = "INSERT INTO agents(id,is_active) VALUES($1,false)"
				args = []any{f.agent}
			}
			tx, err := f.db.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(t.Context(), "SET LOCAL lock_timeout='150ms'"); err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(t.Context(), query, args...)
			var pg *pgconn.PgError
			if !errors.As(err, &pg) || pg.Code != "55P03" {
				t.Errorf("employee/case mutation bypassed decision fence: %v", err)
			}
			_ = tx.Rollback(t.Context())
			close(release)
			status(t, <-result, 202)
			execSQL(t, f.db, query, args...)
			status(t, f.hit("GET", f.path(), f.agent, nil, uuid.Nil, 0), 404)
		})
	}
}

func TestRevocationAfterClientCommitKeepsCommandButHidesReceipt(t *testing.T) {
	f := setup(t)
	f.revokeAfterCommit = true
	key := uuid.New()
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7), 403)
	f.mu.Lock()
	receipt, ok := f.receipts[key.String()]
	f.mu.Unlock()
	if !ok || receipt.DecisionId == uuid.Nil {
		t.Fatal("already committed client command disappeared")
	}
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7), 403)
}

func TestActivityInsertedBeforeCaseLockIsRechecked(t *testing.T) {
	f := setup(t)
	execSQL(t, f.db, "DELETE FROM agents WHERE id=$1", f.agent)
	tx, err := f.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err = tx.Exec(t.Context(), "SELECT id FROM partner_cases WHERE id=$1 FOR UPDATE", f.caseID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), "INSERT INTO agents(id,is_active) VALUES($1,false)", f.agent); err != nil {
		t.Fatal(err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 7) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var waiting bool
		err = f.db.QueryRow(t.Context(), `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%FROM partner_cases%' AND query LIKE '%FOR UPDATE%' AND pid<>pg_backend_pid())`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command did not wait for case lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	status(t, <-result, 404)
	if f.posts != 0 {
		t.Fatal("inactive employee reached authorisation")
	}
}

func TestCompetingDecisionsAndClientPreconditions(t *testing.T) {
	f := setup(t)
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 6), 409)
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 7) }()
	}
	ids := map[uuid.UUID]bool{}
	for range 2 {
		w := <-results
		status(t, w, 202)
		d := readDecision(t, w)
		if d.Result != "PENDING" {
			t.Fatal("agent resolved bank competition locally")
		}
		ids[d.DecisionId] = true
	}
	if len(ids) != 2 {
		t.Fatal("independent commands conflated")
	}
}

func TestImmutableFingerprintSurvivesBlockedRoute(t *testing.T) {
	f := setup(t)
	blocked := proto.Clone(f.event).(*pb.PartnerEvent)
	blocked.EventId = uuid.NewString()
	blocked.AggregateVersion = 2
	b := blocked.GetCounterofferRouted()
	b.Route.Version = 2
	b.Route.Recipient = pb.CounterofferRoute_PENDING
	b.Route.AssignedAgentId = nil
	b.Review = nil
	if err := f.s.Consume(t.Context(), blocked); err != nil {
		t.Fatal(err)
	}
	tampered := proto.Clone(f.event).(*pb.PartnerEvent)
	tampered.EventId = uuid.NewString()
	tampered.AggregateVersion = 3
	b = tampered.GetCounterofferRouted()
	b.Route.Version = 3
	b.Review.Route.Version = 3
	b.ReviewVersion = 8
	b.Review.Version = 8
	b.Review.Current.ProposedTerms.Amount.AmountKopecks++
	b.Review.Revisions[0].ProposedTerms.Amount.AmountKopecks++
	if err := f.s.Consume(t.Context(), tampered); !errors.Is(err, errPayload) {
		t.Fatal("immutable terms changed after projection removal", err)
	}
}

func TestLostReceiptRecoversAlreadyRoutedTerminalResult(t *testing.T) {
	f := setup(t)
	f.lose = true
	key := uuid.New()
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7), 503)
	f.mu.Lock()
	d := f.receipts[key.String()]
	f.mu.Unlock()
	final := proto.Clone(f.event).(*pb.PartnerEvent)
	final.EventId = uuid.NewString()
	final.AggregateVersion = 2
	b := final.GetCounterofferRouted()
	b.ReviewVersion = 8
	b.Review.Version = 8
	b.Review.Decisions = []*pb.CounterofferDecision{{DecisionId: d.DecisionId.String(), NegotiationId: f.neg.String(), ProposalVersion: 1, AgentId: f.agent.String(), Action: pb.CounterofferAction_COUNTEROFFER_ACTION_APPROVE, Result: pb.CounterofferDecisionResult_COUNTEROFFER_DECISION_RESULT_STATE_CONFLICT, DecidedAt: timestamppb.New(d.DecidedAt)}}
	if err := f.s.Consume(t.Context(), final); err != nil {
		t.Fatal(err)
	}
	w := f.hit("POST", f.path()+"/decisions", f.agent, f.input(), key, 7)
	status(t, w, 202)
	actual := readDecision(t, w)
	if actual.DecisionId != d.DecisionId || actual.Result != "STATE_CONFLICT" {
		t.Fatal("late local receipt reverted terminal bank result", actual)
	}
}

func TestRequestChangesReceiptAndUnauthorizedInputs(t *testing.T) {
	f := setup(t)
	input := f.input()
	input.Action = "REQUEST_CHANGES"
	input.Comment = proto.String("Пожалуйста, пересмотрите ставку")
	w := f.hit("POST", f.path()+"/decisions", f.agent, input, uuid.New(), 7)
	status(t, w, 202)
	d := readDecision(t, w)
	if d.Action != "REQUEST_CHANGES" || d.Result != "PENDING" || d.Comment == nil || *d.Comment != *input.Comment {
		t.Fatal("request changes did not retain pending receipt")
	}
	for _, field := range []string{"actor_id", "grant_id", "amount", "proposed_terms", "identity"} {
		body := map[string]any{"negotiation_id": f.neg, "proposal_version": 1, "action": "APPROVE", field: "injected"}
		status(t, f.hit("POST", f.path()+"/decisions", f.agent, body, uuid.New(), 7), 400)
	}
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.Nil, 7), 400)
	status(t, f.hit("POST", f.path()+"/decisions", f.agent, f.input(), uuid.New(), 0), 400)
	req := httptest.NewRequest("GET", f.path(), nil)
	w = httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	status(t, w, 401)
}
