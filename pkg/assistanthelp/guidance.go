package assistanthelp

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

type CoverageInput struct {
	Total       int64 `json:"total_kopecks"`
	RequiredNow int64 `json:"required_now_kopecks"`
	OwnFunds    int64 `json:"own_funds_kopecks"`
}

type Coverage struct {
	OfferAmount int64  `json:"offer_amount_kopecks"`
	FirstGap    int64  `json:"first_gap_kopecks"`
	TotalGap    int64  `json:"total_gap_kopecks"`
	Action      string `json:"action"`
}

func calculateCoverage(offer int64, p CoverageInput) (Coverage, error) {
	if offer <= 0 || offer > creditcalc.MaxMoney || p.Total <= 0 || p.Total > creditcalc.MaxMoney ||
		p.RequiredNow <= 0 || p.RequiredNow > p.Total || p.OwnFunds < 0 || p.OwnFunds > p.Total {
		return Coverage{}, errors.New("INVALID_PURCHASE_BUDGET")
	}
	funding := offer + p.OwnFunds
	out := Coverage{OfferAmount: offer, FirstGap: max(0, p.RequiredNow-funding), TotalGap: max(0, p.Total-funding)}
	switch {
	case out.TotalGap == 0:
		out.Action = "COVERS_TOTAL"
	case out.FirstGap == 0:
		out.Action = "FUND_FIRST_STAGE"
	default:
		out.Action = "DISCUSS_GAP"
	}
	return out, nil
}

type AnalystInput struct {
	Status             string
	Amount             int64
	Term               int
	ProductID          string
	Preferences        assessment.Preferences
	Result             *assessment.Result
	OpenRequestID      string
	OpenRequestMessage string
}

type Recommendation struct {
	Action       string   `json:"action"`
	Reasons      []string `json:"reasons"`
	CandidateID  string   `json:"candidate_id,omitempty"`
	AssessmentID string   `json:"assessment_id,omitempty"`
	Source       string   `json:"source"`
}

func adviseAnalyst(in AnalystInput, now time.Time) (Recommendation, []assessment.Candidate) {
	rec := Recommendation{Action: "REVIEW", Source: sourceRules}
	r := in.Result
	switch {
	case in.Status == statusNeedsInfo && in.OpenRequestID != "":
		rec.Action = "WAIT_INFO"
		rec.Reasons = []string{"Банк уже направил запрос. Дождитесь ответа клиента."}
		if in.OpenRequestMessage != "" {
			rec.Reasons = append(rec.Reasons, in.OpenRequestMessage)
		}
		if r != nil {
			rec.Reasons = append(rec.Reasons, issueMessages(r.Issues)...)
		}
	case in.Status != statusManualReview:
		rec.Reasons = []string{"Дождитесь завершения текущего этапа обработки заявки."}
	case r == nil || !r.ValidUntil.After(now):
		rec.Action = "RECHECK"
		rec.Reasons = []string{"Актуального расчёта по заявке нет. Обновите проверку перед выбором условий."}
	case r.Checks.Conclusion != conclusionClear:
		rec.Reasons = []string{"Разберите результаты проверок источников до выбора условий."}
		for _, source := range r.Checks.Sources {
			if source.Status != "SUCCESS" || source.Conclusion != conclusionClear {
				rec.Reasons = append(rec.Reasons, sourceText(source))
			}
			if len(rec.Reasons) == 4 {
				break
			}
		}
	case r.Status == "NO_AFFORDABLE_OPTION":
		rec.Reasons = []string{"В актуальном расчёте нет условий, которые проходят проверку денежного потока и ограничения клиента."}
	case r.Status != "READY_FOR_CONFIRMATION":
		rec.Reasons = issueMessages(r.Issues)
		if len(rec.Reasons) == 0 {
			rec.Reasons = []string{"Результат оценки требует ручного разбора."}
		}
	default:
		minimum, err := assessment.UsefulMinimum(in.Amount, in.Preferences)
		if err != nil {
			rec.Reasons = []string{"Уточните и подтвердите обязательные расходы, собственные средства и возможность закупки по этапам. Полезность варианта для клиента пока не подтверждена."}
			return rec, nil
		}
		var choices []assessment.Candidate
		for _, c := range r.Candidates {
			if c.ID != "" && c.ValidUntil.After(now) && c.Schedule.AmountKopecks >= minimum {
				choices = append(choices, c)
			}
		}
		if len(choices) > 0 {
			rec.AssessmentID = r.ID
			choices = optionsAtBestPriority(choices, in.Preferences.Priority)
			return withCandidate(rec, in, choices[0]), choices
		}
		rec.Reasons = []string{"Нет актуального варианта, покрывающего минимальную сумму, которую указал клиент."}
	}
	return rec, nil
}

func optionsAtBestPriority(candidates []assessment.Candidate, priority string) []assessment.Candidate {
	metric := func(c assessment.Candidate) int64 {
		switch priority {
		case "LOW_PAYMENT":
			return c.Schedule.PaymentKopecks
		case "LOW_TOTAL_COST":
			return c.Schedule.TotalPaymentKopecks
		default:
			return c.UncoveredNeedKopecks
		}
	}
	best := metric(candidates[0])
	for _, candidate := range candidates[1:] {
		best = min(best, metric(candidate))
	}
	return slices.DeleteFunc(candidates, func(candidate assessment.Candidate) bool {
		return metric(candidate) != best
	})
}

func withCandidate(rec Recommendation, in AnalystInput, c assessment.Candidate) Recommendation {
	rec.Action = "COUNTER"
	if c.ProductID == in.ProductID && c.Schedule.AmountKopecks == in.Amount && c.Schedule.TermMonths == in.Term {
		rec.Action = "APPROVE"
	}
	rec.CandidateID = c.ID
	rec.Reasons = []string{"Вариант прошёл базовую и стрессовую проверку денежного потока. Условия соответствуют ограничениям клиента в заявке."}
	switch in.Preferences.Priority {
	case "LOW_PAYMENT":
		rec.Reasons = append(rec.Reasons, "У варианта минимальный ежемесячный платёж среди актуальных расчётных вариантов, покрывающих нужную сумму.")
	case "LOW_TOTAL_COST":
		rec.Reasons = append(rec.Reasons, "У варианта минимальная общая сумма к возврату среди актуальных расчётных вариантов, покрывающих нужную сумму.")
	}
	if in.Result.Risk.Grade == "A" || in.Result.Risk.Grade == "B" {
		rec.Reasons = append(rec.Reasons, fmt.Sprintf("Категория риска %s допускает расчёт предложения по действующим правилам.", in.Result.Risk.Grade))
	}
	if coverage, err := assessment.PurchaseCoverageFor(c.Schedule.AmountKopecks, in.Preferences.PurchaseNeed); err == nil {
		rec.Reasons = append(rec.Reasons, fmt.Sprintf("По подтверждённой закупке: дефицит обязательных расходов сейчас — %s руб.; дефицит всей закупки — %s руб. Собственные средства учтены один раз.", money(coverage.FirstGapKopecks), money(coverage.TotalGapKopecks)))
	}
	if c.Schedule.AmountKopecks < in.Amount {
		rec.Reasons = append(rec.Reasons, "Сумма ниже запрошенной, но покрывает минимум, указанный клиентом.")
	}
	return rec
}

func issueMessages(issues []assessment.Issue) []string {
	var reasons []string
	for _, issue := range issues {
		if issue.Message != "" && !slices.Contains(reasons, issue.Message) {
			reasons = append(reasons, issue.Message)
			if len(reasons) == 4 {
				break
			}
		}
	}
	return reasons
}
