// Package assistantauth binds a delayed case read to the authenticated user.
package assistantauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrUnauthenticated = errors.New("assistant session expired")
	ErrForbidden       = errors.New("assistant membership changed")
	ErrUnavailable     = errors.New("identity source unavailable")
)

type (
	checkKey   struct{}
	bindingKey struct{}
)

func Binding(ctx context.Context) string { b, _ := ctx.Value(bindingKey{}).(string); return b }

func WithCheck(ctx context.Context, binding string, check func(context.Context) error) context.Context {
	return context.WithValue(context.WithValue(ctx, bindingKey{}, binding), checkKey{}, check)
}

func Check(ctx context.Context) error {
	check, ok := ctx.Value(checkKey{}).(func(context.Context) error)
	if !ok || check == nil {
		return ErrUnavailable
	}
	return check(ctx)
}

type Identity struct {
	ID        uuid.UUID
	OrgID     uuid.UUID
	Role      string
	CanSubmit bool
	Expires   int64
}

// Current uses the auth service which supplied the signing keys. The auth service
// verifies the bearer and reads the active account, organization and permissions.
func Current(ctx context.Context, client *http.Client, jwksURL, token string, identity Identity) error {
	if identity.Expires <= time.Now().Unix() {
		return ErrUnauthenticated
	}
	u, err := url.Parse(jwksURL)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ErrUnavailable
	}
	if !strings.HasSuffix(u.Path, "/.well-known/jwks.json") || u.RawQuery != "" || u.Fragment != "" {
		return ErrUnavailable
	}
	u.Path = strings.TrimSuffix(u.Path, "/.well-known/jwks.json") + "/auth/me"
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthenticated
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusOK:
	default:
		return ErrUnavailable
	}
	var me struct {
		ID           uuid.UUID `json:"id"`
		Role         string    `json:"role"`
		CanSubmit    *bool     `json:"can_submit"`
		Organization *struct {
			ID uuid.UUID `json:"id"`
		} `json:"organization"`
	}
	const maxProfile = 32 << 10
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxProfile+1))
	if err != nil || len(raw) > maxProfile || json.Unmarshal(raw, &me) != nil || me.ID == uuid.Nil || me.Role == "" || me.CanSubmit == nil {
		return ErrUnavailable
	}
	org := uuid.Nil
	if me.Organization != nil {
		org = me.Organization.ID
	}
	if me.ID != identity.ID || me.Role != identity.Role || org != identity.OrgID || (me.Role == "CLIENT" && *me.CanSubmit != identity.CanSubmit) {
		return ErrForbidden
	}
	if identity.Expires <= time.Now().Unix() {
		return ErrUnauthenticated
	}
	return nil
}
