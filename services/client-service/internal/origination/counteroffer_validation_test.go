package origination

import (
	"testing"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

func TestCounterofferTransportKeepsHistoricalAndLineTermsWithoutInventingSchedule(t *testing.T) {
	terms := &commonpb.CreditTerms{FinancingMode: commonpb.FinancingMode_FINANCING_MODE_SINGLE, RepaymentMethod: commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED, InterestDayCount: commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED}
	if !validReviewCreditTerms(terms) {
		t.Fatal("historical schedule-less terms rejected")
	}
	deadline := "2027-02-10"
	terms.FinancingMode = commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE
	terms.DrawdownDeadline = &deadline
	if !validReviewCreditTerms(terms) {
		t.Fatal("line with unknown drawdowns rejected")
	}
	if len(terms.PaymentSchedule) != 0 || terms.ScheduleDate != nil {
		t.Fatal("client invented a payment schedule")
	}
	terms.PaymentSchedule = []*commonpb.CreditPayment{{DueDate: "invalid-date"}}
	if validReviewCreditTerms(terms) {
		t.Fatal("malformed schedule accepted")
	}
}
