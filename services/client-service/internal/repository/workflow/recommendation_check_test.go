package workflow

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestRecommendationCheckReportsMissingFieldsAndAllRestrictions(t *testing.T) {
	product := common.Product{
		PurposeTags: []common.PurposeTag{common.PurposeTagEQUIPMENT},
		MinAmount:   common.Money{AmountKopecks: 100}, MaxAmount: common.Money{AmountKopecks: 200},
		MinTermMonths: 6, MaxTermMonths: 36,
	}
	other, blank := common.PurposeTagOTHER, " \t"
	check := checkRecommendation(api.Need{Purpose: &other, PurposeDescription: &blank}, []common.Product{product})
	if !slices.Equal(check.MissingFields, []string{needPurposeDescription, needRequestedAmount, needRequestedTerm}) {
		t.Fatalf("missing fields: %v", check.MissingFields)
	}
	if len(check.Products[0].Limitations) != 1 || check.Products[0].Limitations[0].Code != purposeUnsupported {
		t.Fatalf("partial need limitations: %+v", check.Products[0].Limitations)
	}
	check = checkRecommendation(api.Need{}, nil)
	if !slices.Equal(check.MissingFields, []string{needPurpose, needRequestedAmount, needRequestedTerm}) {
		t.Fatalf("empty need fields: %v", check.MissingFields)
	}

	purpose, description := common.PurposeTagWORKINGCAPITAL, "Закупка"
	amount, term := int64(99), 37
	minAmount, maxTerm := int64(100), int64(36)
	need := api.Need{Purpose: &purpose, PurposeDescription: &description, RequestedAmountKopecks: &amount, RequestedTermMonths: &term}
	want := []model.RecommendationLimitation{{Code: purposeUnsupported}, {Code: amountBelowMin, Limit: &minAmount}, {Code: termAboveMax, Limit: &maxTerm}}
	if got := productLimitations(need, product); !reflect.DeepEqual(got, want) {
		t.Fatalf("limitations: %+v", got)
	}
	purpose, amount, term = common.PurposeTagEQUIPMENT, 200, 6
	if err := compatibleNeed(need, product); err != nil {
		t.Fatalf("inclusive bounds were rejected: %v", err)
	}
}

func TestRecommendationPublicationChecksCatalogAndAllOptions(t *testing.T) {
	main, alternative := uuid.New(), uuid.New()
	check := model.RecommendationCheck{
		Products: []model.RecommendationProductMatch{
			{ProductID: main},
			{ProductID: alternative, Limitations: []model.RecommendationLimitation{{Code: purposeUnsupported}}},
		},
	}
	input := flow.RecommendationInput{Kind: flow.NOMATCH, Reason: "Причина"}
	var failure *domain.WorkflowError
	if err := validateRecommendationPublication(input, check); !errors.As(err, &failure) || failure.Code != "NO_MATCH_NOT_ALLOWED" {
		t.Fatalf("false NO_MATCH: %v", err)
	}
	if err := validateRecommendationPublication(input, model.RecommendationCheck{Products: check.Products[1:]}); err != nil {
		t.Fatalf("genuine NO_MATCH: %v", err)
	}
	if err := validateRecommendationPublication(input, model.RecommendationCheck{}); err != nil {
		t.Fatalf("empty catalog: %v", err)
	}
	if err := validateRecommendationPublication(input, model.RecommendationCheck{MissingFields: []string{needPurpose}}); !errors.As(err, &failure) || failure.Code != "INCOMPLETE_NEED" {
		t.Fatalf("incomplete need treated as NO_MATCH: %v", err)
	}
	input.Kind = flow.PRODUCTS
	input.Options = []flow.ProductChoice{{ProductId: main}, {ProductId: alternative}}
	input.SelectedProductId = &main
	if err := validateRecommendationPublication(input, check); !errors.As(err, &failure) || failure.Code != "PRODUCT_INCOMPATIBLE" || len(failure.RecommendationCheck.Products) != 1 || failure.RecommendationCheck.Products[0].ProductID != alternative {
		t.Fatalf("incompatible alternative: %v", err)
	}
	input.Options = input.Options[:1]
	if err := validateRecommendationPublication(input, check); err != nil {
		t.Fatalf("compatible recommendation rejected: %v", err)
	}
}
