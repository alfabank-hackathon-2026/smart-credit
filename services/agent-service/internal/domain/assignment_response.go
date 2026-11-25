package domain

import (
	"errors"
	"time"
)

const (
	ActionAccept            = "accept"
	ActionDecline           = "decline"
	StatusOffered           = "OFFERED"
	StatusPendingActivation = "PENDING_ACTIVATION"
	StatusDeclined          = "DECLINED"
	ReasonAgentDeclined     = "AGENT_DECLINED"
)

var (
	ErrAssignmentCommandUnavailable = errors.New("assignment command unavailable")
	ErrInvalidAssignmentCommand     = errors.New("invalid assignment command")
	ErrAssignmentVersionConflict    = errors.New("assignment version conflict")
	ErrAssignmentStateConflict      = errors.New("assignment state conflict")
	ErrOfferExpired                 = errors.New("assignment offer expired")
	ErrRequestClosed                = errors.New("assistance request closed")
	ErrScopeChanged                 = errors.New("assistance scope changed")
	ErrIdempotencyConflict          = errors.New("idempotency key conflict")
)

func (a Assignment) Respond(request Assistance, version int64, action string, now time.Time) (Assignment, error) {
	if action != ActionAccept && action != ActionDecline || now.IsZero() || version < 1 {
		return Assignment{}, ErrInvalidAssignmentCommand
	}

	if request.Lifecycle != StatusOpen {
		return Assignment{}, ErrRequestClosed
	}

	if a.AssistanceID != request.ID || a.RequestID != request.RequestID ||
		a.OrgID != request.OrgID || a.RequestVersion != request.RequestVersion ||
		a.Scope.NeedID != request.Scope.NeedID || !sameApplication(a.Scope, request.Scope) {
		return Assignment{}, ErrScopeChanged
	}

	if a.Version != version {
		return Assignment{}, ErrAssignmentVersionConflict
	}

	if a.Status != StatusOffered {
		return Assignment{}, ErrAssignmentStateConflict
	}

	if !now.Before(a.ExpiresAt) {
		return Assignment{}, ErrOfferExpired
	}

	a.Version++
	a.Status = StatusPendingActivation
	if action == ActionDecline {
		a.Status = StatusDeclined
		a.Reason = ReasonAgentDeclined
	}

	return a, nil
}
