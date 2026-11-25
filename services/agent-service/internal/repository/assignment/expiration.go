package assignmentrepository

import (
	"context"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

func (r *Repository) SaveExpired(ctx context.Context, a domain.Assignment) (time.Time, error) {
	return r.saveTerminal(ctx, a, []string{domain.StatusOffered})
}
