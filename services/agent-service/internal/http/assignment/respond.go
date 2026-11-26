package assignment

import (
	"context"
	"regexp"
	"strconv"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

var versionPattern = regexp.MustCompile(`^"[0-9]+"$`)

func (h *Handler) respond(ctx context.Context, id, key uuid.UUID, ifMatch, action string) (domain.Assignment, error) {
	agentID, ok := authmiddleware.AgentID(ctx)
	if !ok || h.responder == nil {
		return domain.Assignment{}, domain.ErrAssignmentCommandUnavailable
	}

	if !versionPattern.MatchString(ifMatch) || id == uuid.Nil || key == uuid.Nil {
		return domain.Assignment{}, domain.ErrInvalidAssignmentCommand
	}

	version, err := strconv.ParseInt(ifMatch[1:len(ifMatch)-1], 10, 64)
	if err != nil || version < 1 {
		return domain.Assignment{}, domain.ErrInvalidAssignmentCommand
	}

	headers := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, headers)
	return h.responder.Execute(ctx, model.AssignmentCommand{
		AgentID: agentID, AssignmentID: id, Key: key, Version: version, Action: action,
		Metadata: model.EventMetadata{
			CorrelationID: id.String(), Traceparent: headers.Get("traceparent"), Tracestate: headers.Get("tracestate"),
		},
	})
}

func (h *Handler) Accept(ctx context.Context, request generated.AcceptAgentAssignmentRequestObject) (generated.AcceptAgentAssignmentResponseObject, error) {
	item, err := h.respond(ctx, request.AssignmentId, request.Params.IdempotencyKey, request.Params.IfMatch, domain.ActionAccept)
	if err != nil {
		return nil, err
	}

	etag := `"` + strconv.FormatInt(item.Version, 10) + `"`

	return generated.AcceptAgentAssignment202JSONResponse{
		Body:    convert(item),
		Headers: generated.AcceptAgentAssignment202ResponseHeaders{CacheControl: noStore(), ETag: &etag},
	}, nil
}

func (h *Handler) Decline(ctx context.Context, request generated.DeclineAgentAssignmentRequestObject) (generated.DeclineAgentAssignmentResponseObject, error) {
	item, err := h.respond(ctx, request.AssignmentId, request.Params.IdempotencyKey, request.Params.IfMatch, domain.ActionDecline)
	if err != nil {
		return nil, err
	}

	etag := `"` + strconv.FormatInt(item.Version, 10) + `"`

	return generated.DeclineAgentAssignment200JSONResponse{
		Body:    convert(item),
		Headers: generated.DeclineAgentAssignment200ResponseHeaders{CacheControl: noStore(), ETag: &etag},
	}, nil
}
