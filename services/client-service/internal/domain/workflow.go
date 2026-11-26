package domain

import "fmt"

type WorkflowError struct {
	Code, Detail string
	Kind         string
}

func (e *WorkflowError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Detail) }
func WorkflowInvalid(code, detail string) error {
	return &WorkflowError{Code: code, Detail: detail, Kind: "invalid"}
}

func WorkflowStale(code, detail string) error {
	return &WorkflowError{Code: code, Detail: detail, Kind: "conflict"}
}
