package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/health"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
)

type server struct {
	health *health.Handler
}

func New(db health.Pinger, consumer health.Readiness, readinessTimeout time.Duration, verifier authmiddleware.Verifier) http.Handler {
	strictHandler := generated.NewStrictHandlerWithOptions(&server{
		health: health.New(db, consumer, readinessTimeout),
	}, nil, generated.StrictHTTPServerOptions{
		ResponseErrorHandlerFunc: domainerror.Write,
	})

	return authmiddleware.RequireAgent(verifier, generated.HandlerWithOptions(strictHandler, generated.ChiServerOptions{
		ErrorHandlerFunc: func(w http.ResponseWriter, _ *http.Request, _ error) {
			httpjson.Problem(w, http.StatusBadRequest, "INVALID_REQUEST_PARAMETER")
		},
	}))
}

func (s *server) AgentHealth(ctx context.Context, request generated.AgentHealthRequestObject) (generated.AgentHealthResponseObject, error) {
	return s.health.Health(ctx, request)
}

func (s *server) AgentReady(ctx context.Context, request generated.AgentReadyRequestObject) (generated.AgentReadyResponseObject, error) {
	return s.health.Ready(ctx, request)
}

func (*server) ListAgentAssignments(context.Context, generated.ListAgentAssignmentsRequestObject) (generated.ListAgentAssignmentsResponseObject, error) {
	return nil, domainerror.ErrNotImplemented
}

func (*server) GetAgentAssignment(context.Context, generated.GetAgentAssignmentRequestObject) (generated.GetAgentAssignmentResponseObject, error) {
	return nil, domainerror.ErrNotImplemented
}

func (*server) AcceptAgentAssignment(context.Context, generated.AcceptAgentAssignmentRequestObject) (generated.AcceptAgentAssignmentResponseObject, error) {
	return nil, domainerror.ErrNotImplemented
}

func (*server) DeclineAgentAssignment(context.Context, generated.DeclineAgentAssignmentRequestObject) (generated.DeclineAgentAssignmentResponseObject, error) {
	return nil, domainerror.ErrNotImplemented
}
