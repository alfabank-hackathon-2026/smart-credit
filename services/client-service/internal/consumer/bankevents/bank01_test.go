package bankevents

import (
	"testing"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

func TestBANK01ProjectedOfferRetainsScheduleAndLimit(t *testing.T) {
	day := "2026-01-01"
	limit := int64(9_862_098)
	value := &commonpb.CreditTerms{FinancingMode: commonpb.FinancingMode_FINANCING_MODE_SINGLE, RepaymentMethod: commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED, InterestDayCount: commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED, ScheduleDate: &day, PaymentLimitKopecks: &limit, PaymentSchedule: []*commonpb.CreditPayment{{Number: 1, Period: "2026-02", DueDate: "2026-02-01", PaymentKopecks: 9_862_098, PrincipalKopecks: 8_333_333, InterestKopecks: 1_528_765, BalanceKopecks: 91_666_667}}}
	got, err := creditTerms(value)
	if err != nil {
		t.Fatal(err)
	}
	if got.ScheduleDate == nil || got.ScheduleDate.String() != day || got.PaymentLimitKopecks == nil || *got.PaymentLimitKopecks != limit || got.PaymentSchedule == nil || len(*got.PaymentSchedule) != 1 {
		t.Fatalf("schedule lost in public projection: %+v", got)
	}
	row := (*got.PaymentSchedule)[0]
	if row.DueDate.String() != "2026-02-01" || row.PaymentKopecks != 9_862_098 || row.InterestKopecks != 1_528_765 {
		t.Fatal(row)
	}
	value.ScheduleDate = nil
	value.PaymentSchedule = nil
	value.PaymentLimitKopecks = nil
	legacy, err := creditTerms(value)
	if err != nil || legacy.ScheduleDate != nil || legacy.PaymentSchedule != nil {
		t.Fatal("historical offer received a new schedule", legacy, err)
	}
}
