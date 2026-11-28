// Package statement exposes the bank's original demo statement contract.
package statement

import shared "github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis/statement"

const (
	FormatDemoTXTV1    = shared.FormatDemoTXTV1
	DocumentType       = shared.DocumentType
	CurrencyRUB        = shared.CurrencyRUB
	MaxFileSize        = shared.MaxFileSize
	MaxOperations      = shared.MaxOperations
	Credit             = shared.Credit
	Debit              = shared.Debit
	UnsupportedFormat  = shared.UnsupportedFormat
	InvalidField       = shared.InvalidField
	InconsistentTotals = shared.InconsistentTotals
	LimitExceeded      = shared.LimitExceeded
)

type (
	Direction  = shared.Direction
	Operation  = shared.Operation
	Result     = shared.Result
	ErrorCode  = shared.ErrorCode
	ParseError = shared.ParseError
)

func Parse(content []byte) (Result, error) { return shared.Parse(content) }
