package documentanalysis

import (
	"fmt"
	"strings"
	"testing"
)

const statementTable = "Выписка по расчётному счёту\n" +
	"ИНН владельца\t7707083893\nРасчетный счет\t40702810000000000001\nВалюта\tRUB\n" +
	"Начало периода\t01.11.2025\nКонец периода\t31.10.2026\n" +
	"Начальный остаток\t100 000,00\nВсего поступлений\t250 000,00\nВсего списаний\t50 000,00\nКонечный остаток\t300 000,00\n" +
	"Номер\tДата\tПоступление\tСписание\tКонтрагент\tСчёт контрагента\tНазначение\n" +
	"101\t10.11.2025\t250000,00\t\tООО Север\t40702810000000000012\tПоставка\n" +
	"202\t11.11.2025\t\t50000,00\tООО Поставка\t40702810000000000013\tМатериалы"

var tableInput = Input{DocumentType: "BANK_STATEMENT", CompanyINN: "7707083893", PeriodFrom: "2025-11-01", PeriodTo: "2026-10-31"}

func TestTableEvidenceAcrossContainers(t *testing.T) {
	first, ok := analyzeTable(statementTable, tableInput)
	if !ok || first.State != "ready" || first.PaymentEvidence == nil || len(first.PaymentEvidence.Rows) != 2 {
		t.Fatalf("expected two verified rows: %+v", first)
	}
	copy, _ := analyzeTable(strings.ReplaceAll(statementTable, "\t", " | "), tableInput)
	if copy.PaymentEvidence == nil || copy.PaymentEvidence.Digest != first.PaymentEvidence.Digest {
		t.Fatal("the same ledger in TSV and normalized CSV must match")
	}
	diff := strings.NewReplacer("101\t", "118\t", "ООО Север", "ООО Восток", "000012", "000019").Replace(statementTable)
	revised, _ := analyzeTable(diff, tableInput)
	if revised.State != "ready" || revised.PaymentEvidence.Digest == first.PaymentEvidence.Digest {
		t.Fatal("a replaced payment must differ with unchanged turnover")
	}
	row := revised.PaymentEvidence.Rows[0]
	if row.Number != "118" || row.Line != 12 || row.EndLine != 12 || row.Amount != "250000.00" || row.AccountSuffix != "0019" {
		t.Fatalf("incorrect evidence %+v", row)
	}
}

func TestTableIncompleteEvidence(t *testing.T) {
	tail := strings.Split(statementTable, "\n")[12]
	for label, data := range map[string]string{
		"duplicate":                     statementTable + "\n" + tail,
		"unknown footer":                statementTable + "\nОтчёт по другому счёту",
		"out of period":                 strings.Replace(statementTable, "10.11.2025", "10.11.2024", 1),
		"missing account":               strings.Replace(statementTable, "40702810000000000012", "", 1),
		"unknown column":                strings.Replace(statementTable, "Назначение", "Непонятно", 1),
		"partial number":                strings.Replace(statementTable, "250000,00", "250000,00?", 1),
		"misplaced thousands separator": strings.Replace(statementTable, "250000,00", "2 5 0000,00", 1),
		"conflicting currency":          strings.Replace(statementTable, "RUB", "USD", 1),
		"unknown header":                strings.Replace(statementTable, "ИНН владельца", "Другая секция\nИНН владельца", 1),
	} {
		t.Run(label, func(t *testing.T) {
			r, ok := analyzeTable(data, tableInput)
			if !ok || r.State == "ready" || r.PaymentEvidence != nil {
				t.Fatalf("unexpected complete review: %+v", r)
			}
			for _, c := range r.Checks {
				if c.Code == "totals" && c.Status == "passed" {
					t.Fatalf("uncertain data marked verified: %+v", c)
				}
			}
		})
	}
}

func TestTableMoneyBoundaries(t *testing.T) {
	const largest = "999999999999999.99" // The exchange profile accepts at most 15 integer digits.
	for name, data := range map[string]string{
		"negative turnover":          strings.Replace(statementTable, "250 000,00", "-250000.00", 1),
		"negative payment":           strings.Replace(statementTable, "250000,00", "-250000.00", 1),
		"balance near maximum int64": strings.Replace(statementTable, "100 000,00", "92233720368547758.07", 1),
		"balance near minimum int64": strings.Replace(statementTable, "100 000,00", "-92233720368547758.08", 1),
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := analyzeTable(data, tableInput)
			if r.State == stateReady || r.PaymentEvidence != nil {
				t.Fatalf("out-of-range amount accepted: %+v", r)
			}
		})
	}
	lines := strings.Split(statementTable, "\n")
	huge := append([]string{}, lines[:11]...)
	for order := 1; order <= 93; order++ {
		huge = append(huge, fmt.Sprintf("%d\t10.11.2025\t%s\t\tСевер\t40702810000000000012\tОплата", order, largest))
	}
	r, _ := analyzeTable(strings.Join(huge, "\n"), tableInput)
	if r.PaymentEvidence != nil || len(r.Checks) == 0 || r.Checks[0].Code != "operations" || r.Checks[0].Source != "Строка 104" {
		t.Fatalf("sum overflow was not rejected at the offending row: %+v", r)
	}
}
