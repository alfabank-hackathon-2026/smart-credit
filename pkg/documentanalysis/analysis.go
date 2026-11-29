// Package documentanalysis performs bounded formal checks on known statement profiles.
// Its output describes evidence; it never changes application or approval state.
package documentanalysis

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis/statement"
)

const (
	ProfileVersion   = "document-fields-qwen-v3"
	maxLines         = 65000
	statePartial     = "partial"
	stateNeedsReview = "needs_review"
	statusUnknown    = "unknown"
	accountKey       = "account"
)

const (
	stateReady      = "ready"
	ownerKey        = "owner"
	innKey          = "inn"
	periodFromKey   = "period_from"
	periodToKey     = "period_to"
	currencyKey     = "currency"
	openingKey      = "opening"
	creditsKey      = "credits"
	debitsKey       = "debits"
	closingKey      = "closing"
	currencyLabel   = "Валюта"
	currencyRUB     = "RUB"
	debitDirection  = "debit"
	creditDirection = "credit"
	numberKey       = "number"
)

type (
	Input struct{ DocumentType, ContentType, CompanyINN, PeriodFrom, PeriodTo, ScratchDir string }
	Field struct {
		Key    string `json:"key"`
		Label  string `json:"label"`
		Value  string `json:"value"`
		Source string `json:"source"`
		Raw    string `json:"raw,omitempty"`
	}
)

type Check struct {
	Code    string `json:"code"`
	Label   string `json:"label"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Source  string `json:"source,omitempty"`
}
type Report struct {
	// OpenText opens the complete temporary transcript during the current analysis job.
	OpenText        func() (io.ReadCloser, error) `json:"-"`
	PaymentEvidence *PaymentEvidence              `json:"payment_evidence,omitempty"`
	ExtractedText   string                        `json:"extracted_text,omitempty"`
	State           string                        `json:"state"`
	Format          string                        `json:"format,omitempty"`
	Fields          []Field                       `json:"fields"`
	Checks          []Check                       `json:"checks"`
}

func Analyze(content []byte, in Input) Report {
	r := Report{State: stateReady, Fields: []Field{}, Checks: []Check{}}
	if strings.TrimPrefix(in.DocumentType, "DOCUMENT_TYPE_") != "BANK_STATEMENT" {
		r.unknown("profile", "Тип документа", "Для этого типа документа автоматическая проверка пока недоступна.")
		return r
	}
	if len(content) > statement.MaxFileSize || bytes.Count(content, []byte{'\n'}) >= maxLines {
		r.unknown("limit", "Размер документа", "Документ превышает лимит автоматической обработки.")
		return r
	}
	if in.ContentType != "" {
		media, _, err := mime.ParseMediaType(in.ContentType)
		if err != nil || (media != plainMedia && media != csvMedia && media != "application/octet-stream") {
			r.unknown("profile", "Формат документа", "Для этого формата требуется просмотр оригинала.")
			return r
		}
	}
	if len(content) == 0 || !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
		r.unknown("profile", "Формат документа", "Для этого файла требуется просмотр оригинала. Автоматически поддерживаются текстовые выписки в UTF-8.")
		return r
	}
	text := strings.ReplaceAll(strings.TrimPrefix(string(content), "\ufeff"), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	for i, s := range lines {
		if len(s) > 8192 || strings.ContainsRune(s, '\r') {
			r.unknown("limit", "Структура файла", "Строка выходит за пределы поддерживаемого формата.")
			return r
		}
		lines[i] = strings.TrimSpace(s)
	}
	first := strings.TrimSpace(text)
	first, _, _ = strings.Cut(first, "\n")
	switch strings.TrimSpace(first) {
	case "ДЕМОНСТРАЦИОННАЯ ВЫПИСКА ПО СЧЁТУ":
		r.demo(content, lines, in)
	case "1CClientBankExchange":
		r.oneC(lines, in)
	default:
		r.unknown("profile", "Формат выписки", "Шаблон не распознан. Проверьте документ вручную.")
	}
	if r.Format != "" && r.State == stateNeedsReview {
		for _, required := range []struct{ code, label string }{{ownerKey, "Принадлежность счёта"}, {"period", "Период документа"}, {"totals", "Остатки и операции"}} {
			found := false
			for _, check := range r.Checks {
				if check.Code == required.code {
					found = true
					break
				}
			}
			if !found {
				r.add(required.code, required.label, "unknown", "Проверку нельзя завершить по прочитанным данным.", "")
			}
		}
	}
	return r
}

func (r *Report) add(code, label, status, message, source string) {
	r.Checks = append(r.Checks, Check{Code: code, Label: label, Status: status, Message: message, Source: source})
	if status == "issue" {
		r.State = stateNeedsReview
	} else if status == "unknown" && r.State == stateReady {
		r.State = "partial"
	}
}

func (r *Report) unknown(code, label, msg string) {
	r.add(code, label, statusUnknown, msg, "")
	r.State = stateNeedsReview
}

type entry struct {
	text string
	line int
}

func (e entry) source() string {
	if e.line == 0 {
		return ""
	}
	return fmt.Sprintf("Строка %d", e.line)
}

func (r *Report) field(k, label, value string, e entry) {
	if e.line > 0 {
		r.Fields = append(r.Fields, Field{Key: k, Label: label, Value: value, Raw: e.text, Source: e.source()})
	}
}

func (r *Report) period(in Input, from, to string, at entry) {
	if in.PeriodFrom == "" || in.PeriodTo == "" {
		r.add("period", "Период документа", "unknown", "При загрузке не указан период для сверки.", at.source())
		return
	}
	if from > in.PeriodFrom || to < in.PeriodTo {
		r.add("period", "Период документа", "issue", "Выписка не покрывает весь период, указанный при загрузке.", at.source())
		return
	}
	r.add("period", "Период документа", "passed", "Выписка покрывает период, указанный при загрузке.", at.source())
}

func (r *Report) demo(data []byte, lines []string, in Input) {
	r.Format = statement.FormatDemoTXTV1
	result, err := statement.Inspect(data)
	if err != nil {
		var pe *statement.ParseError
		if errors.As(err, &pe) {
			where := (entry{line: pe.Line}).source()
			if pe.Code != statement.InconsistentTotals {
				r.add("structure", "Поля выписки", "issue", "Формат, дата, валюта или сумма не соответствуют профилю демо-выписки.", where)
				return
			}
		} else {
			r.unknown("profile", "Формат", "Не удалось проверить структуру выписки.")
			return
		}
	}
	var ledger paymentLedger
	for _, op := range result.Operations {
		ledger.add(PaymentRow{
			Number: op.ID, Date: op.Date.Format(time.DateOnly), Direction: strings.ToLower(string(op.Direction)),
			Amount: moneyText(op.AmountKopecks), Counterparty: op.Counterparty, Purpose: op.Purpose, Line: op.Line, EndLine: op.EndLine,
		}, "", "", "")
	}
	r.PaymentEvidence = ledger.evidence()
	entries := map[string]entry{}
	active := false
	for i, s := range lines {
		if strings.HasPrefix(s, "Тип документа:") {
			active = true
		}
		if s == "ОПЕРАЦИИ" {
			break
		}
		if k, v, ok := strings.Cut(s, ": "); active && ok {
			entries[k] = entry{v, i + 1}
		}
	}
	from, to := result.PeriodStart.Format(time.DateOnly), result.PeriodEnd.Format(time.DateOnly)
	for _, f := range []struct{ key, label, value string }{
		{ownerKey, "Владелец счёта", result.AccountOwner},
		{accountKey, "Идентификатор счёта", result.AccountID},
		{periodFromKey, "Начало периода", from},
		{periodToKey, "Конец периода", to},
		{currencyKey, currencyLabel, result.Currency},
		{openingKey, "Входящий остаток", moneyText(result.OpeningBalanceKopecks)},
		{creditsKey, "Всего поступлений", moneyText(result.TotalCreditsKopecks)},
		{debitsKey, "Всего списаний", moneyText(result.TotalDebitsKopecks)},
		{closingKey, "Исходящий остаток", moneyText(result.ClosingBalanceKopecks)},
	} {
		r.field(f.key, f.label, f.value, entries[f.label])
	}
	r.add("profile", "Тип выписки", "passed", "Прочитана структурированная демо-выписка.", entries["Тип документа"].source())
	if err == nil {
		r.add("totals", "Остатки и операции", "passed", fmt.Sprintf("Проверены операции (%d), обороты и конечный остаток.", len(result.Operations)), entries["Исходящий остаток"].source())
	} else {
		var credits, debits int64
		for _, op := range result.Operations {
			if op.Direction == statement.Credit {
				credits += op.AmountKopecks
			} else {
				debits += op.AmountKopecks
			}
		}
		message := "Входящий остаток с учётом оборотов расходится с исходящим остатком."
		source := entries["Исходящий остаток"].source()
		if credits != result.TotalCreditsKopecks || debits != result.TotalDebitsKopecks {
			message = fmt.Sprintf("По операциям поступления %s ₽ и списания %s ₽. В итогах выписки указаны %s ₽ и %s ₽ соответственно.", moneyText(credits), moneyText(debits), moneyText(result.TotalCreditsKopecks), moneyText(result.TotalDebitsKopecks))
			source = entries["Всего поступлений"].source() + ", " + entries["Всего списаний"].source()
		}
		r.add("totals", "Остатки и операции", "issue", message, source)
	}
	r.period(in, from, to, entries["Начало периода"])
	r.add(ownerKey, "Принадлежность счёта", "unknown", "В демо-выписке нет ИНН владельца. Принадлежность счёта компании требует подтверждения.", entries["Владелец счёта"].source())
}

func moneyText(v int64) string {
	if v < 0 {
		return "-" + moneyText(-v)
	}
	return fmt.Sprintf("%d.%02d", v/100, v%100)
}
