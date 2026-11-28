package decide

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
)

const outcomeCounter = "COUNTER"

var (
	ErrNotFound            = errors.New("case not found")
	ErrConflict            = errors.New("case version or state conflict")
	ErrForbidden           = errors.New("case is assigned to another analyst")
	ErrIdempotencyConflict = errors.New("idempotency key belongs to a different request")
	ErrValidation          = errors.New("decision violates a business rule")
)

type Offer struct {
	CreditTerms   *domain.Terms
	ProductID     uuid.UUID
	AmountKopecks int64
	TermMonths    int
	RateBPS       int
}
type InfoRequest struct {
	Message                               string
	RequiredFields, RequiredDocumentTypes []string
	RequirementIDs                        []string
	V2                                    bool
}
type Input struct {
	CaseID, AnalystID, IdempotencyKey uuid.UUID
	ExpectedVersion                   int64
	Outcome, Comment, PublicReason    string
	Offer                             *Offer
	InfoRequest                       *InfoRequest
	ClientText                        string `json:"-"`
	RenderExplanation                 bool   `json:"-"`
	Empathetic                        bool   `json:"-"`
}
type Repository interface {
	Decide(context.Context, Input) (model.Case, error)
	PrepareDecision(context.Context, Input) (Preview, bool)
}
type TransactionManager interface {
	WithinTransaction(context.Context, func(context.Context) error) error
}
type Assistant interface {
	Empathetic(context.Context, string) (bool, error)
}
type Preview struct {
	RequestedProductName string
	OfferedProductName   string
}
type UseCase struct {
	repository   Repository
	transactions TransactionManager
	assistant    Assistant
}

func New(r Repository, t TransactionManager, assistant Assistant) *UseCase {
	return &UseCase{repository: r, transactions: t, assistant: assistant}
}

func (u *UseCase) Execute(ctx context.Context, input Input) (model.Case, error) {
	if err := Validate(input); err != nil {
		return model.Case{}, err
	}
	input.ClientText = ""
	input.Empathetic = false
	input.RenderExplanation = input.Outcome != "REQUEST_INFO"
	if input.RenderExplanation && u.assistant != nil {
		if _, ready := u.repository.PrepareDecision(ctx, input); ready {
			empathetic, err := u.assistant.Empathetic(ctx, input.Outcome)
			input.Empathetic = err == nil && empathetic && input.Outcome == domain.DecisionReject
		}
	}
	var result model.Case
	err := u.transactions.WithinTransaction(ctx, func(txCtx context.Context) error {
		var e error
		result, e = u.repository.Decide(txCtx, input)
		return e
	})
	if err != nil {
		return model.Case{}, fmt.Errorf("decide case: %w", err)
	}
	return result, nil
}

// Explanation is rendered from the outcome, public reason and the offer validated
// in the decision transaction. Model output can only affect the greeting on rejection.
func Explanation(in Input, productName string) string {
	var decision string
	switch in.Outcome {
	case domain.DecisionApprove:
		decision = "По вашей заявке принято решение об одобрении."
	case outcomeCounter:
		decision = "По вашей заявке подготовлено встречное предложение."
	case domain.DecisionReject:
		decision = "По вашей заявке принято решение об отказе."
		if in.Empathetic {
			decision = "К сожалению, по вашей заявке принято решение об отказе."
		}
	default:
		return ""
	}
	parts := []string{"Здравствуйте.", decision}
	if reason := strings.TrimSpace(in.PublicReason); reason != "" {
		if !strings.ContainsAny(reason[len(reason)-1:], ".!?") {
			reason += "."
		}
		parts = append(parts, reason)
	}
	if o := in.Offer; o != nil && productName != "" {
		parts = append(parts, fmt.Sprintf("Продукт «%s», сумма %d,%02d ₽, срок %d мес., ставка %d,%02d%%.",
			productName, o.AmountKopecks/100, o.AmountKopecks%100, o.TermMonths, o.RateBPS/100, o.RateBPS%100))
	}
	return strings.Join(parts, " ")
}

func Validate(in Input) error {
	bad := func(message string) error { return fmt.Errorf("%w: %s", ErrValidation, message) }
	if in.CaseID == uuid.Nil || in.AnalystID == uuid.Nil || in.IdempotencyKey == uuid.Nil || in.ExpectedVersion < 1 {
		return bad("invalid case, analyst, key or version")
	}
	if strings.TrimSpace(in.Comment) == "" || strings.ContainsRune(in.Comment, '\x00') || utf8.RuneCountInString(in.Comment) > 2000 {
		return bad("comment must contain 1–2000 characters")
	}
	if strings.ContainsRune(in.PublicReason, '\x00') || utf8.RuneCountInString(in.PublicReason) > 500 {
		return bad("public_reason exceeds 500 characters")
	}
	switch in.Outcome {
	case domain.DecisionApprove, outcomeCounter:
		if in.Offer == nil || in.InfoRequest != nil {
			return bad("offer is required and info_request is forbidden")
		}
		if in.Offer.ProductID == uuid.Nil || in.Offer.AmountKopecks <= 0 || in.Offer.AmountKopecks > domain.MaxMoney || in.Offer.TermMonths <= 0 || in.Offer.TermMonths > 60 || in.Offer.RateBPS < 0 || in.Offer.RateBPS > math.MaxInt32 {
			return bad("invalid offer terms")
		}
		if in.Outcome == outcomeCounter && strings.TrimSpace(in.PublicReason) == "" {
			return bad("public_reason is required")
		}
	case "REQUEST_INFO":
		if in.Offer != nil || in.InfoRequest == nil {
			return bad("info_request is required and offer is forbidden")
		}
		return validateInfoRequest(in.InfoRequest)
	case domain.DecisionReject:
		if in.Offer != nil || in.InfoRequest != nil || strings.TrimSpace(in.PublicReason) == "" {
			return bad("reject requires public_reason and forbids offer and info_request")
		}
	default:
		return bad("unknown outcome")
	}
	return nil
}

func validateInfoRequest(request *InfoRequest) error {
	bad := func(message string) error { return fmt.Errorf("%w: %s", ErrValidation, message) }
	if strings.TrimSpace(request.Message) == "" || strings.ContainsRune(request.Message, '\x00') || utf8.RuneCountInString(request.Message) > 1000 {
		return bad("info_request.message must contain 1–1000 characters")
	}
	if request.V2 {
		if len(request.RequiredFields)+len(request.RequiredDocumentTypes) != 0 || len(request.RequirementIDs) == 0 {
			return bad("requirement_ids must be nonempty and cannot be mixed with legacy fields")
		}
		return nil
	}
	if len(request.RequiredFields)+len(request.RequiredDocumentTypes) == 0 {
		return bad("info_request requires missing items")
	}
	fields := map[string]bool{}
	docs := map[string]bool{}
	for _, v := range request.RequiredFields {
		switch v {
		case "COMPANY_REVENUE_12M", "COMPANY_PROFIT_12M", "COMPANY_OBLIGATIONS", "APPLICATION_AMOUNT", "APPLICATION_TERM_MONTHS", "APPLICATION_PURPOSE":
		default:
			return bad("unknown required field")
		}
		if fields[v] {
			return bad("duplicate required field")
		}
		fields[v] = true
	}
	for _, v := range request.RequiredDocumentTypes {
		switch v {
		case "BANK_STATEMENT", "BUSINESS_PLAN", "ACCOUNTING_REPORT", "MANAGEMENT_REPORT",
			"TAX_DECLARATION_USN", "TAX_DECLARATION_3NDFL", "INCOME_LEDGER", "PATENT",
			"RECEIVABLES_PAYABLES", "GUARANTEE_AGREEMENT", "COLLATERAL_DOCUMENT":
		default:
			return bad("unknown document type")
		}
		if docs[v] {
			return bad("duplicate document type")
		}
		docs[v] = true
	}
	return nil
}
