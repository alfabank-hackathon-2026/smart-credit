package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/settlement"
)

type Handler struct {
	wallet    *settlement.Service
	db        *pgxpool.Pool
	verify    *partneridentity.Verifier
	sign      *partneridentity.Signer
	clientURL string
	client    *http.Client
}

func New(db *pgxpool.Pool, verify *partneridentity.Verifier, sign *partneridentity.Signer, clientURL string, wallet *settlement.Service) *Handler {
	return &Handler{wallet: wallet, db: db, verify: verify, sign: sign, clientURL: strings.TrimRight(clientURL, "/"), client: &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type result struct {
	status  int
	version int64
	body    any
	file    *fileResult
}
type fileResult struct {
	meta    common.DocumentMetadata
	content []byte
}

func jsonResult(status int, version int64, v any) result {
	return result{status: status, version: version, body: v}
}

type failure struct {
	status int
	code   string
}

func (e failure) Error() string { return e.code }

var (
	missing     = failure{404, "NOT_FOUND"}
	invalid     = failure{400, "INVALID_REQUEST"}
	conflict    = failure{409, "VERSION_OR_STATE_CONFLICT"}
	unavailable = failure{503, "PARTNER_SERVICE_UNAVAILABLE"}
	rule        = failure{422, "INVALID_DOSSIER"}
)

type call struct {
	*http.Request
	ctx            context.Context
	tx             pgx.Tx
	actor          uuid.UUID
	account        partner.PartnerAccount
	kase           partner.PartnerCase
	expected       int64
	raw            []byte
	upload         *fileResult
	representation *partner.AgentRepresentation
	borrower       partner.VerifiedBorrower
}
type action func(*call) (result, error)

func (h *Handler) Wrap(next http.Handler, verifier authmiddleware.Verifier) http.Handler {
	public := http.NewServeMux()
	internal := http.NewServeMux()
	register := func(mux *http.ServeMux, method, path string, a action) {
		mux.HandleFunc(method+" "+path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			out, err := h.execute(w, r, a, mux == internal)
			if err != nil {
				h.writeError(w, r, err)
				return
			}
			if out.version > 0 {
				w.Header().Set("ETag", fmt.Sprintf("%q", strconv.FormatInt(out.version, 10)))
			}
			if out.file != nil {
				documentdelivery.Headers(w, out.file.meta.FileName, out.file.content, "application/pdf", r.URL.Query().Get("download") == "true")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(out.file.content)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(out.status)
			_ = json.NewEncoder(w).Encode(out.body)
		})
	}
	register(public, http.MethodGet, "/agent/partner/members", h.members)
	register(public, http.MethodGet, "/agent/partner-products", h.catalog)
	register(public, http.MethodGet, "/agent/prospects", h.listProspects)
	register(public, http.MethodPost, "/agent/prospects", h.createProspect)
	register(public, http.MethodGet, "/agent/prospects/{prospect_id}", h.getProspect)
	register(public, http.MethodPut, "/agent/prospects/{prospect_id}", h.updateProspect)
	const cases = "/agent/partner-cases"
	const one = cases + "/{case_id}"
	register(public, http.MethodGet, cases, h.listCases)
	register(public, http.MethodPost, cases, h.openCase)
	register(public, http.MethodGet, one, h.getCase)
	register(public, http.MethodPost, one+"/claim", h.claim)
	register(public, http.MethodPost, one+"/assign", h.assign)
	register(public, http.MethodPost, one+"/close", h.closeCase)
	register(public, http.MethodGet, one+"/dossier", h.getDossier)
	register(public, http.MethodPut, one+"/dossier", h.replaceDossier)
	register(public, http.MethodPost, one+"/dossier/documents", h.uploadDocument)
	register(public, http.MethodGet, one+"/dossier/documents/{document_id}", h.download)
	register(public, http.MethodDelete, one+"/dossier/documents/{document_id}", h.removeDocument)
	register(public, http.MethodPost, one+"/invitations", h.issue)
	register(public, http.MethodPost, one+"/submit", h.documentedSubmission)
	public.HandleFunc("GET "+one+"/collection", h.proxyCollection)
	public.HandleFunc("POST "+one+"/collection/{requirement_id}/answer", h.proxyCollection)
	register(public, http.MethodGet, one+"/application", h.application)
	register(public, http.MethodPost, one+"/application", h.application)
	register(public, http.MethodGet, one+"/invitations/{invitation_id}", h.invitation)
	register(public, http.MethodPost, one+"/invitations/{invitation_id}/revoke", h.revoke)
	const invitations = "/internal/agent/partner-invitations"
	register(internal, http.MethodPost, invitations+"/resolve", h.resolve)
	register(internal, http.MethodPost, invitations+"/{invitation_id}/review", h.review)
	register(internal, http.MethodPost, invitations+"/{invitation_id}/decision", h.decision)
	register(internal, http.MethodPost, invitations+"/{invitation_id}/documents/{document_id}/content", h.readFile)
	protected := authmiddleware.RequireAgent(verifier, public)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, invitations+"/"):
			auth := strings.Fields(r.Header.Get("Authorization"))
			if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") || !h.verify.Verify(auth[1]) {
				httpjson.Problem(w, 401, "UNAUTHORIZED")
				return
			}
			internal.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/agent/partner/") || r.URL.Path == "/agent/partner-products" || r.URL.Path == "/agent/prospects" || strings.HasPrefix(r.URL.Path, "/agent/prospects/") || r.URL.Path == cases || strings.HasPrefix(r.URL.Path, cases+"/"):
			protected.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var f failure
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &f):
		httpjson.Problem(w, f.status, f.code)
	case errors.Is(err, pgx.ErrNoRows):
		httpjson.Problem(w, 404, "NOT_FOUND")
	case errors.As(err, &pg) && pg.Code == "23505":
		httpjson.Problem(w, 409, "CONFLICT")
	default:
		// Database errors can carry submitted values. Log only their class.
		slog.ErrorContext(r.Context(), "partner request failed", "method", r.Method, "route", r.Pattern, "error", err)
		httpjson.Problem(w, 500, "INTERNAL_ERROR")
	}
}

func decode(raw []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || d.Decode(dst) != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return invalid
	}
	return nil
}

func (h *Handler) execute(w http.ResponseWriter, r *http.Request, a action, internal bool) (result, error) {
	c := &call{Request: r, ctx: r.Context()}
	if err := c.readRequest(w); err != nil {
		return result{}, err
	}
	tx, err := h.db.Begin(c.ctx)
	if err != nil {
		return result{}, err
	}
	defer func() { _ = tx.Rollback(c.ctx) }()
	c.tx = tx
	if err := c.identify(internal); err != nil {
		return result{}, err
	}
	if err := c.authorizeCase(); err != nil {
		return result{}, err
	}
	if internal && r.PathValue("invitation_id") != "" {
		if _, err = h.bound(c); err != nil {
			return result{}, err
		}
	}
	readOnlyInternal := internal && (strings.HasSuffix(r.URL.Path, "/review") || strings.HasSuffix(r.URL.Path, "/content"))
	var out result
	if r.Method == http.MethodGet || readOnlyInternal {
		out, err = a(c)
	} else {
		key, parseErr := uuid.Parse(r.Header.Get("Idempotency-Key"))
		if parseErr != nil || key == uuid.Nil {
			return result{}, invalid
		}
		out, err = h.command(c, key, a)
	}
	if err != nil {
		return result{}, err
	}
	if err = tx.Commit(c.ctx); err != nil {
		return result{}, err
	}
	return out, nil
}

func (c *call) readRequest(w http.ResponseWriter) error {
	media, _, _ := mime.ParseMediaType(c.Header.Get("Content-Type"))
	if c.Method != http.MethodGet {
		if media == "multipart/form-data" {
			var err error
			c.upload, err = readUpload(w, c.Request)
			if err != nil {
				return err
			}
		} else {
			raw, err := io.ReadAll(http.MaxBytesReader(w, c.Body, 512<<10))
			if err != nil {
				return failure{413, "BODY_TOO_LARGE"}
			}
			c.raw = raw
		}
	}
	if header := c.Header.Get("If-Match"); header != "" {
		n, err := strconv.ParseInt(strings.Trim(header, "\""), 10, 64)
		if err != nil || n < 1 || header != fmt.Sprintf("\"%d\"", n) {
			return invalid
		}
		c.expected = n
	}
	return nil
}

func (c *call) identify(internal bool) error {
	if !internal {
		c.actor, _ = authmiddleware.AgentID(c.ctx)
		return c.loadAccount()
	}
	var body struct {
		Borrower partner.VerifiedBorrower `json:"borrower"`
	}
	if json.Unmarshal(c.raw, &body) != nil || body.Borrower.UserId == uuid.Nil || body.Borrower.OrgId == uuid.Nil || !innPattern.MatchString(body.Borrower.VerifiedInn) {
		return invalid
	}
	c.borrower = body.Borrower
	c.actor = c.borrower.UserId
	return nil
}

func (c *call) authorizeCase() error {
	id := c.PathValue("case_id")
	if id == "" {
		return nil
	}

	kase, err := c.loadCase(id)
	if err != nil {
		return err
	}
	c.kase = kase
	// Once handed off, the original agent-side archive cannot honour live
	// borrower privacy changes. All subsequent access uses client-service's
	// scoped application and collection endpoints, including command replays.
	if (kase.Status == partner.CaseStatusLINKING || kase.Status == partner.CaseStatusLINKED) && strings.Contains(c.URL.Path, "/dossier") {
		return missing
	}
	var active bool
	if err := c.tx.QueryRow(c.ctx, `SELECT NOT EXISTS(SELECT 1 FROM agents WHERE id=$1 AND NOT is_active)`, c.actor).Scan(&active); err != nil {
		return err
	}
	if !active {
		return missing
	}

	member := c.account.Membership.Role == partner.MANAGER || c.kase.AssignedAgentId != nil && *c.kase.AssignedAgentId == c.actor
	caseSummary := c.Method == http.MethodGet && c.URL.Path == "/agent/partner-cases/"+id
	// Closing removes the assignee. A retry can still recover the original
	// actor's receipt, which is scoped to the command key in command().
	closeReceipt := c.kase.Status == partner.CaseStatusCLOSED && c.Method == http.MethodPost && strings.HasSuffix(c.URL.Path, "/close")
	if c.kase.Status == partner.CaseStatusCLOSED && !caseSummary && !closeReceipt {
		return missing
	}
	if !member && strings.HasSuffix(c.URL.Path, "/claim") && c.kase.Status != partner.CaseStatusAVAILABLE {
		return conflict
	}
	visibleAvailable := c.kase.Status == partner.CaseStatusAVAILABLE && (caseSummary || strings.HasSuffix(c.URL.Path, "/claim")) || caseSummary && c.kase.Status == partner.CaseStatusCLOSED && c.kase.OriginatingAgentId == c.actor
	if !member && !visibleAvailable && !closeReceipt {
		return missing
	}
	return nil
}

func (h *Handler) command(c *call, key uuid.UUID, a action) (result, error) {
	route := c.Method + " " + c.URL.Path
	payload := c.raw
	if c.upload != nil {
		payload, _ = json.Marshal(struct {
			Name, Hash string
			Type       common.DocumentType
			Period     *common.DatePeriod
		}{c.upload.meta.FileName, c.upload.meta.Sha256, c.upload.meta.DocumentType, c.upload.meta.CoveragePeriod})
	}
	d := sha256.New()
	d.Write([]byte(c.Header.Get("If-Match") + "\n"))
	d.Write(payload)
	digest := d.Sum(nil)
	var stored []byte
	var out result
	var raw json.RawMessage
	if _, err := c.tx.Exec(c.ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", c.actor.String()+route+key.String()); err != nil {
		return out, err
	}
	err := c.tx.QueryRow(c.ctx, "SELECT digest,status,version,result FROM partner_commands WHERE actor_id=$1 AND route=$2 AND key=$3", c.actor, route, key).Scan(&stored, &out.status, &out.version, &raw)
	if err == nil {
		if !bytes.Equal(stored, digest) {
			return result{}, conflict
		}
		// Re-resolving a link must check expiry, supersession and the bound identity.
		if strings.HasSuffix(route, "/resolve") {
			return a(c)
		}
		if strings.HasSuffix(route, "/invitations") {
			var inv partner.Invitation
			if err = json.Unmarshal(raw, &inv); err != nil {
				return result{}, err
			}
			var pending bool
			if err = c.tx.QueryRow(c.ctx, "SELECT status='PENDING' AND expires_at>now() FROM partner_invitations WHERE id=$1", inv.Id).Scan(&pending); err != nil {
				return result{}, err
			}
			if !pending {
				return result{}, conflict
			}
			token, e := h.sign.InvitationToken(inv.Id.String())
			if e != nil {
				return result{}, unavailable
			}
			out.body = partner.IssuedInvitation{Invitation: inv, InvitationToken: token}
		} else {
			out.body = raw
		}
		return out, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result{}, err
	}
	out, err = a(c)
	if err != nil {
		return result{}, err
	}
	cached := out.body
	if issued, ok := cached.(partner.IssuedInvitation); ok {
		cached = issued.Invitation
	}
	if strings.HasSuffix(route, "/resolve") {
		cached = struct{}{}
	}
	encoded, err := json.Marshal(cached)
	if err != nil {
		return result{}, err
	}
	_, err = c.tx.Exec(c.ctx, "INSERT INTO partner_commands(actor_id,route,key,digest,status,version,result) VALUES($1,$2,$3,$4,$5,$6,$7)", c.actor, route, key, digest, out.status, out.version, encoded)
	return out, err
}
