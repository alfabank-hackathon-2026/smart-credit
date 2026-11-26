package model

import (
	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
)

type WorkflowCommand struct {
	AssignmentID         uuid.UUID
	GrantID              uuid.UUID
	Actor                Principal
	Agent                bool
	AssistanceID         uuid.UUID
	Key                  uuid.UUID
	Version              int64
	Action               string
	Need                 *api.CreateNeed
	Recommendation       *flow.RecommendationInput
	RecommendationReview *flow.RecommendationReview
	Package              *flow.PackageInput
	PackageReview        *flow.PackageReview
}
