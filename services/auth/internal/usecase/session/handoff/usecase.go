// Package handoff exchanges a protected client-service link for a normal client session.
package handoff

import (
	"context"
	"encoding/base64"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

type Resolver interface {
	Resolve(context.Context, string) (model.HandoffIdentity, error)
}
type Users interface {
	LockByID(context.Context, uuid.UUID) (model.User, error)
}
type Sessions interface {
	Save(context.Context, model.RefreshSession) error
	Revoke(context.Context, [32]byte) error
}
type AccessTokens interface {
	Issue(model.Principal) (model.AccessToken, error)
}
type RefreshTokens interface {
	Generate() (model.RefreshSecret, error)
	Hash(string) ([32]byte, error)
}
type Transactions interface {
	Within(context.Context, func(context.Context) error) error
}
type Params struct {
	Resolver      Resolver
	Users         Users
	Sessions      Sessions
	AccessTokens  AccessTokens
	RefreshTokens RefreshTokens
	Transactions  Transactions
}
type Usecase struct {
	params Params
	now    func() time.Time
}

func New(params Params) *Usecase { return &Usecase{params: params, now: time.Now} }

func (u *Usecase) Execute(ctx context.Context, in model.HandoffParams) (model.HandoffResult, error) {
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(in.Token)
	if err != nil || len(in.Token) != 43 || len(decoded) != 32 {
		return model.HandoffResult{}, domain.ErrUnauthorized
	}
	identity, err := u.params.Resolver.Resolve(ctx, in.Token)
	if err != nil {
		return model.HandoffResult{}, err
	}
	if identity.UserID == uuid.Nil || identity.OrgID == uuid.Nil || identity.ApplicationID == uuid.Nil {
		return model.HandoffResult{}, domain.ErrUnauthorized
	}
	var out model.HandoffResult
	err = u.params.Transactions.Within(ctx, func(ctx context.Context) error {
		user, err := u.params.Users.LockByID(ctx, identity.UserID)
		if errors.Is(err, domain.ErrUserNotFound) {
			return domain.ErrUnauthorized
		}
		if err != nil {
			return err
		}
		if !user.Active || user.Role != model.RoleClient || !user.CanSubmit || user.OrgID != identity.OrgID || user.UserID != identity.UserID {
			return domain.ErrUnauthorized
		}
		access, err := u.params.AccessTokens.Issue(user.Principal)
		if err != nil {
			return err
		}
		refresh, err := u.params.RefreshTokens.Generate()
		if err != nil {
			return err
		}
		now := u.now().UTC().Truncate(time.Microsecond)
		session := model.RefreshSession{Hash: refresh.Hash, UserID: user.UserID, CreatedAt: now, ExpiresAt: now.Add(model.RefreshLifetime)}
		if err = u.params.Sessions.Save(ctx, session); err != nil {
			return err
		}
		if oldHash, hashErr := u.params.RefreshTokens.Hash(in.PreviousRefresh); hashErr == nil {
			if err = u.params.Sessions.Revoke(ctx, oldHash); err != nil {
				return err
			}
		}
		out = model.HandoffResult{LoginResult: model.LoginResult{AccessToken: access, RefreshToken: refresh.Token, RefreshExpiresAt: session.ExpiresAt}, RedirectPath: "/cabinet/applications/" + identity.ApplicationID.String() + "#documents"}
		return nil
	})
	if err != nil {
		return model.HandoffResult{}, err
	}
	return out, nil
}
