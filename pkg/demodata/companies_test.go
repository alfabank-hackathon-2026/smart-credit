package demodata

import (
	"strings"
	"testing"
)

func TestServicingProfileCatalogue(t *testing.T) {
	numbers, inns, addresses, ids := map[int]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, company := range Companies() {
		numbers[company.Number], inns[company.INN], addresses[company.Email] = true, true, true
	}
	profiles := ServicingProfiles()
	if len(profiles) == 0 {
		t.Fatal("empty servicing catalogue")
	}
	for _, profile := range profiles {
		if profile.Number <= 0 || numbers[profile.Number] || inns[profile.INN] || addresses[profile.Email] || ids[profile.ID] {
			t.Fatalf("duplicate or invalid servicing identity %q", profile.ID)
		}
		if profile.ID == "" || profile.Email != profile.ID+"@smart-credit.test" || len(profile.INN) != 10 ||
			strings.TrimSpace(profile.Name) == "" || strings.TrimSpace(profile.Title) == "" || strings.TrimSpace(profile.Description) == "" {
			t.Fatalf("incomplete servicing profile %q", profile.ID)
		}
		numbers[profile.Number], inns[profile.INN], addresses[profile.Email], ids[profile.ID] = true, true, true, true
	}
}

func TestCompanyCatalogue(t *testing.T) {
	seenNumber, seenINN, seenEmail := map[int]bool{}, map[string]bool{}, map[string]bool{}
	for _, c := range Companies() {
		if c.Number < 1 || seenNumber[c.Number] || seenINN[c.INN] || seenEmail[c.Email] {
			t.Fatal("duplicate or invalid demo identity", c.Number)
		}
		seenNumber[c.Number], seenINN[c.INN], seenEmail[c.Email] = true, true, true
		if c.MonthlyReceiptsKopecks <= 0 || c.InitialCashKopecks < 0 || c.LargestCustomerShareBPS < 0 || c.LargestCustomerShareBPS > 10000 || c.SuggestedAmountKopecks <= 0 || c.SuggestedTermMonths < 1 || c.Title == "" || c.Description == "" {
			t.Fatal("incomplete demo scenario", c.Email)
		}
		if c.MonthlyReceiptsKopecks-c.MonthlyReceiptsKopecks*int64(c.MarginBPS)/10000-25000000 < 0 {
			t.Fatal("demo cash components would be negative", c.Email)
		}
	}
	copies := Companies()
	original := copies[0].Name
	copies[0].Name = "changed"
	again, ok := Lookup(copies[0].INN)
	if !ok || again.Name != original {
		t.Fatal("catalogue was mutated")
	}
	if _, ok := Lookup("unknown"); ok {
		t.Fatal("unknown company synthesized")
	}
}
