package model

import (
	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
)

type Product struct {
	RequirementsPolicyVersion *string
	ID                        uuid.UUID
	Version                   int64
	Code                      string
	Name                      string
	Description               string
	PurposeTags               []string
	MinAmountKopecks          int64
	MaxAmountKopecks          int64
	MinTermMonths             int
	MaxTermMonths             int
	IndicativeRateBps         *int
	RequiredDocumentTypes     []string
	FinancingModes            []common.FinancingMode
	SecurityKinds             []common.SecurityKind
}

type ProductCatalog struct {
	Items   []Product
	Version int64
}
