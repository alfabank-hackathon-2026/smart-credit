package assessment

import (
	"fmt"
	"reflect"
	"strings"
	"time"
)

const FinancialReplyPrefix = "assessment_input:"

type FinancialQuestion struct{ Path, Label string }

type monthComponent struct {
	key, label string
	value      func(*Month) **int64
}

var monthlyComponents = []monthComponent{
	{"operating_receipts_kopecks", "Поступления от клиентов", func(m *Month) **int64 { return &m.Receipts }},
	{"variable_costs_kopecks", "Переменные расходы", func(m *Month) **int64 { return &m.VariableCosts }},
	{"fixed_costs_kopecks", "Постоянные расходы", func(m *Month) **int64 { return &m.FixedCosts }},
	{"taxes_kopecks", "Налоги", func(m *Month) **int64 { return &m.Taxes }},
	{"maintenance_capex_kopecks", "Поддерживающие капзатраты", func(m *Month) **int64 { return &m.Maintenance }},
	{"owner_drawings_kopecks", "Изъятия собственника", func(m *Month) **int64 { return &m.OwnerDrawings }},
}

// FinancialAnswerPresent checks a single published question. A known zero is a valid answer.
func FinancialAnswerPresent(f *FinancialInput, path string) bool {
	if f == nil {
		return false
	}
	switch path {
	case "debt_schedule_known":
		return f.DebtScheduleKnown != nil && *f.DebtScheduleKnown
	case "initial_cash_kopecks":
		return f.InitialCashKopecks != nil && *f.InitialCashKopecks >= 0 && *f.InitialCashKopecks <= maxComponent
	case "largest_customer_share_bps":
		return f.LargestCustomerShareBPS != nil && *f.LargestCustomerShareBPS >= 0 && *f.LargestCustomerShareBPS <= 10000
	}
	parts := strings.Split(path, ".")
	if len(parts) == 2 && parts[0] == "debt_schedule" {
		_, err := time.Parse("2006-01", f.DebtScheduleThrough)
		return err == nil && f.DebtScheduleThrough >= parts[1]
	}
	if len(parts) != 3 || parts[0] != "months" {
		return false
	}
	for _, row := range f.Months {
		if row.Period != parts[1] {
			continue
		}
		for _, c := range monthlyComponents {
			v := *c.value(&row)
			if c.key == parts[2] && v != nil && *v >= 0 && *v <= maxComponent {
				return true
			}
		}
	}
	return false
}

func FinancialQuestions(in Input) []FinancialQuestion {
	f, ok := combinedFinancials(in)
	if !ok || f == nil {
		return nil
	}
	// Without a transaction history the document plan requests coverage first.
	// An uploaded statement without structured data requires analyst review.
	hasHistory := false
	for _, m := range f.Months {
		for _, c := range monthlyComponents {
			if *c.value(&m) != nil {
				hasHistory = true
				break
			}
		}
		if hasHistory {
			break
		}
	}
	if !hasHistory {
		return nil
	}
	var questions []FinancialQuestion
	add := func(path, label string) {
		if !FinancialAnswerPresent(f, path) {
			questions = append(questions, FinancialQuestion{path, label})
		}
	}
	if f.InitialCashKopecks == nil {
		add("initial_cash_kopecks", "Доступный денежный резерв")
	}
	if f.LargestCustomerShareBPS == nil {
		add("largest_customer_share_bps", "Доля поступлений от крупнейшего клиента")
	}
	through := periodStart(in.AsOf).AddDate(1, forecastHorizon(in), 0).Format("2006-01")
	add("debt_schedule_known", "Известен ли график действующих долгов")
	add("debt_schedule."+through, "График действующих долгов по "+through)
	rows := map[string]Month{}
	for _, row := range f.Months {
		rows[row.Period] = row
	}
	for i := 0; i < 12; i++ {
		period := periodStart(in.AsOf).AddDate(0, i, 0).Format("2006-01")
		row := rows[period]
		for _, c := range monthlyComponents {
			if *c.value(&row) != nil {
				continue
			}
			add("months."+period+"."+c.key, fmt.Sprintf("%s за %s", c.label, period))
		}
	}
	return questions
}

func supplement[T comparable](dst **T, v *T) bool {
	if v == nil {
		return true
	}
	if *dst != nil {
		return **dst == *v
	}
	*dst = v
	return true
}

func combinedFinancials(in Input) (*FinancialInput, bool) {
	source, reply := in.Sources.Financials, in.Submission.Financials
	if source == nil {
		return reply, true
	}
	if reply == nil {
		return source, true
	}
	out := *source
	if source.Currency != reply.Currency || !validProvenance(source.Provenance, in.AsOf) || !validProvenance(reply.Provenance, in.AsOf) {
		return nil, false
	}
	if !supplement(&out.InitialCashKopecks, reply.InitialCashKopecks) || !supplement(&out.LargestCustomerShareBPS, reply.LargestCustomerShareBPS) {
		return nil, false
	}
	out.Months = append([]Month(nil), source.Months...)
	index := map[string]int{}
	for i, m := range out.Months {
		if !validProvenance(m.Provenance, in.AsOf) {
			return nil, false
		}
		index[m.Period] = i
	}
	seen := map[string]bool{}
	changed := out.InitialCashKopecks != source.InitialCashKopecks || out.LargestCustomerShareBPS != source.LargestCustomerShareBPS
	for _, row := range reply.Months {
		if seen[row.Period] || !validProvenance(row.Provenance, in.AsOf) {
			return nil, false
		}
		seen[row.Period] = true
		i, exists := index[row.Period]
		if !exists {
			out.Months = append(out.Months, row)
			changed = true
			continue
		}
		dst := &out.Months[i]
		for _, c := range monthlyComponents {
			slot := c.value(dst)
			old := *slot
			if !supplement(slot, *c.value(&row)) {
				return nil, false
			}
			if old != *slot {
				dst.Provenance = row.Provenance
				dst.Provenance.IsMock = row.Provenance.IsMock || source.Months[i].Provenance.IsMock
				changed = true
			}
		}
	}
	debtChanged, ok := supplementDebtSchedule(&out, source, reply)
	if !ok {
		return nil, false
	}
	changed = changed || debtChanged

	if reply.BalanceSheet != nil {
		if out.BalanceSheet != nil {
			a, b := *out.BalanceSheet, *reply.BalanceSheet
			a.Provenance = b.Provenance
			if a != b {
				return nil, false
			}
		} else {
			out.BalanceSheet = reply.BalanceSheet
			changed = true
		}
	}
	if changed {
		out.Provenance = reply.Provenance
		out.Provenance.IsMock = source.Provenance.IsMock || reply.Provenance.IsMock
	}
	return &out, true
}

func supplementDebtSchedule(out, source, reply *FinancialInput) (bool, bool) {
	if reply.DebtScheduleKnown != nil || reply.DebtScheduleThrough != "" || len(reply.DebtPayments) > 0 {
		if source.DebtScheduleKnown != nil && *source.DebtScheduleKnown && reply.DebtScheduleKnown != nil && !*reply.DebtScheduleKnown {
			return false, false
		}
		if reply.DebtScheduleKnown != nil {
			out.DebtScheduleKnown = reply.DebtScheduleKnown
		}
		out.DebtScheduleThrough = max(source.DebtScheduleThrough, reply.DebtScheduleThrough)
		out.DebtPayments = append([]DebtPayment(nil), source.DebtPayments...)
		known := map[[2]string]int64{}
		for _, p := range source.DebtPayments {
			known[[2]string{p.ObligationID, p.Period}] = p.AmountKopecks
		}
		for _, p := range reply.DebtPayments {
			if amount, ok := known[[2]string{p.ObligationID, p.Period}]; ok {
				if amount != p.AmountKopecks {
					return false, false
				}
				continue
			}
			if source.DebtScheduleKnown != nil && *source.DebtScheduleKnown && p.Period <= source.DebtScheduleThrough {
				return false, false
			}
			out.DebtPayments = append(out.DebtPayments, p)
		}
		changed := !reflect.DeepEqual(out.DebtScheduleKnown, source.DebtScheduleKnown) || out.DebtScheduleThrough != source.DebtScheduleThrough || len(out.DebtPayments) != len(source.DebtPayments)
		return changed, true
	}
	return false, true
}
