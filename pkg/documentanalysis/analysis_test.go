package documentanalysis

import (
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

func TestOneCFormalChecks(t *testing.T) {
	const sample = "1CClientBankExchange\nВерсияФормата=1.03\nСекцияРасчСчет\nДатаНачала=01.10.2026\nДатаКонца=31.10.2026\nРасчСчет=40702810000000000001\nНачальныйОстаток=100.00\nВсегоПоступило=12.50\nВсегоСписано=0.00\nКонечныйОстаток=112.50\nКонецРасчСчет\nСекцияДокумент=Платежное поручение\nНомер=1\nДата=02.10.2026\nДатаПоступило=03.10.2026\nСумма=12.50\nПлательщикСчет=40702810000000000002\nПолучательСчет=40702810000000000001\nПолучательИНН=1234567890\nКонецДокумента\nКонецФайла"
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
