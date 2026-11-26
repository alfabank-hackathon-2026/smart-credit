package domain

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	profileconv "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
)

func TestCompanyDateBoundsAndTextAcrossProfileVersions(t *testing.T) {
	reference := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	base := model.Company{
		INN: "7707083893", Name: strings.Repeat("😀", 256), OKVED: "62.01",
		RegisteredAt:      time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC),
		Revenue12mKopecks: profileconv.Ptr(int64(100)), Profit12mKopecks: profileconv.Ptr(int64(-10)), ObligationsKopecks: profileconv.Ptr(int64(20)),
	}
	for _, version := range []string{"legacy", "v2"} {
		t.Run(version, func(t *testing.T) {
			company := base
			if version == "v2" {
				company.ProfileSchemaVersion = profileconv.Ptr(int32(2))
			}
			if err := ValidateCompanyAt(company, reference); err != nil {
				t.Fatalf("expected lower date bound and 256 Unicode characters to be accepted, got %v", err)
			}
			for _, scenario := range []struct {
				name   string
				change func(*model.Company)
			}{
				{"earlier than 1900", func(c *model.Company) { c.RegisteredAt = base.RegisteredAt.AddDate(0, 0, -1) }},
				{"future registration", func(c *model.Company) { c.RegisteredAt = reference.AddDate(0, 0, 1) }},
				{"257 Unicode characters", func(c *model.Company) { c.Name += "😀" }},
				{"NUL in company name", func(c *model.Company) { c.Name = "Демо\x00" }},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					invalid := company
					scenario.change(&invalid)
					if err := ValidateCompanyAt(invalid, reference); err == nil {
						t.Fatal("invalid company accepted")
					}
				})
			}
		})
	}
}

func TestValidateCompany(t *testing.T) {
	base := model.Company{
		INN:                "7707083893",
		Name:               "Демо",
		OKVED:              "62.01",
		RegisteredAt:       time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
		Revenue12mKopecks:  profileconv.Ptr(int64(100)),
		Profit12mKopecks:   profileconv.Ptr(int64(-10)),
		ObligationsKopecks: profileconv.Ptr(int64(20)),
	}
	if err := ValidateCompany(base); err != nil {
		t.Fatalf("valid 10-digit INN rejected: %v", err)
	}
	base.INN = "500100732259"
	if err := ValidateCompany(base); err != nil {
		t.Fatalf("valid 12-digit INN rejected: %v", err)
	}
	for _, mutate := range []func(*model.Company){
		func(c *model.Company) { c.INN = "7707083894" },
		func(c *model.Company) { c.Name = "  " },
		func(c *model.Company) { c.RegisteredAt = time.Time{} },
		func(c *model.Company) { c.Revenue12mKopecks = profileconv.Ptr(int64(-1)) },
		func(c *model.Company) { c.Profit12mKopecks = profileconv.Ptr(maxSafeInteger + 1) },
	} {
		invalid := base
		mutate(&invalid)
		if err := ValidateCompany(invalid); !errors.Is(err, ErrInvalidCompanyProfile) {
			t.Fatalf("invalid profile error = %v", err)
		}
	}
}
