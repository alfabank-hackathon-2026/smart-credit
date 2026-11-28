package documentanalysis

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const tableFormat = "bank-statement-table-v1"

var tableHeaders = map[string]string{
	"инн владельца": innKey, "инн владельца счета": innKey, "инн клиента": innKey,
	"расчетный счет": accountKey, "номер счета": accountKey,
	"валюта": currencyKey, "валюта счета": currencyKey,
	"начало периода": periodFromKey, "конец периода": periodToKey,
	"начальный остаток": openingKey, "входящий остаток": openingKey,
	"всего поступлений": creditsKey, "оборот по кредиту": creditsKey,
	"всего списаний": debitsKey, "оборот по дебету": debitsKey,
	"конечный остаток": closingKey, "исходящий остаток": closingKey,
	"владелец": ownerKey, "владелец счета": ownerKey, "клиент": ownerKey,
}

var tableColumns = map[string]string{
	"номер": numberKey, "номер документа": numberKey, "№ документа": numberKey,
	"дата": "date", "дата операции": "date",
	"поступление": creditDirection, "зачисление": creditDirection,
	"списание": debitDirection, "контрагент": "party",
	"счет контрагента": "account", "назначение": "purpose", "назначение платежа": "purpose",
}

func tableLabel(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s, ":"))), "ё", "е")
}

var tableAmount = regexp.MustCompile(`^-?(?:[0-9]+|[0-9]{1,3}(?: [0-9]{3})+)(?:[.,][0-9]{1,2})?$`)

func tableMoney(s string, signed bool) (int64, bool) {
	s = strings.NewReplacer("\u00a0", " ", "\u202f", " ").Replace(s)
	if !tableAmount.MatchString(s) {
		return 0, false
	}
	return exchangeMoney(strings.ReplaceAll(strings.ReplaceAll(s, " ", ""), ",", "."), signed)
}

func tableDate(s string) (string, bool) {
	if len(s) == 10 && s[4] == '-' {
		d, err := time.Parse(time.DateOnly, s)
		return d.Format(time.DateOnly), err == nil
	}
	return exchangeDate(s)
}

func tableCells(line string) []string {
	sep := "\t"
	if !strings.Contains(line, sep) {
		sep = "|"
	}
	cells := strings.Split(line, sep)
	for i, cell := range cells {
		cells[i] = strings.TrimSpace(cell)
	}
	return cells
}

func trimTablePadding(cells []string, width int) []string {
	// Spreadsheet text may indent rows and pad ragged header rows to the sheet width.
	for len(cells) > width && cells[0] == "" {
		cells = cells[1:]
	}
	for len(cells) > width && cells[len(cells)-1] == "" {
		cells = cells[:len(cells)-1]
	}
	return cells
}

func tableColumnIndex(cells []string) (map[string]int, bool) {
	index := make(map[string]int)
	for i, name := range cells {
		key := tableColumns[tableLabel(name)]
		if _, found := index[key]; key == "" || found {
			return nil, false
		}
		index[key] = i
	}
	return index, len(index) == 7
}

type statementTableHeader struct {
	fields   section
	from, to string
	sums     map[string]int64
}

func (h *statementTableHeader) parse() bool {
	f := h.fields
	inn, account := f[innKey].text, f[accountKey].text
	curr := strings.ToUpper(f[currencyKey].text)
	if !digits(inn) || (len(inn) != 10 && len(inn) != 12) || len(account) != 20 || !digits(account) ||
		(account[5:8] != "810" && account[5:8] != "643") || (curr != currencyRUB && curr != "RUR" && curr != "643" && curr != "810") {
		return false
	}
	var fromOK, toOK bool
	h.from, fromOK = tableDate(f[periodFromKey].text)
	h.to, toOK = tableDate(f[periodToKey].text)
	if !fromOK || !toOK || h.from > h.to {
		return false
	}
	h.sums = make(map[string]int64)
	for _, key := range []string{openingKey, creditsKey, debitsKey, closingKey} {
		v, ok := tableMoney(f[key].text, key == openingKey || key == closingKey)
		if !ok {
			return false
		}
		h.sums[key] = v
	}
	return true
}

type tablePayments struct {
	ledger          paymentLedger
	seen            map[string]bool
	credits, debits int64
}

func (p *tablePayments) read(cells []string, columns map[string]int, line int, header statementTableHeader) bool {
	if len(cells) != len(columns) {
		return false
	}
	value := func(key string) string { return cells[columns[key]] }
	date, validDate := tableDate(value("date"))
	number, account := value(numberKey), value("account")
	if !validDate || date < header.from || date > header.to || !digits(number) || len(number) > 24 ||
		len(account) != 20 || !digits(account) || account == header.fields[accountKey].text ||
		value("party") == "" || value("purpose") == "" {
		return false
	}
	amount := func(key string) (int64, bool) {
		if value(key) == "" {
			return 0, true
		}
		return tableMoney(value(key), false)
	}
	credit, validCredit := amount(creditDirection)
	debit, validDebit := amount(debitDirection)
	if !validCredit || !validDebit || (credit > 0) == (debit > 0) {
		return false
	}
	direction, sum, running := debitDirection, debit, &p.debits
	if credit > 0 {
		direction, sum, running = creditDirection, credit, &p.credits
	}
	// Ambiguous repeated order numbers in a direction require a human check.
	id := date + "/" + direction + "/" + number
	if p.seen[id] || *running > math.MaxInt64-sum {
		return false
	}
	p.seen[id] = true
	*running += sum
	p.ledger.add(PaymentRow{
		Number: number, Date: date, Direction: direction, Amount: moneyText(sum),
		Counterparty: value("party"), Purpose: value("purpose"), Line: line, EndLine: line,
	}, "", account, "")
	return true
}

func (h statementTableHeader) report(r *Report, payments *tablePayments, in Input) {
	f := h.fields
	for _, field := range []struct{ key, label, value string }{
		{innKey, "ИНН владельца", f[innKey].text},
		{accountKey, "Расчётный счёт", f[accountKey].text},
		{ownerKey, "Владелец счёта", f[ownerKey].text},
		{currencyKey, currencyLabel, currencyRUB},
		{periodFromKey, "Начало периода", h.from},
		{periodToKey, "Конец периода", h.to},
		{openingKey, "Начальный остаток", moneyText(h.sums[openingKey])},
		{creditsKey, "Поступления", moneyText(h.sums[creditsKey])},
		{debitsKey, "Списания", moneyText(h.sums[debitsKey])},
		{closingKey, "Конечный остаток", moneyText(h.sums[closingKey])},
	} {
		r.field(field.key, field.label, field.value, f[field.key])
	}
	r.period(in, h.from, h.to, f[periodFromKey])
	switch {
	case in.CompanyINN == "":
		r.add(ownerKey, "Принадлежность счёта", "unknown", "Для сверки нужен ИНН компании заявки.", f[innKey].source())
	case in.CompanyINN != f[innKey].text:
		r.add(ownerKey, "Принадлежность счёта", "issue", "ИНН владельца счёта отличается от ИНН компании заявки.", f[innKey].source())
	default:
		r.add(ownerKey, "Принадлежность счёта", "passed", "ИНН владельца счёта совпадает с ИНН компании заявки.", f[innKey].source())
	}
	if h.sums[openingKey]+h.sums[creditsKey]-h.sums[debitsKey] != h.sums[closingKey] {
		r.add("balance", "Конечный остаток", "issue", "Конечный остаток расходится с начальным остатком с учётом оборотов.", f[closingKey].source())
	} else {
		r.add("balance", "Конечный остаток", "passed", "Остатки согласуются с оборотами.", f[closingKey].source())
	}
	where := f[creditsKey].source() + ", " + f[debitsKey].source()
	if payments.credits != h.sums[creditsKey] || payments.debits != h.sums[debitsKey] {
		r.add("totals", "Обороты и операции", "issue", fmt.Sprintf("По строкам поступления %s ₽ и списания %s ₽. Сверьте с итогами выписки.",
			moneyText(payments.credits), moneyText(payments.debits)), where)
	} else {
		r.add("totals", "Обороты и операции", "passed", "Обороты совпадают с суммами по строкам платежей.", where)
	}
	r.PaymentEvidence = payments.ledger.evidence()
}

// analyzeTable checks a single account statement in already extracted, line-addressable text.
func analyzeTable(text string, in Input) (Report, bool) {
	if strings.TrimPrefix(in.DocumentType, "DOCUMENT_TYPE_") != "BANK_STATEMENT" ||
		len(text) > maxExtractedBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return Report{}, false
	}
	lines := strings.Split(text, "\n")
	title := -1
	for i, line := range lines {
		cells := trimTablePadding(tableCells(line), 0)
		if len(cells) == 1 && tableLabel(cells[0]) == "выписка по расчетному счету" {
			title = i
			break
		}
	}
	if title < 0 {
		return Report{}, false
	}
	r := Report{State: stateReady, Format: tableFormat, Fields: []Field{}, Checks: []Check{}}
	incomplete := func(line int) (Report, bool) {
		r.add("operations", "Табличная выписка", "unknown",
			"Реквизиты или строки таблицы не удалось сверить полностью. Приложите банковскую выгрузку с заголовком счёта и всеми строками платежей.",
			(entry{line: line}).source())
		return r, true
	}
	header := statementTableHeader{fields: section{}}
	payments := tablePayments{seen: map[string]bool{}}
	var columns map[string]int
	for i, line := range lines {
		if strings.TrimSpace(line) == "" || i == title {
			continue
		}
		cells := tableCells(line)
		if columns != nil {
			if !payments.read(trimTablePadding(cells, len(columns)), columns, i+1, header) {
				return incomplete(i + 1)
			}
			continue
		}
		cells = trimTablePadding(cells, 0)
		if len(cells) == 0 {
			continue
		}
		if i < title {
			// Apache POI includes the worksheet name on a separate line.
			label := tableLabel(cells[0])
			if len(cells) == 1 && (label == "выписка" || label == "лист1" || label == "sheet1") {
				continue
			}
			return incomplete(i + 1)
		}
		if len(cells) == 1 {
			key, value, ok := strings.Cut(cells[0], ":")
			if ok {
				cells = []string{key, strings.TrimSpace(value)}
			}
		}
		if len(cells) == 2 {
			key := tableHeaders[tableLabel(cells[0])]
			if key == "" || header.fields[key].line != 0 || cells[1] == "" {
				return incomplete(i + 1)
			}
			header.fields[key] = entry{text: cells[1], line: i + 1}
			continue
		}
		var ok bool
		columns, ok = tableColumnIndex(cells)
		if !ok || !header.parse() {
			return incomplete(i + 1)
		}
	}
	if columns == nil || len(payments.seen) == 0 {
		return incomplete(title + 1)
	}
	header.report(&r, &payments, in)
	return r, true
}
