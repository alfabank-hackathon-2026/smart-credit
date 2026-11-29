package origination

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	assistpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/settlement"
)

type testAgentVerifier struct{}

func (testAgentVerifier) Verify(_ context.Context, token string) (jwt.Principal, error) {
	id, err := uuid.Parse(token)
	return jwt.Principal{UserID: id, Role: "AGENT"}, err
}

func isolatedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AGENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AGENT_TEST_DATABASE_URL for PostgreSQL integration")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	schema := "partner_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
		if _, err := db.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	paths, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		up, _, ok := strings.Cut(string(b), "-- +goose Down")
		if !ok {
			t.Fatal(path)
		}
		if _, e = db.Exec(t.Context(), up); e != nil {
			t.Fatalf("%s: %v", path, e)
		}
	}
	return db
}

func testCredentials(t *testing.T, iss, aud, scope string) (*partneridentity.Signer, *partneridentity.Verifier) {
	t.Helper()
	key, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	private := filepath.Join(dir, "private.pem")
	public := filepath.Join(dir, "public.pem")
	if e = os.WriteFile(private, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(public, pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&key.PublicKey)}), 0o600); e != nil {
		t.Fatal(e)
	}
	sign, e := partneridentity.NewSigner(private, "fixture", iss, aud, scope)
	if e != nil {
		t.Fatal(e)
	}
	verify, e := partneridentity.NewVerifier(public, "fixture", iss, aud, scope)
	if e != nil {
		t.Fatal(e)
	}
	return sign, verify
}

type journey struct {
	t       *testing.T
	handler http.Handler
	actor   string
}

func (j *journey) hit(method, path, mime string, raw []byte, key string, version int64, want int) *httptest.ResponseRecorder {
	j.t.Helper()
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+j.actor)
	if mime != "" {
		r.Header.Set("Content-Type", mime)
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if version > 0 {
		r.Header.Set("If-Match", fmt.Sprintf("\"%d\"", version))
	}
	w := httptest.NewRecorder()
	j.handler.ServeHTTP(w, r)
	if w.Code != want {
		j.t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
	}
	return w
}

func (j *journey) json(method, path string, body any, key string, v int64, want int, out any) {
	j.t.Helper()
	var b []byte
	if body != nil {
		var e error
		b, e = json.Marshal(body)
		if e != nil {
			j.t.Fatal(e)
		}
	}
	w := j.hit(method, path, "application/json", b, key, v, want)
	if out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
		j.t.Fatalf("invalid response from %s", path)
	}
}

func clientFixture(agency, staff, colleague, product uuid.UUID) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/partner-products", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/agent/partner-products" || r.Header.Get("Authorization") != "Bearer "+staff.String() {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(partner.PartnerCatalog{CatalogVersion: 1, Items: []common.Product{{Id: product, Version: 1}}})
	})
	mux.HandleFunc("POST /internal/client/partner-cases/{case}/access", func(w http.ResponseWriter, r *http.Request) {
		var update partner.CaseAccessUpdate
		if json.NewDecoder(r.Body).Decode(&update) != nil || update.PartnerId != agency || update.Action != "REASSIGN" || update.AssignedAgentId == nil || *update.AssignedAgentId != colleague {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		grant := uuid.New()
		_ = json.NewEncoder(w).Encode(partner.CaseAccessState{CaseId: uuid.MustParse(r.PathValue("case")), AccessRevision: update.AccessRevision, Active: true, AssignedAgentId: update.AssignedAgentId, AssignmentId: update.AssignmentId, GrantId: &grant})
	})
	return httptest.NewServer(mux)
}

// This exercises the real agent HTTP routes with isolated PostgreSQL and a mock published catalogue.
// The catalogue, client access gateway and end-user JWT verifier are test doubles.
func TestPartnerInvitationJourney(t *testing.T) {
	db := isolatedPool(t)
	agency, staff, other, colleague := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	for _, who := range []uuid.UUID{staff, other} {
		if _, e := db.Exec(t.Context(), "INSERT INTO agents(id,is_active)VALUES($1,true)", who); e != nil {
			t.Fatal(e)
		}
	}
	for i, who := range []uuid.UUID{staff, other} {
		id := agency
		if i != 0 {
			id = uuid.New()
		}
		if _, e := db.Exec(t.Context(), "INSERT INTO settlement_partners VALUES($1,'Partner')", id); e != nil {
			t.Fatal(e)
		}
		if _, e := db.Exec(t.Context(), "INSERT INTO settlement_members(agent_id,partner_id,display_name,role,active) VALUES($1,$2,'Member','MANAGER',true)", who, id); e != nil {
			t.Fatal(e)
		}
	}
	if _, err := db.Exec(t.Context(), "INSERT INTO settlement_members(partner_id,agent_id,role) VALUES ($1,$2,'MEMBER')", agency, colleague); err != nil {
		t.Fatal(err)
	}
	product := uuid.New()
	catalog := clientFixture(agency, staff, colleague, product)
	defer catalog.Close()
	clientSign, verify := testCredentials(t, "client-service", "agent-service", "partner-invitations")
	agentSign, _ := testCredentials(t, "agent-service", "client-service", "linked-case-access")
	wallet := settlement.New(db)
	handler := New(db, verify, agentSign, catalog.URL, wallet)
	j := journey{t, handler.Wrap(settlement.NewHandler(wallet, testAgentVerifier{}).Wrap(http.NotFoundHandler()), testAgentVerifier{}), staff.String()}
	var prospect partner.Prospect
	j.json("POST", "/agent/prospects", partner.ProspectInput{Inn: "7707083893", CompanyName: "Demo company"}, uuid.NewString(), 0, 201, &prospect)
	var k partner.PartnerCase
	j.json("POST", "/agent/partner-cases", partner.OpenCase{ProspectId: prospect.Id}, uuid.NewString(), 0, 201, &k)
	path := "/agent/partner-cases/" + k.Id.String()
	j.json("POST", path+"/claim", nil, uuid.NewString(), k.Version, 200, &k)
	one := int64(1)
	options := partnercheck.Options(k.CreatedAt)
	list := []partner.CollectionItemSpec{options[0].Item}
	var d partner.Dossier
	j.json("PUT", path+"/dossier", partner.DossierDraft{ProductId: &product, ProductVersion: &one, Fields: &common.ApplicationFormPatch{Amount: &common.Money{AmountKopecks: 100000000, Currency: "RUB"}}, RequestFromClient: &list}, uuid.NewString(), 1, 200, &d)
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	_ = writer.WriteField("document_type", "BUSINESS_PLAN")
	f, _ := writer.CreateFormFile("file", "plan.pdf")
	pdf := "%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n"
	_, _ = io.WriteString(f, pdf)
	_ = writer.Close()
	uploadKey, uploadVersion := uuid.NewString(), d.Version
	upload := j.hit("POST", path+"/dossier/documents", writer.FormDataContentType(), form.Bytes(), uploadKey, uploadVersion, 200)
	if json.Unmarshal(upload.Body.Bytes(), &d) != nil || len(d.Documents) != 1 {
		t.Fatal("missing business plan")
	}
	key := uuid.NewString()
	var issued, replayed partner.IssuedInvitation
	j.json("POST", path+"/invitations", nil, key, d.Version, 201, &issued)
	j.json("POST", path+"/invitations", nil, key, d.Version, 201, &replayed)
	if issued.InvitationToken == "" || issued.InvitationToken != replayed.InvitationToken {
		t.Fatal("invitation replay was not stable")
	}
	j.actor = other.String()
	j.json("GET", path+"/dossier", nil, "", 0, 404, nil)
	j.actor = staff.String()
	j.json("GET", path+"/dossier/documents/"+uuid.NewString(), nil, "", 0, 404, nil)
	internal := "/internal/agent/partner-invitations"
	who := partner.VerifiedBorrower{OrgId: uuid.New(), UserId: uuid.New(), VerifiedInn: "7707083893"}
	resolve := partner.InternalResolve{Borrower: who, InvitationToken: &issued.InvitationToken}
	j.json("POST", internal+"/resolve", resolve, uuid.NewString(), 0, 401, nil)
	token, e := clientSign.Token()
	if e != nil {
		t.Fatal(e)
	}
	j.actor = token
	wrong := resolve
	wrong.Borrower.VerifiedInn = "9999999999"
	j.json("POST", internal+"/resolve", wrong, uuid.NewString(), 0, 404, nil)
	var review partner.BorrowerReview
	j.json("POST", internal+"/resolve", resolve, uuid.NewString(), 0, 200, &review)
	if len(review.Dossier.Documents) != 1 || review.Dossier.CaseId != k.Id {
		t.Fatal("review lost sealed documents")
	}
	iv := internal + "/" + issued.Invitation.Id.String()
	consent := partner.InternalDecision{Borrower: who, Decision: partner.ReviewDecision{Action: "CONFIRM", DossierVersion: d.Version, ConsentVersion: &one}}
	var inv partner.Invitation
	command := uuid.NewString()
	j.json("POST", iv+"/decision", consent, command, review.Invitation.Version, 202, &inv)
	j.json("POST", iv+"/decision", consent, command, review.Invitation.Version, 202, &inv)
	if inv.Status != "LINKING" {
		t.Fatal("expected linking")
	}
	j.actor = staff.String()
	j.json("GET", path+"/dossier", nil, "", 0, 404, nil)
	j.json("GET", path+"/dossier/documents/"+d.Documents[0].Id.String(), nil, "", 0, 404, nil)
	j.hit("POST", path+"/dossier/documents", writer.FormDataContentType(), form.Bytes(), uploadKey, uploadVersion, 404)
	j.actor = token
	get := partner.InternalFileRequest{Borrower: who, DossierVersion: d.Version}
	raw, _ := json.Marshal(get)
	file := j.hit("POST", iv+"/documents/"+d.Documents[0].Id.String()+"/content", "application/json", raw, "", 0, 200)
	if file.Body.String() != pdf {
		t.Fatal("sealed bytes changed")
	}
	ev := confirmedEvent(t, db)

	confirmed := ev.GetInvitationConfirmed()
	// A late posting changes the qualifying count for the previous month while linking is pending.
	if _, err := db.Exec(t.Context(), `INSERT INTO settlement_financed_companies(partner_id,borrower_key,first_financed_on)
		SELECT $1, 'late-company-'||n, (date_trunc('month',$2::timestamptz AT TIME ZONE 'Europe/Moscow') - interval '1 day')::date
		FROM generate_series(1,5) AS n`, agency, confirmed.ConfirmedAt.AsTime()); err != nil {
		t.Fatal(err)
	}
	app, aid := uuid.NewString(), uuid.NewString()
	scope := &assistpb.Scope{NeedId: uuid.NewString(), ApplicationId: &app}
	request := uuid.NewString()
	reply := &partnerpb.PartnerEvent{AggregateId: ev.AggregateId, Payload: &partnerpb.PartnerEvent_CaseLinked{CaseLinked: &partnerpb.PartnerCaseLinked{InvitationId: inv.Id.String(), Attribution: &partnerpb.Attribution{Channel: partnerpb.Attribution_AGENT, CaseId: k.Id.String(), ApplicationId: app, PartnerId: agency.String(), OriginatingAgentId: staff.String(), FixedAt: confirmed.ConfirmedAt}, Assistance: &assistpb.AssistanceSnapshot{AssistanceId: aid, AssistanceRequestId: request, OrgId: who.OrgId.String(), Scope: scope}, Grant: &assistpb.GrantSnapshot{GrantId: uuid.NewString(), AssistanceId: aid, AssistanceRequestId: request, OrgId: who.OrgId.String(), Scope: scope, AssignmentId: confirmed.AssignmentId, AgentId: staff.String()}}}}
	for range 2 {
		if err := handler.Consume(t.Context(), reply); err != nil {
			t.Fatal(err)
		}
	}
	j.json("POST", iv+"/review", partner.InternalReviewRequest{Borrower: who}, "", 0, 200, &review)
	if review.Invitation.Link == nil || review.Invitation.Link.ApplicationId.String() != app {
		t.Fatal("missing borrower application link")
	}
	j.actor = staff.String()
	j.json("GET", path, nil, "", 0, 200, &k)
	if k.Status != "LINKED" {
		t.Fatal("case did not link")
	}
	// The historical archive, including old successful command receipts,
	// must not bypass the client's live privacy choices after handoff.
	j.json("GET", path+"/dossier", nil, "", 0, 404, nil)
	j.json("GET", path+"/dossier/documents/"+d.Documents[0].Id.String(), nil, "", 0, 404, nil)
	j.hit("POST", path+"/dossier/documents", writer.FormDataContentType(), form.Bytes(), uploadKey, uploadVersion, 404)
	checkReassignedCommission(t, &j, &k, reply.GetCaseLinked(), colleague)
	verifyTerminalClosure(t, db, &j, k, path, reply.GetCaseLinked().GetAssistance())
	var second partner.PartnerCase
	j.json("POST", "/agent/partner-cases", partner.OpenCase{ProspectId: prospect.Id}, uuid.NewString(), 0, 201, &second)
	secondPath := "/agent/partner-cases/" + second.Id.String()
	j.json("POST", secondPath+"/claim", nil, uuid.NewString(), second.Version, 200, &second)
	closeKey, version := uuid.NewString(), second.Version
	for range 2 {
		j.json("POST", secondPath+"/close", nil, closeKey, version, 200, &second)
		if second.Version != version+1 || second.Status != "CLOSED" {
			t.Fatal("unexpected closure receipt")
		}
	}
	j.json("POST", secondPath+"/close", nil, uuid.NewString(), version, 404, nil)
	j.actor = other.String()
	j.json("POST", secondPath+"/close", nil, closeKey, version, 404, nil)
}

func checkReassignedCommission(t *testing.T, j *journey, k *partner.PartnerCase, linked *partnerpb.PartnerCaseLinked, assignee uuid.UUID) {
	t.Helper()
	path := "/agent/partner-cases/" + k.Id.String()
	wallet := "/agent/wallet/cases/" + k.Id.String()
	origin := j.actor
	j.json("POST", path+"/assign", partner.AssignCase{AgentId: assignee}, uuid.NewString(), k.Version, 200, k)
	if k.AssignedAgentId == nil || *k.AssignedAgentId != assignee || k.Link.AssignmentId.String() == linked.Grant.AssignmentId {
		t.Fatal("new assignee did not receive a distinct assignment")
	}
	j.actor = assignee.String()
	j.json("GET", path+"/dossier", nil, "", 0, 404, nil)
	j.json("GET", wallet, nil, "", 0, 404, nil)
	j.actor = origin
	var commission partner.CaseCommission
	j.json("GET", wallet, nil, "", 0, 200, &commission)
	if commission.CaseId != k.Id || commission.Attribution == nil || commission.Attribution.OriginatingAgentId.String() != origin || commission.Attribution.ApplicationId.String() != linked.Attribution.ApplicationId || !commission.Attribution.FixedAt.Equal(linked.Attribution.FixedAt.AsTime()) {
		t.Fatal("commercial attribution changed on reassignment")
	}
	if commission.Tariff == nil || commission.Tariff.RateBps != 100 || commission.Tariff.Incentive == nil || commission.Tariff.Incentive.FinancedCompanies != 0 || commission.Forecast.AmountKopecks != 1000000 || commission.Earned.AmountKopecks != 0 {
		t.Fatal("commercial terms were not frozen at borrower confirmation", commission)
	}
}

func confirmedEvent(t *testing.T, db *pgxpool.Pool) *partnerpb.PartnerEvent {
	t.Helper()
	var count int
	var payload []byte
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM partner_stream_outbox").Scan(&count); err != nil || count != 1 {
		t.Fatal("expected one confirmed invitation event", err, count)
	}
	if err := db.QueryRow(t.Context(), "SELECT payload FROM partner_stream_outbox").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var ev partnerpb.PartnerEvent
	if err := proto.Unmarshal(payload, &ev); err != nil {
		t.Fatal(err)
	}
	return &ev
}

func verifyTerminalClosure(t *testing.T, db *pgxpool.Pool, j *journey, k partner.PartnerCase, path string, snap *assistpb.AssistanceSnapshot) {
	t.Helper()
	created := k.CreatedAt
	closed := created.Add(time.Second)
	reason := domain.ReasonApplicationTerminal
	change := model.AssistanceEvent{Snapshot: domain.Assistance{
		ID: k.Link.AssistanceId, RequestID: uuid.MustParse(snap.AssistanceRequestId), OrgID: k.Link.OrgId,
		Scope:     domain.Scope{NeedID: uuid.MustParse(snap.GetScope().GetNeedId()), ApplicationID: &k.Link.ApplicationId},
		CreatedAt: created, RequestVersion: 1, ConsentVersion: 1, ClientEventVersion: 3,
		Lifecycle: domain.StatusClosed, ClosedAt: &closed, CloseReason: &reason,
	}}
	receiver := AssistanceReceiver{DB: db}
	for range 2 {
		outcome, err := receiver.Execute(t.Context(), change)
		if err != nil || outcome != model.OutcomeApplied {
			t.Fatalf("expected applied assistance closure: %v, %s", err, outcome)
		}
	}
	change.Snapshot.Lifecycle = domain.StatusOpen
	change.Snapshot.ClosedAt = nil
	change.Snapshot.CloseReason = nil
	change.Snapshot.ClientEventVersion = 2
	if _, err := receiver.Execute(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	j.json("GET", path, nil, "", 0, 200, &k)
	if k.Status != "CLOSED" {
		t.Fatal("stale lifecycle event reopened a closed case")
	}
	j.json("GET", path+"/dossier", nil, "", 0, 404, nil)
}

func TestUploadBounds(t *testing.T) {
	header, tail := "%PDF-1.7\n", "\n%%EOF"
	for _, tc := range []struct {
		name                 string
		size                 int
		extraKey, extraValue string
		want                 error
	}{
		{name: "largest allowed PDF", size: documentdelivery.MaxSize},
		{name: "large PDF", size: documentdelivery.MaxSize + 1, want: failure{413, "DOCUMENT_TOO_LARGE"}},
		{name: "oversized metadata", size: 64, extraKey: "coverage_from", extraValue: strings.Repeat("X", 65), want: invalid},
		{name: "repeated type", size: 64, extraKey: "document_type", extraValue: "BUSINESS_PLAN", want: invalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw bytes.Buffer
			writer := multipart.NewWriter(&raw)
			if err := writer.WriteField("document_type", "BUSINESS_PLAN"); err != nil {
				t.Fatal(err)
			}
			if tc.extraKey != "" {
				if err := writer.WriteField(tc.extraKey, tc.extraValue); err != nil {
					t.Fatal(err)
				}
			}
			f, err := writer.CreateFormFile("file", "plan.pdf")
			if err != nil {
				t.Fatal(err)
			}
			pdf := header + strings.Repeat(" ", tc.size-len(header)-len(tail)) + tail
			if _, err = io.WriteString(f, pdf); err != nil {
				t.Fatal(err)
			}
			if err = writer.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/", &raw)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			file, err := readUpload(httptest.NewRecorder(), req)
			if err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if tc.want == nil && !bytes.Equal(file.content, []byte(pdf)) {
				t.Fatal("upload changed the original PDF")
			}
		})
	}
}
