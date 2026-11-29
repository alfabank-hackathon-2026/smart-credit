package origination

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
)

// Merge only the bank's requested financial fact. Other financial facts and
// borrower preferences remain intact, including facts hidden from the agent.
func mergeFinancialAnswer(s *assessment.Submission, path string, raw json.RawMessage) error {
	key, ok := strings.CutPrefix(path, "financials.")
	if !ok {
		return invalidItem
	}
	if s.Financials == nil {
		s.Financials = &assessment.FinancialInput{Currency: "RUB"}
	}
	f := s.Financials
	switch key {
	case "initial_cash_kopecks":
		if json.Unmarshal(raw, &f.InitialCashKopecks) != nil {
			return invalidItem
		}
	case "largest_customer_share_bps":
		if json.Unmarshal(raw, &f.LargestCustomerShareBPS) != nil {
			return invalidItem
		}
	case "debt_schedule_known":
		if json.Unmarshal(raw, &f.DebtScheduleKnown) != nil {
			return invalidItem
		}
	default:
		parts := strings.Split(key, ".")
		switch {
		case len(parts) == 2 && parts[0] == "debt_schedule":
			if _, err := time.Parse("2006-01", parts[1]); err != nil {
				return invalidItem
			}
			var payments []assessment.DebtPayment
			if json.Unmarshal(raw, &payments) != nil {
				return invalidItem
			}
			f.DebtPayments = payments
			f.DebtScheduleThrough = parts[1]
		case len(parts) == 3 && parts[0] == "months":
			if _, err := time.Parse("2006-01", parts[1]); err != nil {
				return invalidItem
			}
			index := -1
			for i, m := range f.Months {
				if m.Period == parts[1] {
					index = i
					break
				}
			}
			if index < 0 {
				f.Months = append(f.Months, assessment.Month{Period: parts[1]})
				index = len(f.Months) - 1
			}
			encoded, _ := json.Marshal(f.Months[index])
			fields := map[string]json.RawMessage{}
			if json.Unmarshal(encoded, &fields) != nil {
				return invalidItem
			}
			// FinancialAnswerPresent below rejects keys outside published components.
			fields[parts[2]] = raw
			encoded, _ = json.Marshal(fields)
			if json.Unmarshal(encoded, &f.Months[index]) != nil {
				return invalidItem
			}
		default:
			return invalidItem
		}
	}
	if !assessment.FinancialAnswerPresent(f, key) {
		return invalidItem
	}
	return nil
}
