// Package origination links a sealed partner dossier to an existing borrower.
package origination

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	gen "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/origination"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	producthttp "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/product"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

type Service struct {
	workflowVerifier interface{ Verify(string) error }
	reviewVerifier   *partneridentity.Verifier
	reviewSigner     *partneridentity.Signer
	reviewRoutes     http.Handler
	analysisMode     string
	db               *pgxpool.Pool
	store            storage.Store
	users            middleware.Verifier
	signer           *partneridentity.Signer
	agency           *partneridentity.Verifier
	agentURL         string
	client           *http.Client
	routes           http.Handler
}

func New(db *pgxpool.Pool, store storage.Store, users middleware.Verifier, signer *partneridentity.Signer, agency *partneridentity.Verifier, agentURL string) *Service {
	s := &Service{db: db, store: store, users: users, signer: signer, agency: agency, agentURL: strings.TrimRight(agentURL, "/"), client: &http.Client{Timeout: 10 * time.Second, Transport: telemetry.HTTPTransport("partner.invitation"), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	s.routes = documentdelivery.Preference(gen.Handler(s))
	return s
}

func (s *Service) WithWorkflowVerifier(v interface{ Verify(string) error }) *Service {
	s.workflowVerifier = v
	return s
}

func (s *Service) WithDocumentAnalysis(mode string) *Service {
	s.analysisMode = mode
	return s
}

type problem struct {
	status int
	code   string
}

func (p problem) Error() string { return p.code }

var (
	missing     = problem{404, "NOT_FOUND"}
	forbidden   = problem{403, "REPRESENTATIVE_REQUIRED"}
	conflict    = problem{409, "VERSION_CONFLICT"}
	invalid     = problem{400, "INVALID_REQUEST"}
	invalidItem = problem{422, "INVALID_REQUIREMENT"}
	unavailable = problem{http.StatusServiceUnavailable, "PARTNER_UNAVAILABLE"}
)

func fail(w http.ResponseWriter, r *http.Request, err error) {
	p := unavailable
	if errors.Is(err, pgx.ErrNoRows) {
		p = missing
	} else {
		var x problem
		if errors.As(err, &x) {
			p = x
		}
	}
	domainerror.Write(w, domainerror.Problem(r.Context(), p.status, p.code, http.StatusText(p.status)))
}

func result(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func readJSON(r *http.Request, v any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, (256<<10)+1))
	if err != nil || len(data) > 256<<10 {
		return invalid
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.Decode(new(any)) != io.EOF {
		return invalid
	}
	return nil
}

type actorKey struct{}

func actor(r *http.Request) model.Principal {
	p, _ := r.Context().Value(actorKey{}).(model.Principal)
	return p
}

func (s *Service) IsRoute(path string) bool {
	return path == sessionHandoffResolve || strings.HasPrefix(path, "/internal/client/assistances/") && strings.Contains(path, "/workspace/collection") || strings.HasPrefix(path, representationBase) || path == representationResolve || strings.HasPrefix(path, "/internal/client/assistances/") && strings.HasSuffix(path, "/workspace/application") || strings.HasPrefix(path, "/internal/client/partner-cases/") && strings.HasSuffix(path, "/application") || strings.HasSuffix(path, "/application") && strings.HasPrefix(path, "/agent/partner-cases/") || strings.HasPrefix(path, "/client/partner-invitations/") || strings.HasPrefix(path, "/agent/partner-cases/") ||
		path == "/agent/partner-products" || strings.HasPrefix(path, "/internal/client/partner-cases/") ||
		(strings.HasPrefix(path, "/client/applications/") && strings.Contains(path, "/partner-collection"))
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == sessionHandoffResolve {
		s.resolveSessionHandoffHTTP(w, r)
		return
	}
	if reviewPath(r.URL.Path) {
		if s.reviewVerifier == nil || s.reviewRoutes == nil {
			fail(w, r, reviewUnavailable)
			return
		}
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || !s.reviewVerifier.Verify(fields[1]) {
			fail(w, r, problem{401, reviewUnauthorized})
			return
		}
		s.reviewRoutes.ServeHTTP(w, r)
		return
	}
	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		fail(w, r, problem{401, reviewUnauthorized})
		return
	}
	path := r.URL.Path
	if strings.HasPrefix(path, "/internal/") {
		s.serveInternal(w, r, fields[1])
		return
	}
	p, err := s.users.Verify(r.Context(), fields[1])
	if err != nil || p.UserID == uuid.Nil {
		fail(w, r, problem{401, reviewUnauthorized})
		return
	}
	if strings.HasPrefix(path, "/agent/") {
		if p.Role != roleAgent {
			fail(w, r, problem{403, "FORBIDDEN"})
			return
		}
		if path == "/agent/partner-products" {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			c, err := product.New(s.db).List(r.Context(), nil)
			if err != nil {
				fail(w, r, err)
				return
			}
			out := api.PartnerCatalog{CatalogVersion: c.Version, Items: []common.Product{}}
			for _, v := range c.Items {
				out.Items = append(out.Items, producthttp.ToAPI(v))
			}
			result(w, out)
			return
		}
	} else if strings.HasPrefix(path, representationBase) {
		if p.Role != "ANALYST" && p.Role != "ADMIN" {
			fail(w, r, forbidden)
			return
		}
	} else if p.Role != roleClient || p.OrgID == uuid.Nil {
		fail(w, r, forbidden)
		return
	} else if _, err = s.borrower(r.Context(), p); err != nil {
		fail(w, r, err)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), actorKey{}, p))
	if strings.HasPrefix(path, representationBase) {
		s.representationHTTP(w, r)
		return
	}
	if strings.HasSuffix(path, "/application") && strings.HasPrefix(path, "/agent/partner-cases/") {
		s.agentApplicationHTTP(w, r)
		return
	}
	s.routes.ServeHTTP(w, r)
}

func (s *Service) borrower(ctx context.Context, p model.Principal) (api.VerifiedBorrower, error) {
	b := api.VerifiedBorrower{OrgId: p.OrgID, UserId: p.UserID}
	err := s.db.QueryRow(ctx, `SELECT m.verified_inn FROM borrower_mandates m JOIN companies c ON c.org_id=m.org_id AND c.inn=m.verified_inn WHERE m.org_id=$1 AND m.user_id=$2 AND m.revoked_at IS NULL`, p.OrgID, p.UserID).Scan(&b.VerifiedInn)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, forbidden
	}
	return b, err
}

// Linked applications retain the director check when opened through the regular
// application, assistance or servicing screens.
func (s *Service) WrapBorrowerCommands(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) >= 2 && parts[0] == "client" && (len(parts) >= 3 || r.Method == http.MethodGet) {
			var query string
			switch parts[1] {
			case "applications":
				query = "SELECT EXISTS (SELECT 1 FROM partner_applications WHERE org_id=$1 AND ($2::uuid IS NULL OR application_id=$2))"
			case "loans":
				query = "SELECT EXISTS (SELECT 1 FROM client_loans l JOIN partner_applications p USING(application_id) WHERE l.org_id=$1 AND ($2::uuid IS NULL OR l.id=$2))"
			case "assistances":
				query = "SELECT EXISTS (SELECT 1 FROM partner_applications WHERE org_id=$1 AND ($2::uuid IS NULL OR assistance_id=$2))"
			}
			if query != "" {
				var id *uuid.UUID
				if len(parts) >= 3 {
					value, err := uuid.Parse(parts[2])
					if err != nil {
						next.ServeHTTP(w, r)
						return
					}
					id = &value
				}
				p, ok := middleware.Client(r.Context())
				if !ok {
					fail(w, r, forbidden)
					return
				}
				var linked bool
				if err := s.db.QueryRow(r.Context(), query, p.OrgID, id).Scan(&linked); err != nil {
					fail(w, r, err)
					return
				}
				if linked {
					if _, err := s.borrower(r.Context(), p); err != nil {
						fail(w, r, err)
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Service) agentMembership(r *http.Request, p model.Principal) (uuid.UUID, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, s.agentURL+"/agent/partner", nil) // #nosec G704 -- Destination origin comes only from trusted service configuration; request data cannot change its host.
	if err != nil {
		return uuid.Nil, err
	}
	req.Header.Set("Authorization", r.Header.Get("Authorization"))
	res, err := s.client.Do(req) // #nosec G704 -- Destination origin comes only from trusted service configuration; request data cannot change its host.
	if err != nil {
		return uuid.Nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404 {
		return uuid.Nil, missing
	}
	if res.StatusCode != 200 {
		return uuid.Nil, unavailable
	}
	var account api.PartnerAccount
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&account); err != nil {
		return uuid.Nil, err
	}
	if account.PartnerId == uuid.Nil || account.Membership.AgentId != p.UserID || !account.Membership.Active {
		return uuid.Nil, missing
	}
	return account.PartnerId, nil
}

func checkedID(raw string) (uuid.UUID, error) {
	v, err := uuid.Parse(raw)
	if err != nil || v == uuid.Nil {
		return uuid.Nil, fmt.Errorf("invalid event identifier")
	}
	return v, nil
}

const reviewUnauthorized = "UNAUTHORIZED"

func (s *Service) serveInternal(w http.ResponseWriter, r *http.Request, token string) {
	path := r.URL.Path

	valid := s.agency != nil && s.agency.Verify(token)
	if strings.HasPrefix(path, "/internal/client/assistances/") {
		valid = s.workflowVerifier != nil && s.workflowVerifier.Verify(token) == nil
	}
	if !valid {
		fail(w, r, problem{403, "SERVICE_REQUIRED"})
		return
	}
	switch {
	case path == representationResolve:
		s.representationHTTP(w, r)
	case strings.Contains(path, "/workspace/collection"):
		s.internalCollection(w, r)
	case strings.HasSuffix(path, "/application"):
		s.agentApplicationHTTP(w, r)
	default:
		s.routes.ServeHTTP(w, r)
	}
}
