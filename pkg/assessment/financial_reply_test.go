package assessment

import "testing"

func TestRequestedMonthSupplementsDemoLedger(t *testing.T) {
	in := demoInput()
	if q := FinancialQuestions(in); len(q) != 0 {
		t.Fatal(q)
	}
	month := &in.Sources.Financials.Months[4]
	month.Taxes = nil
	q := FinancialQuestions(in)
	if len(q) != 1 || q[0].Path != "months."+month.Period+".taxes_kopecks" {
		t.Fatal(q)
	}
	p := Provenance{SourceRef: "client:demo", Quality: "DECLARED", ObservedAt: in.AsOf}
	in.Submission.Financials = &FinancialInput{Currency: "RUB", Provenance: p, Months: []Month{{Period: month.Period, Taxes: ptr(int64(0)), Provenance: p}}}
	if result := Evaluate(in); result.Status != "READY_FOR_CONFIRMATION" || !result.Financial.Provenance.IsMock || result.Financial.History[4].Quality != "DECLARED" || len(result.Financial.History[4].EvidenceRefs) != 2 {
		t.Fatalf("%+v", result)
	}
	if month.Taxes != nil || len(FinancialQuestions(in)) != 0 {
		t.Fatal("source mutated or missing value repeated")
	}
	in.Submission.Financials.Months[0].FixedCosts = ptr(int64(0))
	if result := Evaluate(in); result.Status != "MANUAL_REVIEW" || result.Issues[0].Code != "SOURCE_CONFLICT" {
		t.Fatal(result)
	}
}

func TestMissingLedgerUsesDocumentPlan(t *testing.T) {
	in := demoInput()
	in.Sources.Financials = nil
	if questions := FinancialQuestions(in); len(questions) != 0 {
		t.Fatalf("whole ledger requested from client: %v", questions)
	}
}

func TestOnlyDebtCoverageIsRequested(t *testing.T) {
	in := demoInput()
	f := in.Sources.Financials
	f.DebtScheduleThrough = "2026-12"
	questions := FinancialQuestions(in)
	if len(questions) != 1 || questions[0].Path != "debt_schedule.2029-10" {
		t.Fatal(questions)
	}
	p := Provenance{SourceRef: "client:demo", Quality: "DECLARED", ObservedAt: in.AsOf}
	in.Submission.Financials = &FinancialInput{Currency: "RUB", Provenance: p, DebtScheduleThrough: "2029-10"}
	if result := Evaluate(in); result.Status != "READY_FOR_CONFIRMATION" {
		t.Fatal(result)
	}
}
