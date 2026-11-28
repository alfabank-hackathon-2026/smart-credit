package documentanalysis

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	readingAccount  = "account section"
	betweenSections = "between"
	endOfFile       = "done"
)

type (
	section  map[string]entry
	exchange struct {
		header, account section
		payments        []section
	}
)

// readExchange accepts one account and completed payment-order sections only.
func readExchange(lines []string) (exchange, string) {
	var x exchange
	x.header = section{}
	current := x.header
	phase := "start"
	for i, s := range lines {
		if s == "" {
			continue
		}
		switch {
		case s == "1CClientBankExchange" && phase == "start":
			phase = "header"
			continue
		case s == "СекцияРасчСчет" && phase == "header":
			x.account = section{}
			current = x.account
			phase = readingAccount
		case s == "КонецРасчСчет" && phase == readingAccount:
			phase = betweenSections
		case s == "СекцияДокумент=Платежное поручение" && phase == betweenSections && len(x.payments) < 10000:
			current = section{}
			x.payments = append(x.payments, current)
			phase = "payment"
		case s == "КонецДокумента" && phase == "payment":
			phase = betweenSections
		case s == "КонецФайла" && phase == betweenSections:
			phase = endOfFile
		default:
			k, v, ok := strings.Cut(s, "=")
			if !ok || k == "" || strings.HasPrefix(k, "Секция") || phase == endOfFile || phase == betweenSections {
				return x, fmt.Sprintf("Неизвестная или незакрытая секция, строка %d", i+1)
			}
			if _, exists := current[k]; exists {
				return x, fmt.Sprintf("Поле повторяется, строка %d", i+1)
			}
			current[k] = entry{v, i + 1}
		}
	}
	if phase != endOfFile || x.header["ВерсияФормата"].text != "1.03" {
		return x, "Для автоматической проверки нужна завершённая односчётная выгрузка версии 1.03"
	}
	if encoding := x.header["Кодировка"]; encoding.line > 0 && !strings.EqualFold(encoding.text, "UTF-8") && !strings.EqualFold(encoding.text, "UTF8") {
		return x, fmt.Sprintf("Указанная кодировка выходит за пределы поддерживаемого профиля UTF-8, строка %d", encoding.line)
	}
	return x, ""
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func exchangeMoney(s string, signed bool) (int64, bool) {
	negative := strings.HasPrefix(s, "-") && signed
	if negative {
		s = s[1:]
	}
	whole, fraction, dot := strings.Cut(s, ".")
	if !digits(whole) || len(whole) > 15 || dot && (!digits(fraction) || len(fraction) > 2) {
		return 0, false
	}
	v, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", 2-len(fraction)), 10, 64)
	if negative {
		v = -v
	}
	return v, err == nil
}

func exchangeDate(s string) (string, bool) {
	t, err := time.Parse("02.01.2006", s)
	return t.Format(time.DateOnly), err == nil && t.Format("02.01.2006") == s
}

func (r *Report) oneC(lines []string, in Input) {
	r.Format = "1CClientBankExchange-1.03-UTF8"
	x, issue := readExchange(lines)
	if issue != "" {
		r.unknown("profile", "Профиль выгрузки", issue+".")
		return
	}
	a := x.account
	for _, key := range []string{"ДатаНачала", "ДатаКонца", "РасчСчет"} {
		if e := x.header[key]; e.line > 0 && e.text != a[key].text {
			r.add("header", "Реквизиты выгрузки", "issue", "Реквизиты или периоды в заголовке и в секции счёта расходятся.", e.source())
			return
		}
	}
	acct := a["РасчСчет"]
	if len(acct.text) != 20 || !digits(acct.text) {
		r.unknown(accountKey, "Расчётный счёт", "Нужен один 20-значный номер счёта.")
		return
	}
	r.field(accountKey, "Номер счёта", acct.text, acct)
	if currency := acct.text[5:8]; currency != "810" && currency != "643" {
		r.unknown(currencyKey, currencyLabel, "Для этого валютного счёта нужен ручной разбор.")
		return
	}
	sections := make([]section, 0, 2+len(x.payments))
	sections = append(sections, x.header, a)
	sections = append(sections, x.payments...)
	for _, part := range sections {
		for _, key := range []string{currencyLabel, "КодВалюты"} {
			if v := part[key]; v.line > 0 && v.text != currencyRUB && v.text != "643" && v.text != "810" {
				r.add(currencyKey, currencyLabel, "issue", "Указанная валюта расходится с кодом рублёвого счёта.", v.source())
				return
			}
		}
	}
	r.field(currencyKey, "Валюта счёта", currencyRUB, acct)
	from, fok := exchangeDate(a["ДатаНачала"].text)
	to, tok := exchangeDate(a["ДатаКонца"].text)
	if !fok || !tok || from > to {
		r.unknown("period", "Период", "Отсутствует корректный период выписки.")
		return
	}
	r.field(periodFromKey, "Начало периода", from, a["ДатаНачала"])
	r.field(periodToKey, "Конец периода", to, a["ДатаКонца"])
	r.period(in, from, to, a["ДатаНачала"])
	sums := map[string]int64{}
	for _, f := range []struct {
		key, name, label string
		signed           bool
	}{
		{openingKey, "НачальныйОстаток", "Начальный остаток", true}, {creditsKey, "ВсегоПоступило", "Поступления", false}, {debitsKey, "ВсегоСписано", "Списания", false}, {closingKey, "КонечныйОстаток", "Конечный остаток", true},
	} {
		e := a[f.name]
		v, ok := exchangeMoney(e.text, f.signed)
		if !ok {
			r.unknown(f.key, f.label, "Показатель отсутствует или записан в неподдерживаемом формате.")
			return
		}
		sums[f.key] = v
		r.field(f.key, f.label, moneyText(v), e)
	}
	r.add("profile", "Профиль выписки", "passed", "Прочитана одна секция рублёвого счёта формата 1С 1.03.", x.header["ВерсияФормата"].source())
	if sums[openingKey]+sums[creditsKey]-sums[debitsKey] != sums[closingKey] {
		r.add("balance", "Конечный остаток", "issue", "Начальный остаток с учётом оборотов не совпадает с конечным.", a["КонечныйОстаток"].source())
	} else {
		r.add("balance", "Конечный остаток", "passed", "Конечный остаток согласуется с оборотами.", a["КонечныйОстаток"].source())
	}
	r.checkPayments(x, from, to, sums, in.CompanyINN)
}

func (r *Report) checkPayments(x exchange, from, to string, sums map[string]int64, expectedINN string) {
	a := x.account
	seen := map[string]bool{}
	var owner entry
	var credits, debits int64
	var ledger paymentLedger
	verifiedOwner := len(x.payments) > 0
	for _, op := range x.payments {
		payment, ok := parsePayment(op, a["РасчСчет"].text, from, to)
		if !ok || seen[payment.id] {
			r.add("operations", "Платёжные поручения", "issue", "Строки платежа неполны, повторяются или не соответствуют счёту и периоду.", op["Номер"].source())
			return
		}
		seen[payment.id] = true
		recordPayment(&ledger, op, payment)
		total := &debits
		if payment.credit {
			total = &credits
		}
		if *total > math.MaxInt64-payment.amount {
			r.unknown("totals", "Обороты", "Сумма операций превышает допустимый предел.")
			return
		}
		*total += payment.amount
		id := payment.owner
		if !digits(id.text) || (len(id.text) != 10 && len(id.text) != 12) {
			verifiedOwner = false
			continue
		}
		if owner.line > 0 && owner.text != id.text {
			r.add(ownerKey, "Принадлежность счёта", "issue", "В операциях этого счёта указаны разные ИНН владельца.", id.source())
			return
		}
		owner = id
	}
	r.PaymentEvidence = ledger.evidence()
	if credits != sums[creditsKey] || debits != sums[debitsKey] {
		r.add("totals", "Обороты и операции", "issue", fmt.Sprintf("Сумма поступлений по операциям %s ₽, сумма списаний %s ₽. Сверьте их с итогами выписки.", moneyText(credits), moneyText(debits)), a["ВсегоПоступило"].source())
	} else {
		r.add("totals", "Обороты и операции", "passed", fmt.Sprintf("Суммы платёжных поручений (%d) совпадают с оборотами.", len(seen)), a["ВсегоПоступило"].source())
	}
	if owner.line > 0 {
		r.field(innKey, "ИНН владельца счёта", owner.text, owner)
	}
	for _, part := range []section{x.header, a} {
		for _, key := range []string{"ИНН", "ИННВладельца", "ВладелецИНН"} {
			if declared := part[key]; declared.line > 0 && owner.line > 0 && declared.text != owner.text {
				r.add(ownerKey, "Принадлежность счёта", "issue", "ИНН в реквизитах выгрузки расходится с ИНН владельца счёта в операциях.", declared.source())
				return
			}
		}
	}
	switch {
	case expectedINN != "" && owner.line > 0 && owner.text != expectedINN:
		r.add(ownerKey, "Принадлежность счёта", "issue", "ИНН стороны, которой принадлежит указанный счёт, отличается от ИНН компании заявки.", owner.source())
	case !verifiedOwner || expectedINN == "" || owner.line == 0:
		r.add(ownerKey, "Принадлежность счёта", "unknown", "Для сверки ИНН владельца не хватает однозначных данных.", owner.source())
	default:
		r.add(ownerKey, "Принадлежность счёта", "passed", "ИНН владельца счёта в операциях совпадает с ИНН компании заявки.", owner.source())
	}
}

func recordPayment(ledger *paymentLedger, op section, payment paymentInfo) {
	direction, party := debitDirection, "Получатель"
	if payment.credit {
		direction, party = creditDirection, "Плательщик"
	}
	line, end := op["Номер"].line, op["Номер"].line
	for _, field := range op {
		line = min(line, field.line)
		end = max(end, field.line)
	}
	name := op[party].text
	if name == "" {
		name = op[party+"1"].text
	}
	purpose := op["НазначениеПлатежа"].text
	if purpose == "" {
		var parts []string
		for i := 1; i <= 6; i++ {
			if text := op["НазначениеПлатежа"+strconv.Itoa(i)].text; text != "" {
				parts = append(parts, text)
			}
		}
		purpose = strings.Join(parts, " ")
	}
	ledger.add(PaymentRow{
		Number: op["Номер"].text, Date: payment.booked, Direction: direction,
		Amount: moneyText(payment.amount), Counterparty: name, Purpose: purpose, Line: line, EndLine: end,
	},
		payment.issued, op[party+"Счет"].text, op[party+"ИНН"].text)
}

type paymentInfo struct {
	booked string
	issued string
	id     string
	amount int64
	credit bool
	owner  entry
}

func parsePayment(op section, account, from, to string) (paymentInfo, bool) {
	payer, recipient := op["ПлательщикСчет"].text, op["ПолучательСчет"].text
	credit := recipient == account
	if !digits(payer) || len(payer) != 20 || !digits(recipient) || len(recipient) != 20 || credit == (payer == account) {
		return paymentInfo{}, false
	}
	dateKey, ownerKey := "ДатаСписано", "ПлательщикИНН"
	if credit {
		dateKey, ownerKey = "ДатаПоступило", "ПолучательИНН"
	}
	booked, ok := exchangeDate(op[dateKey].text)
	issued, okIssued := exchangeDate(op["Дата"].text)
	amount, okAmount := exchangeMoney(op["Сумма"].text, false)
	number := op["Номер"].text
	if !ok || !okIssued || !okAmount || amount <= 0 || issued > booked || booked < from || booked > to || !digits(number) {
		return paymentInfo{}, false
	}
	return paymentInfo{booked: booked, issued: issued, id: payer + "/" + issued + "/" + number, amount: amount, credit: credit, owner: op[ownerKey]}, true
}
