package document

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Repository interface {
	AddDocument(context.Context, model.AddApplicationDocumentParams) (model.ApplicationDocument, error)
}

type Usecase struct{ repository Repository }

func New(repository Repository) *Usecase { return &Usecase{repository: repository} }

func (u *Usecase) Execute(ctx context.Context, params model.AddApplicationDocumentParams) (model.ApplicationDocument, error) {
	if params.ApplicationID == uuid.Nil || params.OrgID == uuid.Nil || params.UserID == uuid.Nil || params.IdempotencyKey == uuid.Nil {
		return model.ApplicationDocument{}, domain.ErrInvalidDocumentUpload
	}
	if err := ValidateContent(params); err != nil {
		return model.ApplicationDocument{}, err
	}

	return u.repository.AddDocument(ctx, params)
}

func ValidateContent(params model.AddApplicationDocumentParams) error {
	if !validDocumentType(params.DocumentType) || strings.TrimSpace(params.FileName) == "" || len(params.Content) == 0 || len(params.Content) > MaxDocumentSize {
		return domain.ErrInvalidDocumentUpload
	}
	if params.RequirementID != nil || params.CoverageFrom != nil || params.CoverageTo != nil {
		if params.RequirementID == nil || strings.TrimSpace(*params.RequirementID) == "" || len(*params.RequirementID) > 512 || params.CoverageFrom == nil || params.CoverageTo == nil || params.CoverageFrom.After(*params.CoverageTo) {
			return &requirements.RuleError{Code: requirements.InvalidDocumentCoverage}
		}
	}
	if err := validateFile(params.FileName, params.Content); err != nil {
		return err
	}
	return nil
}
