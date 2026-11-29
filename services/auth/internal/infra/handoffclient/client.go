// Package handoffclient resolves opaque link credentials at the trusted client service.
package handoffclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

type Client struct {
	endpoint string
	http     *http.Client
}

func New(origin string) *Client {
	return &Client{endpoint: strings.TrimRight(origin, "/") + "/internal/client/session-handoffs/resolve", http: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Client) Resolve(ctx context.Context, token string) (model.HandoffIdentity, error) {
	body, _ := json.Marshal(struct {
		Token string `json:"token"`
	}{token})
	// #nosec G704 -- The origin is trusted service configuration; the credential is only in the JSON body.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return model.HandoffIdentity{}, domain.ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req) // #nosec G704 -- Only the fixed client-service origin is used; redirects are disabled.
	if err != nil {
		return model.HandoffIdentity{}, domain.ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return model.HandoffIdentity{}, domain.ErrUnauthorized
	case http.StatusOK:
	default:
		return model.HandoffIdentity{}, domain.ErrUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (8<<10)+1))
	var identity model.HandoffIdentity
	if err != nil || len(data) > 8<<10 || json.Unmarshal(data, &identity) != nil {
		return model.HandoffIdentity{}, domain.ErrUnavailable
	}
	return identity, nil
}
