package documentanalysis

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

const maxPaymentRows = 256

// PaymentEvidence binds a multiset of payments to a checked statement. Large
// statements keep the complete digest without presenting a partial list as complete.
type PaymentEvidence struct {
	Count    int          `json:"count"`
	Digest   string       `json:"digest"`
	Complete bool         `json:"complete"`
	Rows     []PaymentRow `json:"rows"`
}

type PaymentRow struct {
	Fingerprint   string `json:"fingerprint"`
	Number        string `json:"number"`
	Date          string `json:"date"`
	Direction     string `json:"direction"`
	Amount        string `json:"amount"`
	Counterparty  string `json:"counterparty"`
	AccountSuffix string `json:"account_suffix"`
	Purpose       string `json:"purpose"`
	Line          int    `json:"line"`
	EndLine       int    `json:"end_line"`
}

type paymentLedger struct {
	rows   []PaymentRow
	hashes []string
}

func (l *paymentLedger) add(row PaymentRow, issued, counterpartyAccount, counterpartyINN string) {
	row.Counterparty = strings.Join(strings.Fields(row.Counterparty), " ")
	row.Purpose = strings.Join(strings.Fields(row.Purpose), " ")
	if len(counterpartyAccount) >= 4 {
		row.AccountSuffix = counterpartyAccount[len(counterpartyAccount)-4:]
	}
	// Analyze rejects NUL input. Full values participate even when display labels are shortened.
	values := []string{row.Number, row.Date, issued, row.Direction, row.Amount, row.Counterparty, counterpartyAccount, counterpartyINN, row.Purpose}
	hash := sha256.Sum256([]byte(strings.Join(values, "\x00")))
	row.Fingerprint = hex.EncodeToString(hash[:])
	l.hashes = append(l.hashes, row.Fingerprint)
	if len(l.hashes) <= maxPaymentRows {
		row.Number = shortLabel(row.Number, 24)
		row.Counterparty = shortLabel(row.Counterparty, 48)
		row.Purpose = shortLabel(row.Purpose, 80)
		l.rows = append(l.rows, row)
	}
}

func shortLabel(value string, limit int) string {
	n := 0
	for index := range value {
		if n == limit {
			return value[:index] + "…"
		}
		n++
	}
	return value
}

func (l *paymentLedger) evidence() *PaymentEvidence {
	sort.Strings(l.hashes)
	hash := sha256.Sum256([]byte(strings.Join(l.hashes, "")))
	evidence := &PaymentEvidence{Count: len(l.hashes), Digest: hex.EncodeToString(hash[:]), Complete: len(l.hashes) <= maxPaymentRows, Rows: []PaymentRow{}}
	if evidence.Complete && len(l.rows) > 0 {
		evidence.Rows = l.rows
	}
	return evidence
}
