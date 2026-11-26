package assistance

import (
	"strings"
	"testing"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

func TestValidateNeedNumericAndUnicodeBounds(t *testing.T) {
	term := 120
	limit := creditcalc.MaxMoney
	description := strings.Repeat("😀", 1000)
	valid := api.CreateNeed{RequestedAmountKopecks: &limit, RequestedTermMonths: &term, PurposeDescription: &description}
	if issue := validateNeed(valid); issue != "" {
		t.Fatalf("boundary values rejected: %s", issue)
	}
	overflow := limit + 1
	invalid := valid
	invalid.MaxPaymentKopecks = &overflow
	if issue := validateNeed(invalid); issue == "" {
		t.Error("unsafe money accepted")
	}
	excessiveTerm := term + 1
	invalid = valid
	invalid.RequestedTermMonths = &excessiveTerm
	if issue := validateNeed(invalid); issue == "" {
		t.Error("term greater than 120 months accepted")
	}
	tooLong := description + "😀"
	invalid = valid
	invalid.PurposeDescription = &tooLong
	if issue := validateNeed(invalid); issue == "" {
		t.Error("oversized description accepted")
	}
}

func TestValidateNeedMinimumDoesNotExceedRequested(t *testing.T) {
	requested, minimum := int64(100), int64(101)
	input := api.CreateNeed{RequestedAmountKopecks: &requested, MinimumUsefulAmountKopecks: &minimum}
	if validateNeed(input) == "" {
		t.Fatal("minimum greater than requested accepted")
	}
	minimum = requested
	if issue := validateNeed(input); issue != "" {
		t.Fatal(issue)
	}
}
