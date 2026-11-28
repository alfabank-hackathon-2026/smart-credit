package demodata

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
)

//go:embed servicing.json
var servicingJSON []byte

type ServicingProfile struct {
	Number      int    `json:"number"`
	ID          string `json:"id"`
	Email       string `json:"email"`
	INN         string `json:"inn"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

func (p ServicingProfile) OrganizationID() uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("20000000-0000-4000-8000-%012d", p.Number))
}

func (p ServicingProfile) UserID() uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("30000000-0000-4000-8000-%012d", p.Number))
}

func ServicingProfiles() []ServicingProfile {
	var profiles []ServicingProfile
	if err := json.Unmarshal(servicingJSON, &profiles); err != nil {
		panic("invalid embedded servicing profile catalogue: " + err.Error())
	}
	return profiles
}
