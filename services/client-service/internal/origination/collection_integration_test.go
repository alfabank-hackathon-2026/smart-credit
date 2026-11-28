package origination

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
)

type testUsers map[string]model.Principal

func (v testUsers) Verify(_ context.Context, token string) (model.Principal, error) {
	p, ok := v[token]
	if !ok {
		return p, forbidden
	}
	return p, nil
}

func TestLinkedPrivateCollectionIntegration(t *testing.T) {
	db := testutil.Postgres(t)
	ctx := t.Context()
	user := uuid.MustParse("30000000-0000-4000-8000-000000000001")
	org := uuid.MustParse("20000000-0000-4000-8000-000000000001")
	product, caseID, invitation, agent := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO companies(org_id,inn,name,okved,registered_at) VALUES($1,'7707083893','Демо','10.71','2020-01-01')`, org); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO products(id,version,code,name,purpose_tags,min_amount_kopecks,max_amount_kopecks,min_term_months,max_term_months,required_document_types)
       VALUES($1,1,'DEMO','Демо',ARRAY['WORKING_CAPITAL'],100,100000000,1,36,ARRAY['BANK_STATEMENT','BUSINESS_PLAN'])`, product); err != nil {
		t.Fatal(err)
	}
	plan := []byte("%PDF-1.4\n1 0 obj\n(plan)\nendobj\n%%EOF\n")
	statement := []byte("%PDF-1.4\n1 0 obj\n(private-statement)\nendobj\n%%EOF\n")
	hash := sha256.Sum256(plan)
	now := time.Now().UTC()
	version := int64(1)
	doc := common.DocumentMetadata{Id: uuid.New(), DocumentType: "BUSINESS_PLAN", FileName: "plan.pdf", Sha256: hex.EncodeToString(hash[:]), IsMock: true, UploadedAt: now}
	selectors := partnercheck.Options(now)
	private := []api.CollectionItemSpec{selectors[0].Item}
	purpose := common.PurposeTagWORKINGCAPITAL
	months := 12
	dossier := api.Dossier{CollectionOptions: selectors, CaseId: caseID, Version: 1, Draft: api.DossierDraft{ProductId: &product, ProductVersion: &version, RequestFromClient: &private, Fields: &common.ApplicationFormPatch{Amount: &common.Money{AmountKopecks: 100000000, Currency: "RUB"}, Purpose: &purpose, TermMonths: &months}}, Documents: []common.DocumentMetadata{doc}}
	agencyID := uuid.New()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/agent/partner":
			result(w, api.PartnerAccount{PartnerId: agencyID, Membership: api.PartnerMember{Active: true, AgentId: agent}})
		case "/internal/agent/partner-invitations/" + invitation.String() + "/review":
			result(w, api.BorrowerReview{Dossier: dossier, Inn: "7707083893", Invitation: api.Invitation{Id: invitation, CaseId: caseID, DossierVersion: 1}})
		case "/internal/agent/partner-invitations/" + invitation.String() + "/documents/" + doc.Id.String() + "/content":
			_, _ = w.Write(plan)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "key.pem")
	if err = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := partneridentity.NewSigner(path, "demo", "client-service", "agent-service", "partner-invitations")
	if err != nil {
		t.Fatal(err)
	}
	users := testUsers{"agent": {Role: "AGENT", UserID: agent}, "director": {Role: "CLIENT", UserID: user, OrgID: org}, "employee": {Role: "CLIENT", UserID: uuid.New(), OrgID: org}}
	store := testutil.Documents(t)
	poolConfig := db.Config()
	poolConfig.MaxConns = 1
	appPool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appPool.Close)
	svc := New(appPool, store, users, signer, nil, upstream.URL).WithDocumentAnalysis("on")
	checkInvitationPDF(t, svc, invitation, doc, plan)
	confirmed := &pb.InvitationConfirmed{OrgId: org.String(), ConfirmedByUserId: user.String(), InvitationId: invitation.String(), CaseId: caseID.String(), AssignedAgentId: agent.String(), AssignmentId: uuid.NewString(), PartnerId: agencyID.String(), OriginatingAgentId: agent.String(), DossierVersion: 1, ConsentVersion: 1, ConfirmedAt: timestamppb.New(now), AgentAllowedRequirementIds: []string{selectors[1].Item.RequirementId}}
	event := &pb.PartnerEvent{AggregateId: invitation.String(), Payload: &pb.PartnerEvent_InvitationConfirmed{InvitationConfirmed: confirmed}}
	for range 2 {
		if err = svc.HandleEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	var app uuid.UUID
	if err = db.QueryRow(ctx, "SELECT application_id FROM partner_applications WHERE case_id=$1", caseID).Scan(&app); err != nil {
		t.Fatal(err)
	}
	checkLinkedDraft(t, svc, app, org, len(selectors))
	for _, s := range selectors[:2] {
		sel, err := partnercheck.ToProto(s.Item)
		if err != nil {
			t.Fatal(err)
		}
		request := &pb.CollectionRequested{ApplicationId: app.String(), Item: sel, RequestRevision: 1}
		for range 2 {
			if err = svc.HandleEvent(ctx, &pb.PartnerEvent{AggregateId: app.String(), Payload: &pb.PartnerEvent_CollectionRequested{CollectionRequested: request}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	a := "/agent/partner-cases/" + caseID.String() + "/collection"
	b := "/client/applications/" + app.String() + "/partner-collection"
	invoke := func(who, method, path string, body []byte, typ string, expected int, key string) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+who)
		req.Header.Set("If-Match", `"1"`)
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", typ)
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, req)
		if w.Code != expected {
			t.Fatalf("%s %s expected %d got %d, %s", method, path, expected, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	invoke("employee", "GET", b, nil, "", 403, "")
	var ready api.AgentCollection
	if err = json.Unmarshal(invoke("agent", "GET", a, nil, "", 200, ""), &ready); err != nil || len(ready.Tasks) != 1 || ready.Tasks[0].Item.RequirementId != selectors[1].Item.RequirementId {
		t.Fatalf("incorrect initial agent projection: %+v", ready)
	}
	var upload bytes.Buffer
	mw := multipart.NewWriter(&upload)
	file, err := mw.CreateFormFile("file", "private.pdf")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.Write(statement)
	_ = mw.Close()
	keyID := uuid.NewString()
	for range 2 {
		invoke("director", "POST", b+"/"+private[0].RequirementId+"/answer", upload.Bytes(), mw.FormDataContentType(), 200, keyID)
	}
	var docID uuid.UUID
	if err = db.QueryRow(ctx, `SELECT document_id FROM partner_delivered_documents WHERE application_id=$1 AND requirement_id=$2`, app, private[0].RequirementId).Scan(&docID); err != nil {
		t.Fatal(err)
	}
	repo := application.New(application.Adapt(db), store).WithDocumentAnalysis("on")
	checkDeliveredDocument(t, repo, app, doc.Id, plan)
	checkDeliveredDocument(t, repo, app, docID, statement)
	invoke("director", "PUT", b+"/"+selectors[1].Item.RequirementId+"/access", []byte(`{"recipient":"BORROWER_DIRECT"}`), "application/json", 200, uuid.NewString())
	invoke("agent", "POST", a+"/"+selectors[1].Item.RequirementId+"/answer", upload.Bytes(), mw.FormDataContentType(), 404, uuid.NewString())
	raw := invoke("agent", "GET", a, nil, "", 200, "")
	if bytes.Contains(raw, []byte("private.pdf")) || bytes.Contains(raw, []byte(docID.String())) || bytes.Contains(raw, []byte(private[0].RequirementId)) {
		t.Fatal("private response appeared in agent projection")
	}
}

func checkDeliveredDocument(t *testing.T, repo *application.Repository, app, id uuid.UUID, original []byte) {
	t.Helper()
	ctx := t.Context()
	params := model.GetDocumentContentParams{ApplicationID: app, DocumentID: id, AllowPartnerIntake: true}
	content, err := repo.GetDocumentContent(ctx, params)
	if err != nil || !bytes.Equal(content.Content, original) {
		t.Fatalf("expected original for delivered document %s: %v", id, err)
	}
	analysis, err := repo.GetDocumentAnalysis(ctx, params)
	sum := sha256.Sum256(original)
	if err != nil || analysis.State != "queued" || analysis.DocumentID != id || analysis.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("expected queued analysis of delivered document %s, got %+v, %v", id, analysis, err)
	}
	params.AllowPartnerIntake = false
	if _, err := repo.GetDocumentAnalysis(ctx, params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("private analysis visible without analyst role: %v", err)
	}
	if _, err := repo.GetDocumentContent(ctx, params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("private original visible without analyst role: %v", err)
	}
}

func checkLinkedDraft(t *testing.T, svc *Service, app, org uuid.UUID, options int) {
	t.Helper()
	ctx := t.Context()
	var payload []byte
	if err := svc.db.QueryRow(ctx, `SELECT payload FROM partner_stream_outbox WHERE topic=$1 AND aggregate_id=$2`, intakeClient, app.String()).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var intake pb.PartnerEvent
	if err := proto.Unmarshal(payload, &intake); err != nil || len(intake.GetIntakeSubmitted().GetCollectionOptions()) != options {
		t.Fatal("frozen checklist missing from bank intake", err)
	}
	draft, err := application.New(application.Adapt(svc.db), svc.store).Get(ctx, org, app)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range draft.AllowedActions {
		if action == "SUBMIT" || action == "DELETE_DRAFT" {
			t.Fatal("sealed draft exposes action before bank collection", action)
		}
	}
	regular := middleware.RequireClient(svc.users, svc.WrapBorrowerCommands(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })))
	applicationPath := "/client/applications/" + app.String()
	for _, check := range []struct{ method, path string }{{"GET", applicationPath}, {"POST", applicationPath + "/sign"}} {
		req := httptest.NewRequest(check.method, check.path, nil)
		req.Header.Set("Authorization", "Bearer employee")
		w := httptest.NewRecorder()
		regular.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatalf("employee without mandate on linked application: %d", w.Code)
		}
	}
}

func checkInvitationPDF(t *testing.T, svc *Service, invitation uuid.UUID, doc common.DocumentMetadata, data []byte) {
	t.Helper()
	path := "/client/partner-invitations/" + invitation.String() + "/documents/" + doc.Id.String()
	for _, mode := range []struct{ query, disposition string }{{"", "inline"}, {"?download=true", "attachment"}} {
		req := httptest.NewRequest(http.MethodGet, path+mode.query, nil)
		req.Header.Set("Authorization", "Bearer director")
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, req)
		disposition, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), data) || err != nil || disposition != mode.disposition || params["filename"] != doc.FileName {
			t.Fatalf("sealed PDF response: status %d disposition %q", w.Code, disposition)
		}
		if w.Header().Get("Content-Type") != "application/pdf" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
			w.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("missing protected PDF response headers")
		}
	}
}

func TestSealedFormTermBounds(t *testing.T) {
	maximum := int(math.MaxInt32)
	out, err := formProto(&common.ApplicationFormPatch{TermMonths: &maximum})
	if err != nil || out.GetTermMonths() != math.MaxInt32 {
		t.Fatal("maximum supported term changed", err)
	}
	invalid := []int{-1, 0}
	if strconv.IntSize > 32 {
		invalid = append(invalid, maximum+1)
	}
	for _, term := range invalid {
		if _, err = formProto(&common.ApplicationFormPatch{TermMonths: &term}); !errors.Is(err, badDossier) {
			t.Fatalf("term %d: %v", term, err)
		}
	}
}
