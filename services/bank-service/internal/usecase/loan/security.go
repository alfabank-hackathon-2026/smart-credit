package loan

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func (u *UseCase) Review(ctx context.Context, in SecurityReview) (Result, error) {
	if in.ActorID == uuid.Nil {
		return Result{}, &domain.Error{Code: "FORBIDDEN", Message: "Требуется сотрудник банка", Status: 403}
	}
	if in.Key == uuid.Nil || in.Expected < 1 {
		return Result{}, domain.Invalid("INVALID_COMMAND", "Ключ и версия обязательны")
	}
	if in.Status != domain.StatusVerified && in.Status != domain.StatusRejected || utf8.RuneCountInString(in.Reason) > 500 || in.Status == domain.StatusRejected && strings.TrimSpace(in.Reason) == "" {
		return Result{}, domain.Invalid("INVALID_SECURITY_REVIEW", "Укажите статус и публичную причину отказа до 500 символов")
	}
	raw, e := json.Marshal(struct {
		ID             uuid.UUID
		Status, Reason string
	}{in.SecurityID, in.Status, in.Reason})
	if e != nil {
		return Result{}, e
	}
	hash := sha256.Sum256(raw)
	var result Result
	e = u.transactions.WithinTransaction(ctx, func(ctx context.Context) error {
		c, err := u.repository.LoadSecurityCase(ctx, in.ApplicationID)
		if err != nil {
			return err
		}
		index := -1
		for k, s := range c.Securities {
			if s.ID == in.SecurityID {
				index = k
			}
		}
		if index < 0 {
			return domain.NotFound()
		}
		operation := "SECURITY:" + in.SecurityID.String()
		body, v, err := u.repository.Replay(ctx, c.OrgID, c.ID, operation, in.Key, hash[:])
		if err != nil {
			return err
		}
		if body != nil {
			result = Result{Body: body, Version: v}
			return nil
		}
		if c.Version != in.Expected {
			return domain.Conflict("Версия банковского дела изменилась")
		}
		item := c.Securities[index]
		if item.Status != domain.StatusPending {
			return domain.Conflict("Обеспечение уже проверено; изменение сведений требует повторной проверки")
		}
		if in.Status == domain.StatusVerified {
			required := "GUARANTEE_AGREEMENT"
			if item.Kind == "COLLATERAL" {
				required = "COLLATERAL_DOCUMENT"
			}
			found := false
			for _, id := range item.DocumentIDs {
				kind, ok := c.Documents[id]
				if !ok {
					return domain.NotFound()
				}
				if kind == required {
					found = true
				}
			}
			if !found {
				return domain.Invalid("SECURITY_DOCUMENT_REQUIRED", "Отсутствует документ требуемого вида обеспечения")
			}
		}
		item.Status = in.Status
		item.PublicReason = nil
		if in.Reason != "" {
			item.PublicReason = &in.Reason
		}
		c.Version++
		c.Securities[index] = item
		if err = u.repository.StoreSecurityReview(ctx, c, item, in.ActorID, in.Key.String()); err != nil {
			return err
		}
		body, err = json.Marshal(item)
		if err != nil {
			return err
		}
		result = Result{Body: body, Version: c.Version}
		return u.repository.Remember(ctx, c.OrgID, c.ID, operation, in.Key, hash[:], body, c.Version)
	})
	return result, e
}
