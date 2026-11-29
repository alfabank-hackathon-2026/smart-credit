package handoff

import (
	"context"
	"errors"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/generated"
	loginhttp "github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/http/session/login"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/http/sessioncookie"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

type Usecase interface {
	Execute(context.Context, model.HandoffParams) (model.HandoffResult, error)
}
type Handler struct {
	usecase Usecase
	cookies loginhttp.Cookies
}

func New(usecase Usecase, cookies loginhttp.Cookies) *Handler {
	return &Handler{usecase: usecase, cookies: cookies}
}

func (h *Handler) Exchange(ctx context.Context, request generated.ExchangeClientHandoffRequestObject) (generated.ExchangeClientHandoffResponseObject, error) {
	if request.Body == nil || request.Body.Token == nil {
		return nil, domain.ErrInvalidRequest
	}
	if h.usecase == nil || h.cookies == nil {
		return nil, errors.New("client handoff is not configured")
	}
	out, err := h.usecase.Execute(ctx, model.HandoffParams{Token: *request.Body.Token, PreviousRefresh: sessioncookie.Token(ctx)})
	if err != nil {
		return nil, err
	}
	cookie := h.cookies.Set(out.RefreshToken, out.RefreshExpiresAt)
	return generated.ExchangeClientHandoff200JSONResponse{Body: generated.ClientHandoffResponse{AccessToken: out.AccessToken.Token, TokenType: "Bearer", ExpiresIn: out.AccessToken.ExpiresIn, RedirectPath: out.RedirectPath}, Headers: generated.ExchangeClientHandoff200ResponseHeaders{SetCookie: &cookie}}, nil
}
