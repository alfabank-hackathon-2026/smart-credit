package domain

import "errors"

var (
	ErrInvalidNeed              = errors.New("потребность заполнена некорректно")
	ErrInvalidAssistanceRequest = errors.New("укажите версию согласия и одну пару полей: ID и версию потребности либо ID и версию черновика")
	ErrAssistanceNotFound       = errors.New("NOT_FOUND")
	ErrAssistanceVersion        = errors.New("VERSION_CONFLICT")
	ErrAssistanceOpen           = errors.New("ASSISTANCE_ALREADY_OPEN")
	ErrAssistanceClosed         = errors.New("REQUEST_CLOSED")
	ErrAssistanceDraft          = errors.New("APPLICATION_STATE_CONFLICT")
	ErrAssistanceDraftDeleted   = errors.New("RESULT_DELETED")
	ErrInvalidAccessCheck       = errors.New("invalid assistance access check")
	ErrIdentityUnavailable      = errors.New("identity verification unavailable")
)
