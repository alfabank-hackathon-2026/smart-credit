package settlement

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	common "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	partner "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	api "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated/settlements"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
)

type Handler struct {
	api.Unimplemented
	service  *Service
	verifier auth.Verifier
}

func NewHandler(s *Service, v auth.Verifier) *Handler { return &Handler{service: s, verifier: v} }

type principalKey struct{}

// Wrap routes settlement and membership requests ahead of the legacy AGENT-only
// middleware. Each new route verifies its own required global and agency roles.
func (h *Handler) Wrap(next http.Handler) http.Handler {
	generated := api.HandlerWithOptions(h, api.ChiServerOptions{ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
		httpjson.Problem(w, 400, "INVALID_REQUEST_PARAMETER")
	}})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/partner" && !strings.HasPrefix(r.URL.Path, "/agent/wallet") && !strings.HasPrefix(r.URL.Path, "/backoffice/partner-settlements/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || h.verifier == nil {
			httpjson.Problem(w, 401, "UNAUTHORIZED")
			return
		}
		principal, err := h.verifier.Verify(r.Context(), fields[1])
		if err != nil || principal.UserID == uuid.Nil {
			httpjson.Problem(w, 401, "UNAUTHORIZED")
			return
		}
		required := roleAgent
		if strings.HasPrefix(r.URL.Path, "/backoffice/") {
			required = roleAdmin
		}
		if principal.Role != required {
			httpjson.Problem(w, 403, "FORBIDDEN")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal))
		if r.URL.Path == "/agent/partner" && r.Method == http.MethodGet {
			h.account(w, r)
			return
		}
		generated.ServeHTTP(w, r)
	})
}

type problem struct {
	status int
	code   string
}

func (p problem) Error() string { return p.code }
func bad(code string) error     { return problem{409, code} }
func missing() error            { return problem{404, "NOT_FOUND"} }

type scope struct {
	actor       jwt.Principal
	partner     uuid.UUID
	role        string
	legal       string
	displayName string
}
type result struct {
	body        any
	status      int
	etag        string
	file        *documentFile
	failureCode string
}
type action func(context.Context, pgx.Tx, scope) (result, error)

func (h *Handler) run(w http.ResponseWriter, r *http.Request, manager bool, fn action) {
	ctx := r.Context()
	tx, err := h.service.DB.Begin(ctx)
	if err != nil {
		httpjson.Problem(w, 503, "TEMPORARILY_UNAVAILABLE")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	sc := scope{actor: ctx.Value(principalKey{}).(jwt.Principal)}
	if sc.actor.Role == roleAgent {
		err = tx.QueryRow(ctx, `SELECT m.partner_id,m.role,p.legal_name,m.display_name FROM active_partner_members m JOIN settlement_partners p ON p.id=m.partner_id WHERE m.agent_id=$1 FOR SHARE OF m`, sc.actor.UserID).Scan(&sc.partner, &sc.role, &sc.legal, &sc.displayName)
		if errors.Is(err, pgx.ErrNoRows) {
			err = problem{403, "ACTIVE_PARTNER_MEMBERSHIP_REQUIRED"}
		}
		if err == nil && manager && sc.role != "MANAGER" {
			err = problem{403, "PARTNER_MANAGER_REQUIRED"}
		}
	}
	if err == nil {
		err = lock(ctx, tx)
	}
	var out result
	if err == nil {
		out, err = fn(ctx, tx, sc)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		var p problem
		switch {
		case errors.As(err, &p):
			httpjson.Problem(w, p.status, p.code)
		case errors.Is(err, pgx.ErrNoRows):
			httpjson.Problem(w, 404, "NOT_FOUND")
		default:
			httpjson.Problem(w, 503, "TEMPORARILY_UNAVAILABLE")
		}
		return
	}
	if out.status == 0 {
		out.status = 200
	}
	if out.etag != "" {
		w.Header().Set("ETag", out.etag)
	}
	if out.failureCode != "" {
		httpjson.Problem(w, 503, out.failureCode)
		return
	}
	if out.file != nil {
		documentdelivery.Headers(w, out.file.name, out.file.content, "application/pdf", true)
		w.WriteHeader(out.status)
		_, _ = w.Write(out.file.content)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(out.status)
	_ = json.NewEncoder(w).Encode(out.body)
}

func readBody(r *http.Request, v any) error {
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return problem{400, "INVALID_REQUEST_BODY"}
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return problem{400, "INVALID_REQUEST_BODY"}
	}
	return nil
}
func etag(n int64) string { return fmt.Sprintf("\"%d\"", n) }
func match(r *http.Request, n int64) error {
	if r.Header.Get("If-Match") != etag(n) {
		return bad("VERSION_CONFLICT")
	}
	return nil
}

func command(ctx context.Context, tx pgx.Tx, r *http.Request, sc scope, body any, fn func() (result, error)) (result, error) {
	key, err := uuid.Parse(r.Header.Get("Idempotency-Key"))
	if err != nil || key == uuid.Nil {
		return result{}, problem{400, "IDEMPOTENCY_KEY_REQUIRED"}
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(r.Method+"\n"+r.URL.Path+"\n"+r.Header.Get("If-Match")+"\n"+string(encode(body)))))
	var previous string
	var b []byte
	var out result
	err = tx.QueryRow(ctx, `SELECT fingerprint,status,etag,response FROM settlement_commands WHERE actor_id=$1 AND command_key=$2`, sc.actor.UserID, key).Scan(&previous, &out.status, &out.etag, &b)
	if err == nil {
		if previous != fingerprint {
			return result{}, bad("IDEMPOTENCY_CONFLICT")
		}
		out.body = json.RawMessage(b)
		return out, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return result{}, err
	}
	out, err = fn()
	if err != nil {
		return out, err
	}
	if out.status == 0 {
		out.status = 200
	}
	_, err = tx.Exec(ctx, `INSERT INTO settlement_commands(actor_id,command_key,fingerprint,status,etag,response) VALUES($1,$2,$3,$4,$5,$6)`, sc.actor.UserID, key, fingerprint, out.status, out.etag, encode(out.body))
	return out, err
}

func statement(ctx context.Context, tx pgx.Tx, id uuid.UUID, sc scope) (partner.Statement, error) {
	var v partner.Statement
	var b []byte
	err := tx.QueryRow(ctx, `SELECT payload FROM settlement_statements WHERE id=$1 AND ($2::uuid IS NULL OR partner_id=$2)`, id, optionalPartner(sc)).Scan(&b)
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

func payout(ctx context.Context, tx pgx.Tx, id uuid.UUID, sc scope) (partner.Payout, error) {
	var v partner.Payout
	var b []byte
	err := tx.QueryRow(ctx, `SELECT payload FROM settlement_payouts WHERE id=$1 AND ($2::uuid IS NULL OR partner_id=$2)`, id, optionalPartner(sc)).Scan(&b)
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

func optionalPartner(sc scope) any {
	if sc.actor.Role == roleAdmin {
		return nil
	}
	return sc.partner
}

func saveStatement(ctx context.Context, tx pgx.Tx, s partner.Statement) error {
	_, err := tx.Exec(ctx, `UPDATE settlement_statements SET payload=$2 WHERE id=$1`, s.Id, encode(s))
	return err
}

func savePayout(ctx context.Context, tx pgx.Tx, p partner.Payout) error {
	_, err := tx.Exec(ctx, `UPDATE settlement_payouts SET payload=$2 WHERE id=$1`, p.Id, encode(p))
	return err
}

func (h *Handler) account(w http.ResponseWriter, r *http.Request) {
	h.run(w, r, false, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		return result{body: partner.PartnerAccount{PartnerId: sc.partner, LegalName: sc.legal, Membership: partner.PartnerMember{AgentId: sc.actor.UserID, Active: true, Role: partner.PartnerRole(sc.role), DisplayName: sc.displayName}}}, nil
	})
}

func (h *Handler) GetPartnerWallet(w http.ResponseWriter, r *http.Request) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		v := partner.WalletSummary{PartnerId: sc.partner, AsOf: h.service.now(), Forecast: money(0), Unsettled: signed(0), Payable: money(0), InTransfer: money(0), Paid: money(0)}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount),0) FROM settlement_entries WHERE partner_id=$1 AND statement_id IS NULL`, sc.partner).Scan(&v.Unsettled.AmountKopecks); err != nil {
			return result{}, err
		}
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(GREATEST(0,round(expected_funding::numeric*(tariff->>'rate_bps')::integer/10000)-percent_total)),0)::bigint FROM settlement_attributions WHERE partner_id=$1`, sc.partner).Scan(&v.Forecast.AmountKopecks); err != nil {
			return result{}, err
		}
		rows, err := tx.Query(ctx, `SELECT payload FROM settlement_statements WHERE partner_id=$1`, sc.partner)
		if err != nil {
			return result{}, err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			var s partner.Statement
			if err := rows.Scan(&b); err != nil {
				return result{}, err
			}
			if err := json.Unmarshal(b, &s); err != nil {
				return result{}, err
			}
			switch s.Status {
			case statusApproved:
				if s.Total.AmountKopecks > 0 {
					v.Payable.AmountKopecks += s.Total.AmountKopecks
				}
			case statusPaying:
				v.InTransfer.AmountKopecks += s.Total.AmountKopecks
			case statusPaid:
				v.Paid.AmountKopecks += s.Total.AmountKopecks
			}
		}
		if rows.Err() != nil {
			return result{}, rows.Err()
		}
		period := month(h.service.now())
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM settlement_financed_companies WHERE partner_id=$1 AND to_char(first_financed_on,'YYYY-MM')=$2`, sc.partner, period).Scan(&count); err != nil {
			return result{}, err
		}
		rate := 100
		if count >= 5 {
			rate = 110
		}
		v.TierProgress = &partner.PartnerTierProgress{Period: period, FinancedCompanies: count, TargetCompanies: 5, NextRateBps: rate}
		return result{body: v}, nil
	})
}

func (h *Handler) GetCaseCommission(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.run(w, r, false, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		var app string
		if err := tx.QueryRow(ctx, `SELECT application_id::text FROM settlement_attributions WHERE case_id=$1 AND partner_id=$2 AND (originating_agent_id=$3 OR $4='MANAGER')`, id, sc.partner, sc.actor.UserID, sc.role).Scan(&app); err != nil {
			return result{}, err
		}
		a, err := loadAttribution(ctx, tx, app)
		if err != nil {
			return result{}, err
		}
		forecast := percentage(a.expected, a.tariff.RateBps) - a.percent
		if forecast < 0 {
			forecast = 0
		}
		v := partner.CaseCommission{CaseId: id, Earned: signed(a.percent + a.bonus), Forecast: money(forecast), Paid: money(0), Tariff: &a.tariff, Attribution: &partner.Attribution{ApplicationId: a.app, CaseId: a.caseID, PartnerId: a.partner, OriginatingAgentId: a.origin, Channel: roleAgent, FixedAt: a.fixed}}
		status := partner.CaseCommissionNewCustomerBonusStatus("PENDING_BANK")
		var eligible bool
		err = tx.QueryRow(ctx, `SELECT eligible FROM settlement_qualifications WHERE application_id=$1`, app).Scan(&eligible)
		if err == nil {
			status = "INELIGIBLE"
			if eligible {
				status = "BELOW_THRESHOLD"
				if a.bonus > 0 {
					status = "EARNED"
				} else {
					var had bool
					if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM settlement_entries WHERE application_id=$1 AND component='BONUS' AND amount>0)`, app).Scan(&had); err != nil {
						return result{}, err
					}
					if had {
						status = "REVERSED"
					}
				}
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return result{}, err
		}
		v.NewCustomerBonusStatus = &status
		err = tx.QueryRow(ctx, `SELECT COALESCE(sum(e.amount),0) FROM settlement_entries e JOIN settlement_statements s ON s.id=e.statement_id WHERE e.application_id=$1 AND s.payload->>'status'='PAID'`, app).Scan(&v.Paid.AmountKopecks)
		return result{body: v}, err
	})
}

func page(cursor *common.Cursor, limit *common.Limit) (uuid.UUID, int, error) {
	id := uuid.Nil
	n := 50
	if limit != nil {
		n = *limit
	}
	if n < 1 || n > 200 {
		return id, 0, problem{400, "INVALID_PAGE_LIMIT"}
	}
	if cursor != nil {
		raw, err := base64.RawURLEncoding.DecodeString(*cursor)
		if err != nil {
			return id, 0, problem{400, "INVALID_CURSOR"}
		}
		id, err = uuid.Parse(string(raw))
		if err != nil {
			return id, 0, problem{400, "INVALID_CURSOR"}
		}
	}
	return id, n, nil
}

func cursor(id uuid.UUID) *string {
	s := base64.RawURLEncoding.EncodeToString([]byte(id.String()))
	return &s
}

func entries(ctx context.Context, tx pgx.Tx, sc scope, statementID, caseID *uuid.UUID, c *common.Cursor, l *common.Limit) (partner.EntryPage, error) {
	id, n, err := page(c, l)
	v := partner.EntryPage{Items: []partner.WalletEntry{}}
	if err != nil {
		return v, err
	}
	rows, err := tx.Query(ctx, `SELECT payload,statement_id FROM settlement_entries WHERE ($1::uuid IS NULL OR partner_id=$1) AND ($2::uuid IS NULL OR statement_id=$2) AND ($3::uuid IS NULL OR case_id=$3) AND id>$4 ORDER BY id LIMIT $5`, optionalPartner(sc), statementID, caseID, id, n+1)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var sid *uuid.UUID
		if err := rows.Scan(&b, &sid); err != nil {
			return v, err
		}
		var e partner.WalletEntry
		if err := json.Unmarshal(b, &e); err != nil {
			return v, err
		}
		e.StatementId = sid
		v.Items = append(v.Items, e)
	}
	if len(v.Items) > n {
		v.Items = v.Items[:n]
		v.NextCursor = cursor(v.Items[n-1].Id)
	}
	return v, rows.Err()
}

func (h *Handler) ListPartnerEntries(w http.ResponseWriter, r *http.Request, p api.ListPartnerEntriesParams) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		if p.StatementId != nil {
			if _, err := statement(ctx, tx, *p.StatementId, sc); err != nil {
				return result{}, err
			}
		}
		v, err := entries(ctx, tx, sc, p.StatementId, p.CaseId, p.Cursor, p.Limit)
		return result{body: v}, err
	})
}

func (h *Handler) ListStatementEntries(w http.ResponseWriter, r *http.Request, id common.Id, p api.ListStatementEntriesParams) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		if _, err := statement(ctx, tx, id, sc); err != nil {
			return result{}, err
		}
		v, err := entries(ctx, tx, sc, &id, nil, p.Cursor, p.Limit)
		return result{body: v}, err
	})
}

func (h *Handler) GetPartnerStatement(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.getStatement(w, r, id)
}

func (h *Handler) GetSettlementStatement(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.getStatement(w, r, id)
}

func (h *Handler) getStatement(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		s, err := statement(ctx, tx, id, sc)
		return result{body: s, etag: etag(s.Version)}, err
	})
}

func (h *Handler) GetPartnerPayout(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.getPayout(w, r, id)
}

func (h *Handler) GetSettlementPayout(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.getPayout(w, r, id)
}

func (h *Handler) getPayout(w http.ResponseWriter, r *http.Request, id common.Id) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		p, err := payout(ctx, tx, id, sc)
		return result{body: p, etag: etag(p.Version)}, err
	})
}

func (h *Handler) ListPartnerStatements(w http.ResponseWriter, r *http.Request, p api.ListPartnerStatementsParams) {
	h.listStatements(w, r, api.ListSettlementStatementsParams{Cursor: p.Cursor, Limit: p.Limit})
}

func (h *Handler) ListSettlementStatements(w http.ResponseWriter, r *http.Request, p api.ListSettlementStatementsParams) {
	h.listStatements(w, r, p)
}

func (h *Handler) listStatements(w http.ResponseWriter, r *http.Request, p api.ListSettlementStatementsParams) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		id, n, err := page(p.Cursor, p.Limit)
		if err != nil {
			return result{}, err
		}
		partnerID := optionalPartner(sc)
		if p.PartnerId != nil && sc.actor.Role == roleAdmin {
			partnerID = p.PartnerId
		}
		rows, err := tx.Query(ctx, `SELECT payload FROM settlement_statements WHERE ($1::uuid IS NULL OR partner_id=$1) AND ($2::text IS NULL OR period=$2) AND ($3::text IS NULL OR payload->>'status'=$3) AND id>$4 ORDER BY id LIMIT $5`, partnerID, p.Period, p.Status, id, n+1)
		if err != nil {
			return result{}, err
		}
		defer rows.Close()
		v := partner.StatementPage{Items: []partner.Statement{}}
		for rows.Next() {
			var b []byte
			var s partner.Statement
			if err := rows.Scan(&b); err != nil {
				return result{}, err
			}
			if err := json.Unmarshal(b, &s); err != nil {
				return result{}, err
			}
			v.Items = append(v.Items, s)
		}
		if len(v.Items) > n {
			v.Items = v.Items[:n]
			v.NextCursor = cursor(v.Items[n-1].Id)
		}
		return result{body: v}, rows.Err()
	})
}

func (h *Handler) ClosePartnerPeriod(w http.ResponseWriter, r *http.Request, _ api.ClosePartnerPeriodParams) {
	var body partner.ClosePeriod
	if err := readBody(r, &body); err != nil {
		httpjson.Problem(w, 400, "INVALID_REQUEST_BODY")
		return
	}
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		return command(ctx, tx, r, sc, body, func() (result, error) {
			start, err := time.Parse("2006-01", body.Period)
			if err != nil || start.Format("2006-01") != body.Period {
				return result{}, problem{400, "INVALID_PERIOD"}
			}
			end := start.AddDate(0, 1, 0)
			if !end.Before(h.service.now()) && !end.Equal(h.service.now()) {
				return result{}, bad("PERIOD_NOT_ENDED")
			}
			var previous partner.Statement
			var b []byte
			var carry int64
			err = tx.QueryRow(ctx, `SELECT payload FROM settlement_statements WHERE partner_id=$1 ORDER BY period DESC LIMIT 1`, body.PartnerId).Scan(&b)
			if err == nil {
				if err := json.Unmarshal(b, &previous); err != nil {
					return result{}, err
				}
				if body.Period <= previous.Period {
					return result{}, bad("PERIOD_ALREADY_CLOSED")
				}
				if previous.Status != statusPaid && previous.Status != statusCarriedForward {
					return result{}, bad("PREVIOUS_PERIOD_UNSETTLED")
				}
				if previous.Status == statusCarriedForward {
					carry = previous.Total.AmountKopecks
				}
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return result{}, err
			}
			s := partner.Statement{Id: uuid.New(), PartnerId: body.PartnerId, Period: body.Period, Version: 1, Status: statusReview, OpenedAt: h.service.now(), OpeningCarry: signed(carry), Total: signed(carry)}
			if previous.Id != uuid.Nil {
				s.PreviousStatementId = &previous.Id
			}
			var count int
			if err := tx.QueryRow(ctx, `SELECT count(*),COALESCE(sum(amount),0)+$3::bigint FROM settlement_entries WHERE partner_id=$1 AND statement_id IS NULL AND business_date<$2::date`, body.PartnerId, end, carry).Scan(&count, &s.Total.AmountKopecks); err != nil {
				return result{}, err
			}
			if count == 0 && carry == 0 {
				return result{}, problem{422, "NO_SETTLEMENT_ENTRIES"}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO settlement_statements(id,partner_id,period,payload) VALUES($1,$2,$3,$4)`, s.Id, s.PartnerId, s.Period, encode(s)); err != nil {
				return result{}, err
			}
			_, err = tx.Exec(ctx, `UPDATE settlement_entries SET statement_id=$3 WHERE partner_id=$1 AND statement_id IS NULL AND business_date<$2::date`, body.PartnerId, end, s.Id)
			return result{body: s, status: 201, etag: etag(s.Version)}, err
		})
	})
}

func (h *Handler) ApprovePartnerStatement(w http.ResponseWriter, r *http.Request, id common.Id, _ api.ApprovePartnerStatementParams) {
	h.statementCommand(w, r, id, nil, func(ctx context.Context, tx pgx.Tx, s *partner.Statement) error {
		if s.Status != statusReview {
			return bad("STATEMENT_NOT_OPEN")
		}
		s.Status = statusApproved
		if s.Total.AmountKopecks <= 0 {
			s.Status = statusCarriedForward
		}
		s.ApprovedAt = ptr(h.service.now())
		return nil
	})
}

func (h *Handler) statementCommand(w http.ResponseWriter, r *http.Request, id uuid.UUID, body any, fn func(context.Context, pgx.Tx, *partner.Statement) error) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		s, err := statement(ctx, tx, id, sc)
		if err != nil {
			return result{}, err
		}
		return command(ctx, tx, r, sc, body, func() (result, error) {
			if err := match(r, s.Version); err != nil {
				return result{}, err
			}
			if err := fn(ctx, tx, &s); err != nil {
				return result{}, err
			}
			s.Version++
			err := saveStatement(ctx, tx, s)
			return result{body: s, etag: etag(s.Version)}, err
		})
	})
}

func (h *Handler) StartPartnerPayout(w http.ResponseWriter, r *http.Request, id common.Id, _ api.StartPartnerPayoutParams) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		s, err := statement(ctx, tx, id, sc)
		if err != nil {
			return result{}, err
		}
		return command(ctx, tx, r, sc, nil, func() (result, error) {
			if err := match(r, s.Version); err != nil {
				return result{}, err
			}
			if s.Status != statusApproved || s.Total.AmountKopecks <= 0 || s.PayoutId != nil {
				return result{}, bad("STATEMENT_NOT_PAYABLE")
			}
			p := partner.Payout{Id: uuid.New(), AttemptId: uuid.New(), StatementId: s.Id, PartnerId: s.PartnerId, Version: 1, Amount: money(s.Total.AmountKopecks), Status: statusPending, RequestedAt: h.service.now()}
			if _, err := tx.Exec(ctx, `INSERT INTO settlement_payouts(id,statement_id,partner_id,payload) VALUES($1,$2,$3,$4)`, p.Id, p.StatementId, p.PartnerId, encode(p)); err != nil {
				return result{}, err
			}
			if err := h.service.createPayoutDocument(ctx, tx, p, s); err != nil {
				return result{}, err
			}
			s.Status = statusPaying
			s.PayoutId = &p.Id
			s.Version++
			if err := saveStatement(ctx, tx, s); err != nil {
				return result{}, err
			}
			if err := h.enqueuePayout(ctx, tx, p, false); err != nil {
				return result{}, err
			}
			return result{body: p, status: 202, etag: etag(p.Version)}, nil
		})
	})
}

func (h *Handler) enqueuePayout(ctx context.Context, tx pgx.Tx, p partner.Payout, lookup bool) error {
	e := &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: p.Id.String(), AggregateVersion: p.Version, OccurredAt: timestamppb.New(h.service.now()), CorrelationId: p.StatementId.String()}
	if lookup {
		e.Payload = &partnerpb.PartnerEvent_PayoutLookupRequested{PayoutLookupRequested: &partnerpb.PartnerPayoutLookupRequested{PayoutId: p.Id.String(), AttemptId: p.AttemptId.String()}}
	} else {
		e.Payload = &partnerpb.PartnerEvent_PayoutRequested{PayoutRequested: &partnerpb.PartnerPayoutRequested{PayoutId: p.Id.String(), AttemptId: p.AttemptId.String(), StatementId: p.StatementId.String(), PartnerId: p.PartnerId.String(), Amount: &commonpb.Money{AmountKopecks: p.Amount.AmountKopecks, Currency: currencyRUB}}}
	}
	return partnerevents.Enqueue(ctx, tx, "partner.settlements.agent", e)
}

func (h *Handler) RetryPartnerPayout(w http.ResponseWriter, r *http.Request, id common.Id, _ api.RetryPartnerPayoutParams) {
	h.payoutCommand(w, r, id, false)
}

func (h *Handler) ReconcilePartnerPayout(w http.ResponseWriter, r *http.Request, id common.Id, _ api.ReconcilePartnerPayoutParams) {
	h.payoutCommand(w, r, id, true)
}

func (h *Handler) payoutCommand(w http.ResponseWriter, r *http.Request, id uuid.UUID, lookup bool) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		p, err := payout(ctx, tx, id, sc)
		if err != nil {
			return result{}, err
		}
		return command(ctx, tx, r, sc, nil, func() (result, error) {
			if err := match(r, p.Version); err != nil {
				return result{}, err
			}
			if lookup {
				if p.Status != statusPending && p.Status != "UNKNOWN" {
					return result{}, bad("PAYOUT_NOT_UNRESOLVED")
				}
			} else {
				if p.Status != statusFailed {
					return result{}, bad("PAYOUT_NOT_FAILED")
				}
				p.AttemptId = uuid.New()
				p.Status = statusPending
				p.Reason = nil
				p.RequestedAt = h.service.now()
				var s partner.Statement
				s, err = statement(ctx, tx, p.StatementId, sc)
				if err != nil {
					return result{}, err
				}
				s.Status = statusPaying
				s.Version++
				if err := saveStatement(ctx, tx, s); err != nil {
					return result{}, err
				}
			}
			p.Version++
			if err := savePayout(ctx, tx, p); err != nil {
				return result{}, err
			}
			if err := h.enqueuePayout(ctx, tx, p, lookup); err != nil {
				return result{}, err
			}
			return result{body: p, status: 202, etag: etag(p.Version)}, nil
		})
	})
}

func (h *Handler) ListUnsettledPartners(w http.ResponseWriter, r *http.Request, p api.ListUnsettledPartnersParams) {
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		start, err := time.Parse("2006-01", p.Period)
		if err != nil {
			return result{}, problem{400, "INVALID_PERIOD"}
		}
		id, n, err := page(p.Cursor, p.Limit)
		if err != nil {
			return result{}, err
		}
		rows, err := tx.Query(ctx, `SELECT p.id,p.legal_name,COALESCE(sum(e.amount),0),count(e.id) FROM settlement_partners p LEFT JOIN settlement_entries e ON e.partner_id=p.id AND e.statement_id IS NULL AND e.business_date<$1::date WHERE p.id>$2 AND NOT EXISTS(SELECT FROM settlement_statements s WHERE s.partner_id=p.id AND s.period=$3) GROUP BY p.id HAVING count(e.id)>0 ORDER BY p.id LIMIT $4`, start.AddDate(0, 1, 0), id, p.Period, n+1)
		if err != nil {
			return result{}, err
		}
		defer rows.Close()
		v := partner.UnsettledPartnerPage{Items: []partner.UnsettledPartner{}}
		for rows.Next() {
			q := partner.UnsettledPartner{Period: p.Period, Balance: signed(0)}
			if err := rows.Scan(&q.PartnerId, &q.LegalName, &q.Balance.AmountKopecks, &q.EntryCount); err != nil {
				return result{}, err
			}
			v.Items = append(v.Items, q)
		}
		if len(v.Items) > n {
			v.Items = v.Items[:n]
			v.NextCursor = cursor(v.Items[n-1].PartnerId)
		}
		return result{body: v}, rows.Err()
	})
}

func (h *Handler) DisputePartnerStatement(w http.ResponseWriter, r *http.Request, id common.Id, _ api.DisputePartnerStatementParams) {
	var body partner.Dispute
	if err := readBody(r, &body); err != nil || strings.TrimSpace(body.Reason) == "" || len(body.Reason) > 1000 {
		httpjson.Problem(w, 400, "INVALID_REQUEST_BODY")
		return
	}
	h.statementCommand(w, r, id, body, func(ctx context.Context, tx pgx.Tx, s *partner.Statement) error {
		if s.Status != statusReview {
			return bad("STATEMENT_NOT_OPEN")
		}
		var included bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM settlement_entries WHERE id=$1 AND statement_id=$2)`, body.EntryId, s.Id).Scan(&included); err != nil {
			return err
		}
		if !included {
			return missing()
		}
		s.Status = "DISPUTED"
		s.DisputedEntryId = &body.EntryId
		s.DisputeReason = &body.Reason
		return nil
	})
}

func (h *Handler) ResolveStatementDispute(w http.ResponseWriter, r *http.Request, id common.Id, _ api.ResolveStatementDisputeParams) {
	var body partner.ResolveDispute
	if err := readBody(r, &body); err != nil || strings.TrimSpace(body.Reason) == "" || len(body.Reason) > 1000 || body.Adjustment != nil && body.Adjustment.Currency != currencyRUB {
		httpjson.Problem(w, 400, "INVALID_REQUEST_BODY")
		return
	}
	h.statementCommand(w, r, id, body, func(ctx context.Context, tx pgx.Tx, s *partner.Statement) error {
		if s.Status != "DISPUTED" || s.DisputedEntryId == nil {
			return bad("STATEMENT_NOT_DISPUTED")
		}
		if body.Adjustment != nil && body.Adjustment.AmountKopecks != 0 {
			if _, err := h.adjust(ctx, tx, *s.DisputedEntryId, *body.Adjustment, body.Reason, &s.Id); err != nil {
				return err
			}
			s.Total.AmountKopecks += body.Adjustment.AmountKopecks
		}
		s.Status = statusReview
		s.Resolution = &body.Reason
		s.DisputeReason = nil
		s.DisputedEntryId = nil
		return nil
	})
}

func (h *Handler) AdjustSettledEntry(w http.ResponseWriter, r *http.Request, id common.Id, _ api.AdjustSettledEntryParams) {
	var body partner.EntryAdjustment
	if err := readBody(r, &body); err != nil || strings.TrimSpace(body.Reason) == "" || len(body.Reason) > 1000 || body.Delta.Currency != currencyRUB || body.Delta.AmountKopecks == 0 {
		httpjson.Problem(w, 400, "INVALID_REQUEST_BODY")
		return
	}
	h.run(w, r, true, func(ctx context.Context, tx pgx.Tx, sc scope) (result, error) {
		return command(ctx, tx, r, sc, body, func() (result, error) {
			var status string
			if err := tx.QueryRow(ctx, `SELECT s.payload->>'status' FROM settlement_entries e JOIN settlement_statements s ON s.id=e.statement_id WHERE e.id=$1`, id).Scan(&status); err != nil {
				return result{}, err
			}
			if status != statusPaid && status != statusCarriedForward {
				return result{}, bad("ENTRY_NOT_SETTLED")
			}
			v, err := h.adjust(ctx, tx, id, body.Delta, body.Reason, nil)
			return result{body: v, status: 201}, err
		})
	})
}

func (h *Handler) adjust(ctx context.Context, tx pgx.Tx, id uuid.UUID, delta common.SignedMoney, reason string, statementID *uuid.UUID) (partner.WalletEntry, error) {
	var b []byte
	var partnerID uuid.UUID
	var source partner.WalletEntry
	if err := tx.QueryRow(ctx, `SELECT payload,partner_id FROM settlement_entries WHERE id=$1`, id).Scan(&b, &partnerID); err != nil {
		return source, err
	}
	if err := json.Unmarshal(b, &source); err != nil {
		return source, err
	}
	v := partner.WalletEntry{Id: uuid.New(), ApplicationId: source.ApplicationId, CaseId: source.CaseId, Amount: delta, Kind: "ADJUSTMENT", OriginalEntryId: &id, Reason: &reason, RecordedAt: h.service.now(), StatementId: statementID}
	_, err := tx.Exec(ctx, `INSERT INTO settlement_entries(id,partner_id,application_id,case_id,component,amount,business_date,statement_id,payload) VALUES($1,$2,$3,$4,'ADJUSTMENT',$5,$6,$7,$8)`, v.Id, partnerID, v.ApplicationId, v.CaseId, delta.AmountKopecks, h.service.now(), statementID, encode(v))
	return v, err
}
