package assistance

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type Usecase struct{ store Store }

const maxNeedTermMonths = 120

func New(store Store) *Usecase { return &Usecase{store: store} }

func (u *Usecase) CreateNeed(ctx context.Context, cmd model.AssistanceCommand, input api.CreateNeed) (api.Need, error) {
	if issue := validateNeed(input); issue != "" {
		return api.Need{}, fmt.Errorf("%w: %s", domain.ErrInvalidNeed, issue)
	}
	return u.store.CreateNeed(ctx, cmd, input)
}

func (u *Usecase) Request(ctx context.Context, cmd model.AssistanceCommand, input model.AssistanceRequest) (api.Assistance, error) {
	if !validRequest(input) {
		return api.Assistance{}, domain.ErrInvalidAssistanceRequest
	}
	return u.store.Request(ctx, cmd, input)
}

func (u *Usecase) Get(ctx context.Context, org, id uuid.UUID) (api.Assistance, error) {
	return u.store.Get(ctx, org, id)
}

func (u *Usecase) List(ctx context.Context, org uuid.UUID, application *uuid.UUID, limit *int, cursor *string) ([]api.Assistance, *string, error) {
	size := 20
	if limit != nil {
		size = *limit
	}
	if size < 1 || size > 100 || (application != nil && *application == uuid.Nil) {
		return nil, nil, domain.ErrInvalidAssistancePage
	}
	var after *uuid.UUID
	if cursor != nil {
		id, err := uuid.Parse(*cursor)
		if err != nil || id == uuid.Nil {
			return nil, nil, domain.ErrInvalidAssistancePage
		}
		after = &id
	}
	items, err := u.store.List(ctx, org, application, after, size+1)
	if err != nil {
		return nil, nil, err
	}
	if len(items) <= size {
		return items, nil, nil
	}
	next := items[size-1].AssistanceId.String()
	return items[:size], &next, nil
}

func (u *Usecase) Cancel(ctx context.Context, cmd model.AssistanceCommand, id uuid.UUID, version int64) (api.Assistance, error) {
	return u.store.Cancel(ctx, cmd, id, version)
}

func validateNeed(input api.CreateNeed) string {
	if input.Purpose != nil && !input.Purpose.Valid() {
		return "Укажите допустимую цель кредита."
	}
	if input.PurposeDescription != nil && (!utf8.ValidString(*input.PurposeDescription) || utf8.RuneCountInString(*input.PurposeDescription) > 1000 || strings.ContainsRune(*input.PurposeDescription, 0)) {
		return "Описание цели должно содержать не более 1000 символов и не должно содержать нулевые символы."
	}
	for _, amount := range []*int64{input.RequestedAmountKopecks, input.MaxPaymentKopecks, input.MinimumUsefulAmountKopecks} {
		if amount != nil && (*amount <= 0 || *amount > creditcalc.MaxMoney) {
			return "Укажите положительную сумму в допустимом диапазоне."
		}
	}
	if input.MinimumUsefulAmountKopecks != nil && input.RequestedAmountKopecks != nil && *input.MinimumUsefulAmountKopecks > *input.RequestedAmountKopecks {
		return "Минимальная сумма не может быть больше запрошенной."
	}
	if input.RequestedTermMonths != nil && (*input.RequestedTermMonths <= 0 || *input.RequestedTermMonths > maxNeedTermMonths) {
		return fmt.Sprintf("Укажите срок от 1 до %d месяцев.", maxNeedTermMonths)
	}
	return ""
}

func validRequest(input model.AssistanceRequest) bool {
	if input.ConsentVersion <= 0 {
		return false
	}
	if input.NeedID != nil || input.ExpectedNeedVersion != nil {
		return validTarget(input.NeedID, input.ExpectedNeedVersion) && input.ApplicationID == nil && input.ExpectedApplicationVersion == nil
	}
	return validTarget(input.ApplicationID, input.ExpectedApplicationVersion)
}

func validTarget(id *uuid.UUID, version *int64) bool {
	return id != nil && *id != uuid.Nil && version != nil && *version > 0
}
