package domain

import "errors"

var (
	ErrAssignmentNotFound          = errors.New("assignment not found")
	ErrAssignmentAccessUnavailable = errors.New("assignment access check unavailable")
	ErrInvalidAssignmentQuery      = errors.New("invalid assignment query")
)
