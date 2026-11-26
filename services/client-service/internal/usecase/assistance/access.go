package assistance

import (
	"context"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
)

type GrantStore interface {
	Activate(context.Context, uuid.UUID, uuid.UUID, api.ActivationCommand) (api.Grant, error)
	ActiveGrant(context.Context, uuid.UUID, uuid.UUID, api.AccessCheck) (api.AccessDecision, error)
}

type AccessChecker struct{ store GrantStore }

func NewAccessChecker(store GrantStore) *AccessChecker { return &AccessChecker{store: store} }

func (u *AccessChecker) Activate(ctx context.Context, id, key uuid.UUID, input api.ActivationCommand) (api.Grant, error) {
	if input.AgentId == uuid.Nil || input.AssignmentId == uuid.Nil || input.AssistanceRequestId == uuid.Nil || input.OrgId == uuid.Nil || input.RequestVersion < 1 || input.Scope.NeedId == uuid.Nil || (input.Scope.ApplicationId != nil && *input.Scope.ApplicationId == uuid.Nil) {
		return api.Grant{}, domain.ErrInvalidAccessCheck
	}
	return u.store.Activate(ctx, id, key, input)
}

func (u *AccessChecker) Check(ctx context.Context, assistanceID, agentID uuid.UUID, input api.AccessCheck) (api.AccessDecision, error) {
	if assistanceID == uuid.Nil || agentID == uuid.Nil || input.AssignmentId == uuid.Nil || input.GrantId == uuid.Nil ||
		input.Scope.NeedId == uuid.Nil || (input.Scope.ApplicationId != nil && *input.Scope.ApplicationId == uuid.Nil) {
		return api.AccessDecision{}, domain.ErrInvalidAccessCheck
	}
	return u.store.ActiveGrant(ctx, assistanceID, agentID, input)
}
