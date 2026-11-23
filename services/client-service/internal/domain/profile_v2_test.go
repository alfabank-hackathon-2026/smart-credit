package domain

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	fixtures "github.com/alfabank-hackathon-2026/smart-credit/seed/profile-requirements"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
)

func TestV2FixtureValidation(t *testing.T) {
	data, err := fixtures.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range data.Cases {
		t.Run(s.ID, func(t *testing.T) {
			ref, err := time.Parse(time.DateOnly, s.ReferenceDate)
			if err != nil {
				t.Fatal(err)
			}
			err = ValidateCompanyAt(profile.FromHTTP(s.Profile), ref)
			if s.Expected.ValidationError == nil {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var r *requirements.RuleError
				if !errors.As(err, &r) || r.Code != *s.Expected.ValidationError {
					t.Fatalf("error=%v want=%s", err, *s.Expected.ValidationError)
				}
			}
		})
	}
}

func TestProfileVersionOverflowDoesNotBecomeV2(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("the OpenAPI integer rejects this value at decode time")
	}
	var request common.CompanyProfile
	if err := json.Unmarshal([]byte(`{"profile_schema_version":4294967298}`), &request); err != nil {
		t.Fatal(err)
	}
	company := profile.FromHTTP(request)
	if company.ProfileSchemaVersion == nil || *company.ProfileSchemaVersion != 0 {
		t.Fatalf("unexpected profile schema version: %v", company.ProfileSchemaVersion)
	}
}
