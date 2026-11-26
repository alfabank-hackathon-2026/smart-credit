package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/propagation"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/assignment"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/health"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
	workflowhandler "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/workflow"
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
	responder assignment.Responder,
	workflowHandlers ...*workflowhandler.Handler,
) http.Handler {
	strictHandler := generated.NewStrictHandlerWithOptions(&server{
		health:      health.New(db, consumer, readinessTimeout),
		assignments: assignment.New(reader, responder),
	}, nil, generated.StrictHTTPServerOptions{
		ResponseErrorHandlerFunc: domainerror.Write,
	})

	handler := generated.HandlerWithOptions(strictHandler, generated.ChiServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, _ error) {
			httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")
		},
	})

	routed := handler
	if len(workflowHandlers) > 0 && workflowHandlers[0] != nil {
		routed = workflowHandlers[0].Wrap(handler)
	}
	authenticated := authmiddleware.RequireAgent(verifier, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/agent/assignments" {
			for name, values := range r.URL.Query() {
				if (name != "cursor" && name != "limit" && name != "status" && name != "skip_revoked") || len(values) != 1 {
					httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")

					return
				}
			}
		}

		ctx := propagation.TraceContext{}.Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		routed.ServeHTTP(w, r.WithContext(ctx))
	}))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/assignments" || strings.HasPrefix(r.URL.Path, "/agent/assignments/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		authenticated.ServeHTTP(w, r)
	})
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

func (s *server) AcceptAgentAssignment(ctx context.Context, request generated.AcceptAgentAssignmentRequestObject) (generated.AcceptAgentAssignmentResponseObject, error) {
	return s.assignments.Accept(ctx, request)
}

func (s *server) DeclineAgentAssignment(ctx context.Context, request generated.DeclineAgentAssignmentRequestObject) (generated.DeclineAgentAssignmentResponseObject, error) {
	return s.assignments.Decline(ctx, request)
}
