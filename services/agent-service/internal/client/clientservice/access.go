package clientservice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/agentidentity"
)

type AccessClient struct {
	baseURL  string
	http     *http.Client
	identity ServiceIdentity
}

func New(baseURL string, timeout time.Duration, identity ServiceIdentity) *AccessClient {
	return &AccessClient{
		baseURL:  strings.TrimRight(baseURL, "/"),
		identity: identity,
		http: &http.Client{
			Timeout:       timeout,
			Transport:     telemetry.HTTPTransport("client.assistance.access"),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (c *AccessClient) CheckAccess(ctx context.Context, assignment domain.Assignment) (int64, error) {
	agentToken, ok := agentidentity.Token(ctx, assignment.AgentID)
	if !ok || c.identity == nil || assignment.GrantID == nil {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	serviceToken, err := c.identity.Token()
	if err != nil || serviceToken == "" {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	payload, err := json.Marshal(api.AccessCheck{
		AssignmentId: assignment.ID, GrantId: *assignment.GrantID,
		Scope: api.Scope{NeedId: assignment.Scope.NeedID, ApplicationId: assignment.Scope.ApplicationID},
	})
	if err != nil {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	endpoint := c.baseURL + "/internal/client/assistances/" + assignment.AssistanceID.String() + "/check-access"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	request.Header.Set("Authorization", "Bearer "+serviceToken)
	request.Header.Set("X-Agent-Authorization", "Bearer "+agentToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	response, err := c.http.Do(request)
	if err != nil {
		return 0, domain.ErrAssignmentAccessUnavailable
	}
	defer func() { _ = response.Body.Close() }()

	switch response.StatusCode {
	case http.StatusNotFound:
		return 0, domain.ErrAssignmentNotFound
	case http.StatusOK:
		return readDecision(response.Body, assignment)
	default:
		return 0, domain.ErrAssignmentAccessUnavailable
	}
}

func readDecision(body io.Reader, assignment domain.Assignment) (int64, error) {
	const maxDecisionBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(body, maxDecisionBytes+1))
	if err != nil || len(data) > maxDecisionBytes {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	var decision api.AccessDecision
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&decision) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	grant := decision.Grant
	if assignment.GrantID == nil || assignment.GrantVersion == nil ||
		grant.Status != api.GrantStatusACTIVE || grant.GrantId != *assignment.GrantID ||
		grant.GrantVersion < *assignment.GrantVersion || grant.GrantVersion < 1 ||
		grant.AssignmentId != assignment.ID || grant.AgentId != assignment.AgentID ||
		grant.AssistanceId != assignment.AssistanceID || grant.AssistanceRequestId != assignment.RequestID ||
		grant.OrgId != assignment.OrgID || grant.Scope.NeedId != assignment.Scope.NeedID ||
		!sameApplication(grant.Scope, assignment.Scope) ||
		decision.CheckedAt.IsZero() || grant.ActivatedAt.IsZero() || decision.CheckedAt.Before(grant.ActivatedAt) {
		return 0, domain.ErrAssignmentAccessUnavailable
	}

	return grant.GrantVersion, nil
}

func sameApplication(actual api.Scope, expected domain.Scope) bool {
	if actual.ApplicationId == nil || expected.ApplicationID == nil {
		return actual.ApplicationId == nil && expected.ApplicationID == nil
	}

	return *actual.ApplicationId == *expected.ApplicationID
}
