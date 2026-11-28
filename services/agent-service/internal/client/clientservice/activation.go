package clientservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"

	"go.opentelemetry.io/otel/propagation"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	common "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func (c *AccessClient) Activate(ctx context.Context, job model.ActivationJob) (domain.Grant, error) {
	if c.identity == nil {
		return domain.Grant{}, domain.ErrActivationUnavailable
	}
	token, err := c.identity.Token()
	if err != nil || token == "" {
		return domain.Grant{}, domain.ErrActivationUnavailable
	}

	ctx = propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{
		"traceparent": job.Metadata.Traceparent, "tracestate": job.Metadata.Tracestate,
	})

	a := job.Assignment
	payload, err := json.Marshal(api.ActivationCommand{
		AssignmentId: a.ID, AgentId: a.AgentID, AssistanceRequestId: a.RequestID,
		OrgId: a.OrgID, RequestVersion: a.RequestVersion,
		Scope: api.Scope{NeedId: a.Scope.NeedID, ApplicationId: a.Scope.ApplicationID},
	})
	if err != nil {
		return domain.Grant{}, domain.ErrActivationUnavailable
	}

	endpoint := c.baseURL + "/internal/client/assistances/" + a.AssistanceID.String() + "/activate-grant"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return domain.Grant{}, domain.ErrActivationUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", job.Key.String())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	response, err := c.http.Do(req)
	if err != nil {
		return domain.Grant{}, domain.ErrActivationUnavailable
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return domain.Grant{}, activationError(response)
	}
	if !mediaType(response, "application/json") {
		return domain.Grant{}, domain.ErrInvalidGrant
	}

	var result api.Grant
	if err := decodeActivation(response.Body, &result); err != nil {
		return domain.Grant{}, err
	}

	grant := domain.Grant{
		ID: result.GrantId, Version: result.GrantVersion, AssistanceID: result.AssistanceId,
		RequestID: result.AssistanceRequestId, AssignmentID: result.AssignmentId, AgentID: result.AgentId,
		OrgID: result.OrgId, Scope: domain.Scope{NeedID: result.Scope.NeedId, ApplicationID: result.Scope.ApplicationId},
		Status: string(result.Status), ActivatedAt: result.ActivatedAt,
	}

	if err := grant.Validate(a); err != nil {
		return domain.Grant{}, err
	}

	return grant, nil
}

func decodeActivation(body io.Reader, target any) error {
	const maxBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(body, maxBytes+1))
	if err != nil {
		return domain.ErrActivationUnavailable
	}
	if len(data) > maxBytes {
		return domain.ErrInvalidGrant
	}

	var shape any
	if json.Unmarshal(data, &shape) != nil || containsNull(shape) {
		return domain.ErrInvalidGrant
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return domain.ErrInvalidGrant
	}

	return nil
}

func mediaType(response *http.Response, expected string) bool {
	value, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	return err == nil && value == expected
}

var validProblemCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,99}$`)

func activationError(response *http.Response) error {
	if response.StatusCode >= http.StatusInternalServerError || response.StatusCode == http.StatusTooManyRequests ||
		response.StatusCode == http.StatusRequestTimeout {
		return domain.ErrActivationUnavailable
	}
	var problem common.Problem
	if !mediaType(response, "application/problem+json") {
		return domain.ErrActivationUnresolved
	}
	err := decodeActivation(response.Body, &problem)
	if errors.Is(err, domain.ErrActivationUnavailable) {
		return err
	}
	if err != nil || problem.Status != response.StatusCode {
		return domain.ErrActivationUnresolved
	}
	switch {
	case problem.Status == http.StatusConflict && problem.Code == domain.ReasonRequestClosed:
		return &model.ActivationRefusal{Code: problem.Code, Reason: domain.ReasonRequestClosed}
	case problem.Status == http.StatusConflict && problem.Code == domain.ReasonScopeChanged:
		return &model.ActivationRefusal{Code: problem.Code, Reason: domain.ReasonScopeChanged}
	case problem.Status == http.StatusGone && problem.Code == "RESULT_DELETED":
		return &model.ActivationRefusal{Code: problem.Code, Reason: "DRAFT_DELETED"}
	default:
		if validProblemCode.MatchString(problem.Code) {
			return &model.ActivationRefusal{Code: problem.Code}
		}
		return domain.ErrActivationUnresolved
	}
}

func containsNull(value any) bool {
	if value == nil {
		return true
	}
	switch v := value.(type) {
	case map[string]any:
		for _, field := range v {
			if containsNull(field) {
				return true
			}
		}
	case []any:
		for _, field := range v {
			if containsNull(field) {
				return true
			}
		}
	}
	return false
}
