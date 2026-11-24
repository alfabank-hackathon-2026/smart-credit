package authmiddleware

import (
	"context"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
)

type Verifier interface {
	Verify(context.Context, string) (jwt.Principal, error)
}
