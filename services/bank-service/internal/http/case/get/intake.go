package gethandler

import (
	"strings"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

// IntakeFields projects a partial application without manufacturing missing money or a term.
func IntakeFields(f *commonpb.ApplicationForm, c *commonpb.CompanySnapshot) *common.ApplicationFormPatch {
	p := &common.ApplicationFormPatch{}
	if c != nil {
		company := toCompanyV2(c)
		p.Company = &company
	}
	if a := f.GetAmount(); a != nil {
		p.Amount = &common.Money{AmountKopecks: a.AmountKopecks, Currency: common.MoneyCurrency(a.Currency)}
	}
	if n := f.GetTermMonths(); n > 0 {
		months := int(n)
		p.TermMonths = &months
	}
	if f.GetPurpose() != commonpb.PurposeTag_PURPOSE_TAG_UNSPECIFIED {
		purpose := common.PurposeTag(strings.TrimPrefix(f.Purpose.String(), "PURPOSE_TAG_"))
		p.Purpose = &purpose
	}
	if s := f.GetPurposeDescription(); s != "" {
		p.PurposeDescription = &s
	}
	p.CreditRequest = toCreditRequest(f.GetCreditRequest())
	if *p == (common.ApplicationFormPatch{}) {
		return nil
	}
	return p
}
