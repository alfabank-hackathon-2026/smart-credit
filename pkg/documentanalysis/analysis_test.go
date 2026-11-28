package documentanalysis

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestDemoChecksOperationsAndKeepsOwnershipUnknown(t *testing.T) {
	data, err := os.ReadFile("../../services/bank-service/internal/document/statement/testdata/example.txt")
	if err != nil {
		t.Fatal(err)
	}
	input := Input{DocumentType: "BANK_STATEMENT", CompanyINN: "1234567890", PeriodFrom: "2026-10-01", PeriodTo: "2026-10-24"}
	for _, tc := range []struct {
		name         string
		data         []byte
		code, status string
	}{
		{"full", data, "owner", "unknown"},
		{"kopeck", []byte(strings.Replace(string(data), "Сумма: 1200000.00", "Сумма: 1200000.01", 1)), "totals", "issue"},
		{"other", []byte("Как исправить анкету?"), "profile", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := Analyze(tc.data, input)
			if report.State == "ready" {
				t.Fatal("unchecked or inconsistent document passed")
			}
			if tc.name == "kopeck" && (len(report.Fields) != 9 || !strings.Contains(report.Checks[1].Message, ".01")) {
				t.Fatalf("lost declared figures or exact discrepancy: %+v", report)
			}
			for _, check := range report.Checks {
				if check.Code == tc.code && check.Status == tc.status {
					return
				}
			}
			t.Fatalf("missing %s/%s: %+v", tc.code, tc.status, report)
		})
	}
}

const oneCPaymentFixture = "1CClientBankExchange\nВерсияФормата=1.03\nСекцияРасчСчет\nДатаНачала=01.10.2026\nДатаКонца=31.10.2026\nРасчСчет=40702810000000000001\nНачальныйОстаток=100.00\nВсегоПоступило=12.50\nВсегоСписано=0.00\nКонечныйОстаток=112.50\nКонецРасчСчет\nСекцияДокумент=Платежное поручение\nНомер=1\nДата=02.10.2026\nДатаПоступило=03.10.2026\nСумма=12.50\nПлательщикСчет=40702810000000000002\nПолучательСчет=40702810000000000001\nПолучательИНН=1234567890\nКонецДокумента\nКонецФайла"

func TestOneCFormalChecks(t *testing.T) {
	const sample = oneCPaymentFixture
	input := Input{DocumentType: "BANK_STATEMENT", CompanyINN: "1234567890", PeriodFrom: "2026-10-01", PeriodTo: "2026-10-31"}
	for _, tc := range []struct{ name, before, after, state string }{
		{"complete", "", "", "ready"},
		{"operation", "Сумма=12.50", "Сумма=12.51", "needs_review"},
		{"owner", "ИНН=1234567890", "ИНН=1234567891", "needs_review"},
		{"period", "=31.10.2026", "=30.10.2026", "needs_review"},
		{"broken", "КонецФайла", "", "needs_review"},
		{"repeated header", "1CClientBankExchange", "1CClientBankExchange\n1CClientBankExchange", "needs_review"},
		{"conflicting header", "СекцияРасчСчет", "ДатаКонца=01.11.2026\nСекцияРасчСчет", "needs_review"},
		{"missing owner", "ПолучательИНН=1234567890", "ПолучательИНН=", "partial"},
		{"counterparty INN only", "ПолучательИНН=1234567890", "ПлательщикИНН=1234567890", "partial"},
		{"date outside period", "ДатаПоступило=03.10.2026", "ДатаПоступило=03.11.2026", "needs_review"},
		{"issued after booking", "Дата=02.10.2026", "Дата=02.10.2036", "needs_review"},
		{"issued before period, booked within period", "Дата=02.10.2026", "Дата=24.09.2026", "ready"},
		{"foreign currency", "РасчСчет=40702810", "РасчСчет=40702840", "needs_review"},
		{"foreign currency in header", "СекцияРасчСчет", "Валюта=USD\nСекцияРасчСчет", "needs_review"},
		{"foreign currency in payment", "Номер=1", "Номер=1\nКодВалюты=840", "needs_review"},
		{"conflicting declared owner", "НачальныйОстаток=", "ИНН=9876543210\nНачальныйОстаток=", "needs_review"},
		{"duplicate", "Номер=1", "Номер=1\nНомер=2", "needs_review"},
		{"other version", "=1.03", "=1.99", "needs_review"},
		{"different declared encoding", "=1.03", "=1.03\nКодировка=Windows", "needs_review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := sample
			if tc.before != "" {
				text = strings.Replace(text, tc.before, tc.after, 1)
			}
			r := Analyze([]byte(text), input)
			if r.State != tc.state {
				t.Fatalf("state %s, expected %s: %+v", r.State, tc.state, r)
			}
			if tc.name == "complete" {
				for _, f := range r.Fields {
					if f.Source == "" || f.Raw == "" {
						t.Fatalf("missing evidence: %+v", f)
					}
				}
			}
		})
	}
}

func TestPaymentEvidenceUsesStatementLinesAndBusinessValues(t *testing.T) {
	input := Input{DocumentType: "BANK_STATEMENT", CompanyINN: "1234567890", PeriodFrom: "2026-10-01", PeriodTo: "2026-10-31"}
	parse := func(text string) *PaymentEvidence {
		t.Helper()
		report := Analyze([]byte(text), input)
		if report.State != "ready" || report.PaymentEvidence == nil || !report.PaymentEvidence.Complete || len(report.PaymentEvidence.Rows) != 1 {
			t.Fatalf("expected one verified payment: %+v", report)
		}
		return report.PaymentEvidence
	}
	original := strings.Replace(oneCPaymentFixture, "КонецДокумента", "Плательщик=Example Buyer\nНазначениеПлатежа=Order 101\nКонецДокумента", 1)
	evidence := parse(original)
	row := evidence.Rows[0]
	lines := strings.Split(original, "\n")
	if lines[row.Line-1] != "Номер=1" || lines[row.EndLine-1] != "НазначениеПлатежа=Order 101" || row.Amount != "12.50" || row.Counterparty != "Example Buyer" || row.AccountSuffix != "0002" || row.Direction != "credit" || row.Number != "1" || row.Date != "2026-10-03" {
		t.Fatalf("incorrect payment evidence: %+v", row)
	}
	for _, change := range []struct{ before, after string }{
		{"Example Buyer", "Another Buyer"},
		{"000000000002", "000000000003"},
		{"Номер=1", "Номер=2"},
		{"Order 101", "Order 102"},
		{"Дата=02.10.2026", "Дата=01.10.2026"},
		{"Плательщик=Example Buyer", "ПлательщикИНН=1111111111\nПлательщик=Example Buyer"},
	} {
		modified := parse(strings.Replace(original, change.before, change.after, 1))
		if modified.Digest == evidence.Digest || modified.Rows[0].Fingerprint == row.Fingerprint {
			t.Errorf("payment replacement missed: %s", change.before)
		}
	}
	cosmetic := parse(strings.ReplaceAll(strings.Replace(original, "СекцияРасчСчет", "Отправитель=Другая программа\n\nСекцияРасчСчет", 1), "\n", "\r\n"))
	if cosmetic.Digest != evidence.Digest || cosmetic.Rows[0].Fingerprint != row.Fingerprint || cosmetic.Rows[0].Line != row.Line+2 {
		t.Fatal("metadata or line endings changed the payment identity")
	}
	split := strings.Replace(original, "НазначениеПлатежа=Order 101", "НазначениеПлатежа1=Order\nНазначениеПлатежа2=101", 1)
	if parse(split).Digest != evidence.Digest || parse(strings.Replace(split, "Платежа2=101", "Платежа2=102", 1)).Digest == evidence.Digest {
		t.Fatal("split payment purpose must preserve the full business value")
	}
}

func TestPaymentEvidenceBoundedAndOrderIndependent(t *testing.T) {
	var original, reverse paymentLedger
	for i := range maxPaymentRows + 1 {
		for _, entry := range []struct {
			ledger *paymentLedger
			id     int
		}{{&original, i}, {&reverse, maxPaymentRows - i}} {
			entry.ledger.add(PaymentRow{Number: fmt.Sprint(entry.id), Counterparty: strings.Repeat("<", 512), Purpose: strings.Repeat("&", 1500), Line: 1, EndLine: 2}, "", "", "")
		}
		if i == maxPaymentRows-1 {
			payload, err := json.Marshal(original.evidence())
			if err != nil || len(payload) >= 400*1024 {
				t.Fatalf("too large to proxy: %d, %v", len(payload), err)
			}
		}
	}
	a, b := original.evidence(), reverse.evidence()
	if a.Complete || a.Count != maxPaymentRows+1 || len(a.Rows) != 0 || a.Digest != b.Digest {
		t.Fatalf("unexpected capped evidence: %+v, %+v", a, b)
	}
	original.add(PaymentRow{Number: "changed"}, "", "", "")
	if original.evidence().Digest == b.Digest {
		t.Fatal("large ledger dropped a changed payment")
	}
	if len(a.Digest) != sha256.Size*2 {
		t.Fatal("wrong digest length")
	}
}

func TestDemoEvidenceKeepsSourceRange(t *testing.T) {
	data, err := os.ReadFile("../../services/bank-service/internal/document/statement/testdata/example.txt")
	if err != nil {
		t.Fatal(err)
	}
	report := Analyze(data, Input{DocumentType: "BANK_STATEMENT", PeriodFrom: "2026-10-01", PeriodTo: "2026-10-24"})
	e := report.PaymentEvidence
	if e == nil || !e.Complete || len(e.Rows) == 0 {
		t.Fatal("missing demo evidence")
	}
	lines := strings.Split(string(data), "\n")
	for _, row := range e.Rows {
		if !strings.HasPrefix(lines[row.Line-1], "Операция: "+row.Number) || !strings.HasPrefix(lines[row.EndLine-1], "Назначение: ") {
			t.Fatalf("incorrect source range for %q: %d–%d", row.Number, row.Line, row.EndLine)
		}
	}
}
