package assignment

import (
	"context"
	"strconv"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/read"
)

type Handler struct {
	reader    Reader
	responder Responder
}

func New(reader Reader, responder Responder) *Handler {
	return &Handler{reader: reader, responder: responder}
}

func (h *Handler) List(ctx context.Context, request generated.ListAgentAssignmentsRequestObject) (generated.ListAgentAssignmentsResponseObject, error) {
	agentID, ok := authmiddleware.AgentID(ctx)
	if !ok || h.reader == nil {
		return nil, domain.ErrAssignmentAccessUnavailable
	}

	input := read.Input{AgentID: agentID, Cursor: request.Params.Cursor, Limit: request.Params.Limit}
	if request.Params.SkipRevoked != nil {
		input.SkipRevoked = *request.Params.SkipRevoked
	}
	if request.Params.Status != nil {
		if *request.Params.Status == "" {
			return nil, domain.ErrInvalidAssignmentQuery
		}

		input.Status = string(*request.Params.Status)
	}

	page, err := h.reader.List(ctx, input)
	if err != nil {
		return nil, err
	}

	response := generated.ListAgentAssignments200JSONResponse{}
	response.Headers.CacheControl = noStore()
	response.Body.Items = make([]api.Assignment, 0, len(page.Items))
	response.Body.NextCursor = page.NextCursor
	for _, item := range page.Items {
		response.Body.Items = append(response.Body.Items, convert(item))
	}

	return response, nil
}

func (h *Handler) Get(ctx context.Context, request generated.GetAgentAssignmentRequestObject) (generated.GetAgentAssignmentResponseObject, error) {
	agentID, ok := authmiddleware.AgentID(ctx)
	if !ok || h.reader == nil {
		return nil, domain.ErrAssignmentAccessUnavailable
	}

	item, err := h.reader.Get(ctx, agentID, request.AssignmentId)
	if err != nil {
		return nil, err
	}

	etag := `"` + strconv.FormatInt(item.Version, 10) + `"`

	return generated.GetAgentAssignment200JSONResponse{
		Body:    convert(item),
		Headers: generated.GetAgentAssignment200ResponseHeaders{CacheControl: noStore(), ETag: &etag},
	}, nil
}

func noStore() *string {
	value := "no-store"

	return &value
}

func convert(item domain.Assignment) api.Assignment {
	result := api.Assignment{
		AssignmentId: item.ID, AssignmentVersion: item.Version,
		AssistanceId: item.AssistanceID, AssistanceRequestId: item.RequestID,
		RequestVersion: item.RequestVersion, OrgId: item.OrgID, AgentId: item.AgentID,
		Scope:  api.Scope{NeedId: item.Scope.NeedID, ApplicationId: item.Scope.ApplicationID},
		Status: api.AssignmentStatus(item.Status), OfferedAt: item.OfferedAt, ExpiresAt: item.ExpiresAt,
	}
	if len(item.History) > 0 {
		history := make([]api.AssistanceHistoryItem, 0, len(item.History))
		for _, m := range item.History {
			history = append(history, api.AssistanceHistoryItem{Stage: api.AssistanceHistoryItemStage(m.Stage), ApplicationId: m.ApplicationID, ResourceId: m.ResourceID, OccurredAt: m.OccurredAt})
		}
		result.History = &history
	}
	if item.Reason != "" {
		reason := api.AssignmentReason(item.Reason)
		result.Reason = &reason
	}

	if item.Status == "ACTIVE" {
		result.GrantId = item.GrantID
		result.GrantVersion = item.GrantVersion
	}

	return result
}
