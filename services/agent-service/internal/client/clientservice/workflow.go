package clientservice

import (
	"context"
	"io"
	"net/http"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/agentidentity"
)

func (c *AccessClient) ForwardWorkspace(ctx context.Context, a domain.Assignment, method, suffix string, headers http.Header, body io.Reader) (*http.Response, error) {
	token, ok := agentidentity.Token(ctx, a.AgentID)
	if !ok || c.identity == nil || a.GrantID == nil {
		return nil, domain.ErrAssignmentAccessUnavailable
	}
	service, err := c.identity.Token()
	if err != nil {
		return nil, domain.ErrAssignmentAccessUnavailable
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+"/internal/client/assistances/"+a.AssistanceID.String()+"/workspace"+suffix, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+service)
	request.Header.Set("X-Agent-Authorization", "Bearer "+token)
	request.Header.Set("X-Assignment-ID", a.ID.String())
	request.Header.Set("X-Grant-ID", a.GrantID.String())
	for _, name := range []string{"X-Partner-ID", "Content-Type", "Idempotency-Key", "If-Match", "traceparent", "tracestate"} {
		if value := headers.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
	return c.http.Do(request)
}
