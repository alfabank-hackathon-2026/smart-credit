package workflow

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/assignment"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
)

type Client interface {
	ForwardWorkspace(context.Context, domain.Assignment, string, string, http.Header, io.Reader) (*http.Response, error)
}
type Handler struct {
	db     *pgxpool.Pool
	reader assignment.Reader
	client Client
}

func New(reader assignment.Reader, client Client) *Handler {
	return &Handler{reader: reader, client: client}
}

func (h *Handler) WithDB(db *pgxpool.Pool) *Handler { h.db = db; return h }

func (h *Handler) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) < 4 || parts[0] != "agent" || parts[1] != "assignments" || parts[3] != "workspace" {
			next.ServeHTTP(w, r)
			return
		}
		suffix := ""
		if len(parts) > 4 {
			suffix = "/" + strings.Join(parts[4:], "/")
		}
		if !allowedWorkspaceRoute(r.Method, suffix, parts) {
			httpjson.Problem(w, 404, "NOT_FOUND")
			return
		}
		id, err := uuid.Parse(parts[2])
		agent, ok := auth.AgentID(r.Context())
		if err != nil || id == uuid.Nil || !ok {
			httpjson.Problem(w, 400, "INVALID_ASSIGNMENT_ID")
			return
		}
		// Fence the actual assignment and agency membership across the remote
		// transaction. The service writes the agency header from its own DB.
		if h.db != nil {
			tx, err := h.db.Begin(r.Context())
			if err != nil {
				httpjson.Problem(w, 503, "SERVICE_UNAVAILABLE")
				return
			}
			defer func() { _ = tx.Rollback(r.Context()) }()
			var partner uuid.UUID
			err = tx.QueryRow(r.Context(), `SELECT m.partner_id FROM agents a JOIN active_partner_members m ON m.agent_id=a.id
              JOIN assignments x ON x.agent_id=a.id WHERE a.id=$1 AND a.is_active AND x.id=$2 AND x.status='ACTIVE' FOR SHARE OF a,m,x`, agent, id).Scan(&partner)
			if err != nil {
				httpjson.Problem(w, 404, "ASSIGNMENT_NOT_FOUND")
				return
			}
			r.Header.Set("X-Partner-ID", partner.String())
		}
		current, err := h.reader.Get(r.Context(), agent, id)
		if err != nil && !errors.Is(err, domain.ErrAssignmentNotFound) {
			httpjson.Problem(w, 503, "SERVICE_UNAVAILABLE")
			return
		}
		if err != nil || current.Status != domain.StatusActive {
			httpjson.Problem(w, 404, "ASSIGNMENT_NOT_FOUND")
			return
		}
		if h.client == nil {
			httpjson.Problem(w, 503, "SERVICE_UNAVAILABLE")
			return
		}
		body := http.MaxBytesReader(w, r.Body, 5*1024*1024+64*1024)
		if r.Method == http.MethodGet && r.URL.Query().Get("download") == "true" {
			suffix += "?download=true"
		}
		response, err := h.client.ForwardWorkspace(r.Context(), current, r.Method, suffix, r.Header, body)
		if err != nil {
			httpjson.Problem(w, 503, "SERVICE_UNAVAILABLE")
			return
		}
		defer response.Body.Close()
		for _, name := range []string{"Content-Type", "ETag", "Content-Disposition", "X-Content-Type-Options"} {
			if value := response.Header.Get(name); value != "" {
				w.Header().Set(name, value)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		raw, err := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024+1))
		if err != nil || len(raw) > 8*1024*1024 {
			httpjson.Problem(w, 503, "SERVICE_UNAVAILABLE")
			return
		}
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(raw)
	})
}

func allowedWorkspaceRoute(method, suffix string, parts []string) bool {
	switch method {
	case http.MethodGet:
		return suffix == "" || suffix == "/collection" || suffix == "/application" || len(parts) == 6 && parts[4] == "documents"
	case http.MethodPost:
		if len(parts) == 7 && parts[4] == "collection" && parts[6] == "answer" {
			return true
		}
		switch suffix {
		case "/application", "/recommendations", "/packages", "/documents", "/document-requests", "/document-review", "/recommendation-review", "/package-review":
			return true
		}
	}
	return false
}
