package workflow

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

const (
	needPurpose            = "purpose"
	needPurposeDescription = "purpose_description"
	needRequestedAmount    = "requested_amount_kopecks"
	needRequestedTerm      = "requested_term_months"
	purposeUnsupported     = "PURPOSE_UNSUPPORTED"
	amountBelowMin         = "AMOUNT_BELOW_MIN"
	amountAboveMax         = "AMOUNT_ABOVE_MAX"
	termBelowMin           = "TERM_BELOW_MIN"
	termAboveMax           = "TERM_ABOVE_MAX"
)

func checkRecommendation(need api.Need, products []common.Product) model.RecommendationCheck {
	check := model.RecommendationCheck{
		MissingFields: []string{},
		Products:      make([]model.RecommendationProductMatch, 0, len(products)),
	}
	if need.Purpose == nil {
		check.MissingFields = append(check.MissingFields, needPurpose)
	} else if *need.Purpose == common.PurposeTagOTHER && (need.PurposeDescription == nil || strings.TrimSpace(*need.PurposeDescription) == "") {
		check.MissingFields = append(check.MissingFields, needPurposeDescription)
	}
	if need.RequestedAmountKopecks == nil {
		check.MissingFields = append(check.MissingFields, needRequestedAmount)
	}
	if need.RequestedTermMonths == nil {
		check.MissingFields = append(check.MissingFields, needRequestedTerm)
	}
	for _, product := range products {
		check.Products = append(check.Products, model.RecommendationProductMatch{
			ProductID: product.Id, ProductName: product.Name, Limitations: productLimitations(need, product),
		})
	}
	return check
}

func productLimitations(need api.Need, product common.Product) []model.RecommendationLimitation {
	limits := []model.RecommendationLimitation{}
	if need.Purpose != nil && !slices.Contains(product.PurposeTags, *need.Purpose) {
		limits = append(limits, model.RecommendationLimitation{Code: purposeUnsupported})
	}
	if amount := need.RequestedAmountKopecks; amount != nil {
		minAmount, maxAmount := product.MinAmount.AmountKopecks, product.MaxAmount.AmountKopecks
		if *amount < minAmount {
			limits = append(limits, model.RecommendationLimitation{Code: amountBelowMin, Limit: &minAmount})
		} else if *amount > maxAmount {
			limits = append(limits, model.RecommendationLimitation{Code: amountAboveMax, Limit: &maxAmount})
		}
	}
	if term := need.RequestedTermMonths; term != nil {
		minTerm, maxTerm := int64(product.MinTermMonths), int64(product.MaxTermMonths)
		if int64(*term) < minTerm {
			limits = append(limits, model.RecommendationLimitation{Code: termBelowMin, Limit: &minTerm})
		} else if int64(*term) > maxTerm {
			limits = append(limits, model.RecommendationLimitation{Code: termAboveMax, Limit: &maxTerm})
		}
	}
	return limits
}

func validateRecommendationPublication(in flow.RecommendationInput, check model.RecommendationCheck) error {
	if len(check.MissingFields) > 0 {
		return invalidRecommendationCheck("INCOMPLETE_NEED", "Уточните недостающие данные потребности.", check)
	}
	if strings.TrimSpace(in.Reason) == "" || utf8.RuneCountInString(in.Reason) > 1000 || len(in.Options) > 3 {
		return domain.WorkflowInvalid("INVALID_RECOMMENDATION", "Проверьте обоснование и список продуктов.")
	}
	switch in.Kind {
	case flow.NOMATCH:
		if len(in.Options) > 0 || in.SelectedProductId != nil {
			return domain.WorkflowInvalid("INVALID_RECOMMENDATION", "У результата без подходящих продуктов должен быть пустой список вариантов.")
		}
		if slices.ContainsFunc(check.Products, func(match model.RecommendationProductMatch) bool { return len(match.Limitations) == 0 }) {
			return invalidRecommendationCheck("NO_MATCH_NOT_ALLOWED", "В каталоге есть продукты, подходящие под запрос.", check)
		}
	case flow.PRODUCTS:
		if in.SelectedProductId == nil || !slices.ContainsFunc(in.Options, func(option flow.ProductChoice) bool { return option.ProductId == *in.SelectedProductId }) {
			return domain.WorkflowInvalid("INVALID_RECOMMENDATION", "Выберите основной продукт из списка вариантов.")
		}
		selected := make(map[uuid.UUID]bool, len(in.Options))
		for _, option := range in.Options {
			if selected[option.ProductId] {
				return domain.WorkflowInvalid("INVALID_RECOMMENDATION", "Продукты не должны повторяться.")
			}
			selected[option.ProductId] = true
		}
		incompatible := []model.RecommendationProductMatch{}
		for _, match := range check.Products {
			if selected[match.ProductID] && len(match.Limitations) > 0 {
				incompatible = append(incompatible, match)
			}
		}
		if len(incompatible) > 0 {
			check.Products = incompatible
			return invalidRecommendationCheck("PRODUCT_INCOMPATIBLE", "В рекомендации есть продукты, которые не подходят под запрос.", check)
		}
	default:
		return domain.WorkflowInvalid("INVALID_RECOMMENDATION", "Проверьте результат подбора.")
	}
	return nil
}

func compatibleNeed(need api.Need, product common.Product) error {
	check := checkRecommendation(need, []common.Product{product})
	if len(check.MissingFields) > 0 {
		return invalidRecommendationCheck("INCOMPLETE_NEED", "Уточните недостающие данные потребности.", check)
	}
	if len(check.Products[0].Limitations) > 0 {
		return invalidRecommendationCheck("PRODUCT_INCOMPATIBLE", "Продукт не соответствует цели, сумме или сроку.", check)
	}
	return nil
}

func invalidRecommendationCheck(code, detail string, check model.RecommendationCheck) error {
	return &domain.WorkflowError{Code: code, Detail: detail, Kind: "invalid", RecommendationCheck: &check}
}
