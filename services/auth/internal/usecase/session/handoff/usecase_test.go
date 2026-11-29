package handoff

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

type dependencies struct {
	identity                                           model.HandoffIdentity
	user                                               model.User
	resolveErr, lockErr, saveErr, revokeErr, commitErr error
	resolves                                           int
	saved                                              []model.RefreshSession
	revoked                                            [][32]byte
	issued                                             []model.Principal
}

func (d *dependencies) Resolve(context.Context, string) (model.HandoffIdentity, error) {
	d.resolves++
	return d.identity, d.resolveErr
}

func (d *dependencies) LockByID(_ context.Context, id uuid.UUID) (model.User, error) {
	if id != d.identity.UserID {
		panic("untrusted user ID")
	}
	return d.user, d.lockErr
}

func (d *dependencies) Save(_ context.Context, s model.RefreshSession) error {
	d.saved = append(d.saved, s)
	return d.saveErr
}

func (d *dependencies) Revoke(_ context.Context, h [32]byte) error {
	d.revoked = append(d.revoked, h)
	return d.revokeErr
}

func (d *dependencies) Issue(p model.Principal) (model.AccessToken, error) {
	d.issued = append(d.issued, p)
	return model.AccessToken{Token: "client-access", ExpiresIn: 900}, nil
}

func (d *dependencies) Generate() (model.RefreshSecret, error) {
	return model.RefreshSecret{Token: "new-refresh", Hash: [32]byte{1}}, nil
}

func (d *dependencies) Hash(raw string) ([32]byte, error) {
	if raw != "old-refresh" {
		return [32]byte{}, errors.New("malformed")
	}
	return [32]byte{2}, nil
}

func (d *dependencies) Within(ctx context.Context, fn func(context.Context) error) error {
	if err := fn(ctx); err != nil {
		return err
	}
	return d.commitErr
}

func setup() (*Usecase, *dependencies, string) {
	id := model.HandoffIdentity{UserID: uuid.New(), OrgID: uuid.New(), ApplicationID: uuid.New()}
	d := &dependencies{identity: id, user: model.User{Principal: model.Principal{UserID: id.UserID, OrgID: id.OrgID, Role: model.RoleClient, CanSubmit: true}, Active: true}}
	return New(Params{Resolver: d, Users: d, Sessions: d, AccessTokens: d, RefreshTokens: d, Transactions: d}), d, base64.RawURLEncoding.EncodeToString(make([]byte, 32))
}

func TestExchangeCreatesExactClientSessionAndReplacesPreviousRefresh(t *testing.T) {
	u, d, token := setup()
	out, err := u.Execute(t.Context(), model.HandoffParams{Token: token, PreviousRefresh: "old-refresh"})
	if err != nil {
		t.Fatal(err)
	}
	if out.RedirectPath != "/cabinet/applications/"+d.identity.ApplicationID.String()+"#documents" || out.AccessToken.Token != "client-access" || out.RefreshToken != "new-refresh" {
		t.Fatalf("invalid result: %+v", out)
	}
	if len(d.saved) != 1 || d.saved[0].UserID != d.identity.UserID || d.saved[0].ExpiresAt.Sub(d.saved[0].CreatedAt) != model.RefreshLifetime || len(d.revoked) != 1 || d.revoked[0] != ([32]byte{2}) || len(d.issued) != 1 || d.issued[0] != d.user.Principal {
		t.Fatal("wrong client or refresh replacement")
	}
	if time.Until(out.RefreshExpiresAt) < 6*24*time.Hour {
		t.Fatal("incorrect session lifetime")
	}
}

func TestExchangeFailsClosedWithoutChangingPreviousSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*dependencies)
	}{
		{"revoked or expired link", func(d *dependencies) { d.resolveErr = domain.ErrUnauthorized }},
		{"unknown account", func(d *dependencies) { d.lockErr = domain.ErrUserNotFound }},
		{"inactive", func(d *dependencies) { d.user.Active = false }},
		{"agent", func(d *dependencies) { d.user.Role = model.RoleAgent }},
		{"viewer", func(d *dependencies) { d.user.CanSubmit = false }},
		{"wrong org", func(d *dependencies) { d.user.OrgID = uuid.New() }},
		{"wrong user", func(d *dependencies) { d.user.UserID = uuid.New() }},
		{"no application", func(d *dependencies) { d.identity.ApplicationID = uuid.Nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u, d, token := setup()
			tc.change(d)
			out, err := u.Execute(t.Context(), model.HandoffParams{Token: token, PreviousRefresh: "old-refresh"})
			if !errors.Is(err, domain.ErrUnauthorized) || out != (model.HandoffResult{}) || len(d.saved) != 0 || len(d.revoked) != 0 || len(d.issued) != 0 {
				t.Fatalf("invalid handoff changed auth: err=%v", err)
			}
		})
	}
}

func TestMalformedSecretNeverReachesClientService(t *testing.T) {
	u, d, _ := setup()
	for _, raw := range []string{"", "bad", "//example.test", string(make([]byte, 43))} {
		if _, err := u.Execute(t.Context(), model.HandoffParams{Token: raw}); !errors.Is(err, domain.ErrUnauthorized) {
			t.Fatal("malformed token accepted")
		}
	}
	if d.resolves != 0 {
		t.Fatal("malformed token reached client service")
	}
}

func TestFailedTransactionReturnsNoCredentials(t *testing.T) {
	for _, point := range []string{"save", "revoke", "commit"} {
		t.Run(point, func(t *testing.T) {
			u, d, token := setup()
			failure := errors.New("database unavailable")
			switch point {
			case "save":
				d.saveErr = failure
			case "revoke":
				d.revokeErr = failure
			case "commit":
				d.commitErr = failure
			}
			out, err := u.Execute(t.Context(), model.HandoffParams{Token: token, PreviousRefresh: "old-refresh"})
			if !errors.Is(err, failure) || out != (model.HandoffResult{}) {
				t.Fatal("failed transaction leaked credentials")
			}
		})
	}
}
