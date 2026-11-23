package assessment

import (
	"slices"
	"time"
)

const (
	conclusionClear     = "CLEAR"
	conclusionBlock     = "BLOCK"
	sourceRegistry      = "REGISTRY"
	sourceCreditHistory = "CREDIT_HISTORY"
	sourceBankruptcy    = "BANKRUPTCY"
	sourceArbitration   = "ARBITRATION"
	sourceEnforcement   = "ENFORCEMENT"
	roleBorrower        = "BORROWER"
	matchExact          = "EXACT"
)

func Checks(in Input) CheckResult {
	r := CheckResult{Conclusion: conclusionClear, Codes: []string{}, Sources: in.Sources.Checks, RegistrationDateIsActivityProxy: true}
	mark := func(conclusion, code string) {
		if !slices.Contains(r.Codes, code) {
			r.Codes = append(r.Codes, code)
		}
		if r.Conclusion != conclusionBlock {
			r.Conclusion = conclusion
		}
	}
	if in.Sources.SchemaVersion != 1 || in.Sources.INN != in.INN {
		mark("REVIEW", "SOURCE_IDENTITY_MISMATCH")
		return r
	}
	trusted := checkSources(in, mark)
	checkRegistryAndCredit(in, trusted, mark)
	return r
}

func checkSources(in Input, mark func(string, string)) map[string]bool {
	seen := map[string]bool{}
	trusted := map[string]bool{}
	required := map[string]bool{sourceRegistry: false, sourceCreditHistory: false, sourceBankruptcy: false, sourceArbitration: false, sourceEnforcement: false}
	for _, s := range in.Sources.Checks {
		if s.ID == "" || seen[s.ID] || s.SubjectID == "" || !validProvenance(s.Provenance, in.AsOf) {
			mark("REVIEW", "INVALID_SOURCE")
			continue
		}
		seen[s.ID] = true
		if s.Role == roleBorrower && s.SubjectID == in.INN {
			if _, ok := required[s.Kind]; ok {
				required[s.Kind] = true
			}
		}
		if !validSubjectRole(s.Role) {
			mark("REVIEW", "INVALID_SUBJECT_ROLE")
			continue
		}
		if !s.ValidUntil.After(in.AsOf) || s.Status == "STALE" {
			mark("REVIEW", "SOURCE_STALE")
			continue
		}
		if s.Status == "AMBIGUOUS" || s.Match == "AMBIGUOUS" {
			mark("REVIEW", "SUBJECT_MATCH_AMBIGUOUS")
			continue
		}
		if s.Status == "NOT_FOUND" && slices.Contains([]string{sourceBankruptcy, sourceArbitration, sourceEnforcement}, s.Kind) && s.Match == matchExact {
			continue
		}
		if s.Status != "SUCCESS" || s.Match != matchExact || !validCheckConclusion(s.Conclusion) {
			mark("REVIEW", "SOURCE_UNAVAILABLE")
			continue
		}
		if s.Role == roleBorrower && s.SubjectID != in.INN {
			mark("REVIEW", "SOURCE_IDENTITY_MISMATCH")
			continue
		}
		if s.Role == roleBorrower {
			trusted[s.Kind] = true
		}
		if s.Conclusion == conclusionBlock && s.Role == roleBorrower {
			mark(conclusionBlock, s.Kind+"_BLOCK")
		} else if s.Conclusion != conclusionClear {
			mark("REVIEW", "RELATED_OR_SOURCE_REVIEW")
		}
	}
	for _, kind := range []string{sourceRegistry, sourceCreditHistory, sourceBankruptcy, sourceArbitration, sourceEnforcement} {
		if !required[kind] {
			mark("REVIEW", kind+"_MISSING")
		}
	}
	return trusted
}

func checkRegistryAndCredit(in Input, trusted map[string]bool, mark func(string, string)) {
	if trusted[sourceRegistry] {
		registered, err := time.Parse(time.DateOnly, in.Sources.RegisteredAt)
		if err != nil || registered.After(in.AsOf) {
			mark("REVIEW", "REGISTRATION_UNKNOWN")
		} else if registered.AddDate(1, 0, 0).After(in.AsOf) {
			mark(conclusionBlock, "ACTIVITY_UNDER_12_MONTHS")
		}
		if in.Sources.CompanyStatus == "LIQUIDATED" || in.Sources.CompanyStatus == "LIQUIDATING" {
			mark(conclusionBlock, "COMPANY_LIQUIDATION")
		} else if in.Sources.CompanyStatus != "ACTIVE" {
			mark("REVIEW", "COMPANY_STATUS_UNKNOWN")
		}
	}
	c := in.Sources.Credit
	start := periodStart(in.AsOf)
	end := start.AddDate(1, 0, -1)
	validCredit := trusted[sourceCreditHistory] && c.HistoricalMaxDPD != nil && c.CurrentDPD != nil && c.OverdueEpisodes != nil && c.TotalDebtKopecks != nil && c.PeriodFrom == start.Format(time.DateOnly) && c.PeriodTo == end.Format(time.DateOnly)
	if !validCredit {
		mark("REVIEW", "CREDIT_HISTORY_INCOMPLETE")
	} else {
		if *c.HistoricalMaxDPD < 0 || *c.CurrentDPD < 0 || *c.OverdueEpisodes < 0 || *c.TotalDebtKopecks < 0 || (*c.HistoricalMaxDPD == 0) != (*c.OverdueEpisodes == 0) {
			mark("REVIEW", "CREDIT_HISTORY_CONFLICT")
			return
		}
		// Historical and current DPD are distinct. The current month is not silently
		// folded into the last 12 completed months.
		if *c.HistoricalMaxDPD >= 90 {
			mark(conclusionBlock, "HISTORICAL_DPD_90_12M")
		}
		if *c.CurrentDPD > 0 {
			mark("REVIEW", "CURRENT_OVERDUE")
		}
	}
}

func validCheckConclusion(conclusion string) bool {
	switch conclusion {
	case conclusionClear, "REVIEW", conclusionBlock:
		return true
	default:
		return false
	}
}

func validSubjectRole(role string) bool {
	switch role {
	case roleBorrower, "DIRECTOR", "OWNER":
		return true
	default:
		return false
	}
}
