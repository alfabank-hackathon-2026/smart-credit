package model

import "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"

type LoanHistory struct {
	Schedule     []common.ScheduleEntry   `json:"schedule"`
	Tranches     []common.TrancheRequest  `json:"tranches"`
	Repayments   []common.Repayment       `json:"repayments"`
	Transactions []common.LoanTransaction `json:"transactions"`
}

type LoanSnapshot struct {
	Loan    common.Loan
	History LoanHistory
}
