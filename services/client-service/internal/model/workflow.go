package model

import (
	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
)

type WorkflowCommand struct {
	PartnerID            uuid.UUID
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
	DocumentRequest      *DocumentRequestInput
	DocumentReview       *DocumentReview
	DocumentRequestID    uuid.UUID
	DocumentItemID       uuid.UUID
	DocumentBindings     []DocumentBinding
}

type WorkflowWorkspace struct {
	flow.Workspace
	// Include the service's catalog explanation alongside the recommendation.
	Recommendation      *WorkflowRecommendation `json:"recommendation,omitempty"`
	RecommendationCheck *RecommendationCheck    `json:"recommendation_check,omitempty"`
	DocumentRequests    []DocumentRequest       `json:"document_requests"`
}

type WorkflowRecommendation struct {
	flow.Recommendation
	NoMatchProducts *[]RecommendationProductMatch `json:"no_match_products,omitempty"`
}

type RecommendationCheck struct {
	MissingFields []string                     `json:"missing_fields"`
	Products      []RecommendationProductMatch `json:"products"`
}

type RecommendationProductMatch struct {
	ProductID   uuid.UUID                  `json:"product_id"`
	ProductName string                     `json:"product_name"`
	Limitations []RecommendationLimitation `json:"limitations"`
}

type RecommendationLimitation struct {
	Code  string `json:"code"`
	Limit *int64 `json:"limit,omitempty"`
}
