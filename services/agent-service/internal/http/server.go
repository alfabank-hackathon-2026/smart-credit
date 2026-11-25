package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/assignment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/health"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
)

type server struct {
	health      *health.Handler
	assignments *assignment.Handler
}

func New(
	db health.Pinger,
	consumer health.Readiness,
	readinessTimeout time.Duration,
	verifier authmiddleware.Verifier,
	reader assignment.Reader,
) http.Handler {
	strictHandler := generated.NewStrictHandlerWithOptions(&server{
		health:      health.New(db, consumer, readinessTimeout),
		assignments: assignment.New(reader),
	}, nil, generated.StrictHTTPServerOptions{
		ResponseErrorHandlerFunc: domainerror.Write,
	})

	handler := generated.HandlerWithOptions(strictHandler, generated.ChiServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, _ error) {
			httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")
		},
	})

	return authmiddleware.RequireAgent(verifier, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/assignments" || strings.HasPrefix(r.URL.Path, "/agent/assignments/") {
			w.Header().Set("Cache-Control", "no-store")
		}

		if r.Method == http.MethodGet && r.URL.Path == "/agent/assignments" {
			for name, values := range r.URL.Query() {
				if (name != "cursor" && name != "limit" && name != "status") || len(values) != 1 {
					httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")

					return
				}
			}
		}

		handler.ServeHTTP(w, r)
	}))
}

func (s *server) AgentHealth(ctx context.Context, request generated.AgentHealthRequestObject) (generated.AgentHealthResponseObject, error) {
	return s.health.Health(ctx, request)
}

func (s *server) AgentReady(ctx context.Context, request generated.AgentReadyRequestObject) (generated.AgentReadyResponseObject, error) {
	return s.health.Ready(ctx, request)
}

func (s *server) ListAgentAssignments(ctx context.Context, request generated.ListAgentAssignmentsRequestObject) (generated.ListAgentAssignmentsResponseObject, error) {
	return s.assignments.List(ctx, request)
}

func (s *server) GetAgentAssignment(ctx context.Context, request generated.GetAgentAssignmentRequestObject) (generated.GetAgentAssignmentResponseObject, error) {
	return s.assignments.Get(ctx, request)
}

func (*server) AcceptAgentAssignment(context.Context, generated.AcceptAgentAssignmentRequestObject) (generated.AcceptAgentAssignmentResponseObject, error) {
	return nil, domainerror.ErrNotImplemented
}

func (*server) DeclineAgentAssignment(context.Context, generated.DeclineAgentAssignmentRequestObject) (generated.DeclineAgentAssignmentResponseObject, error) {
	return nil, domainerror.ErrNotImplemented
}
