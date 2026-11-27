package assessment

import (
	"errors"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

// PurchaseNeed is client-confirmed scope, never inferred from a conversation.
// It travels with the versioned application assessment input.
type PurchaseNeed struct {
	TotalKopecks       int64  `json:"total_kopecks"`
	RequiredNowKopecks *int64 `json:"required_now_kopecks,omitempty"`
	OwnFundsKopecks    *int64 `json:"own_funds_kopecks,omitempty"`
	Mode               string `json:"mode,omitempty"`
	Confirmed          bool   `json:"confirmed"`
}

type PurchaseCoverage struct {
	OfferAmountKopecks int64  `json:"offer_amount_kopecks"`
	FirstGapKopecks    int64  `json:"first_gap_kopecks"`
	TotalGapKopecks    int64  `json:"total_gap_kopecks"`
	Action             string `json:"action"`
}

func ValidatePurchaseNeed(n *PurchaseNeed) error {
	if n == nil {
		return nil
	}
	if n.TotalKopecks <= 0 || n.TotalKopecks > creditcalc.MaxMoney ||
		n.RequiredNowKopecks != nil && (*n.RequiredNowKopecks <= 0 || *n.RequiredNowKopecks > n.TotalKopecks) ||
		n.OwnFundsKopecks != nil && (*n.OwnFundsKopecks < 0 || *n.OwnFundsKopecks > n.TotalKopecks) ||
		n.Mode != "" && n.Mode != "STAGED" && n.Mode != "ALL_NOW" ||
		n.Mode == "ALL_NOW" && n.RequiredNowKopecks != nil && *n.RequiredNowKopecks != n.TotalKopecks ||
		n.Mode == "STAGED" && n.RequiredNowKopecks != nil && *n.RequiredNowKopecks >= n.TotalKopecks {
		return errors.New("INVALID_PURCHASE_NEED")
	}
	if n.Confirmed && (n.Mode == "" || n.RequiredNowKopecks == nil || n.OwnFundsKopecks == nil) {
		return errors.New("PURCHASE_NEED_UNCONFIRMED")
	}
	return nil
}

// UsefulMinimum keeps an unconfirmed purchase from granting consent to reduce
// a loan. Callers may still calculate the original requested bank terms.
func UsefulMinimum(requested int64, p Preferences) (int64, error) {
	minimum := requested
	if p.MinimumUsefulAmountKopecks != nil {
		minimum = *p.MinimumUsefulAmountKopecks
	}
	if p.PurchaseNeed == nil {
		return minimum, nil
	}
	n := p.PurchaseNeed
	if err := ValidatePurchaseNeed(n); err != nil {
		return requested, err
	}
	if !n.Confirmed {
		return requested, errors.New("PURCHASE_NEED_UNCONFIRMED")
	}
	purchaseMinimum := max(int64(0), *n.RequiredNowKopecks-*n.OwnFundsKopecks)
	if p.MinimumUsefulAmountKopecks == nil {
		return purchaseMinimum, nil
	}
	return max(minimum, purchaseMinimum), nil
}

func PurchaseCoverageFor(offer int64, n *PurchaseNeed) (PurchaseCoverage, error) {
	if offer <= 0 || offer > creditcalc.MaxMoney {
		return PurchaseCoverage{}, errors.New("INVALID_PURCHASE_BUDGET")
	}
	if err := ValidatePurchaseNeed(n); err != nil {
		return PurchaseCoverage{}, err
	}
	if n == nil || !n.Confirmed {
		return PurchaseCoverage{}, errors.New("PURCHASE_NEED_UNCONFIRMED")
	}
	funding := offer + *n.OwnFundsKopecks
	c := PurchaseCoverage{OfferAmountKopecks: offer, FirstGapKopecks: max(int64(0), *n.RequiredNowKopecks-funding), TotalGapKopecks: max(int64(0), n.TotalKopecks-funding)}
	switch {
	case c.TotalGapKopecks == 0:
		c.Action = "COVERS_TOTAL"
	case c.FirstGapKopecks == 0:
		c.Action = "FUND_FIRST_STAGE"
	default:
		c.Action = "DISCUSS_GAP"
	}
	return c, nil
}
