package demodata

import (
	_ "embed"
	"encoding/json"
)

//go:embed prepared_credit.json
var preparedCreditJSON []byte

type PreparedCreditProfile struct {
	Number int    `json:"number"`
	Email  string `json:"email"`
	INN    string `json:"inn"`
	Name   string `json:"name"`
}

func PreparedCreditProfiles() []PreparedCreditProfile {
	var profiles []PreparedCreditProfile
	if err := json.Unmarshal(preparedCreditJSON, &profiles); err != nil {
		panic("invalid prepared credit profile catalogue: " + err.Error())
	}
	return profiles
}
