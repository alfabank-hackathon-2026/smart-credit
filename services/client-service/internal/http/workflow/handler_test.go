package workflow

import (
	"net/http/httptest"
	"strings"
	"testing"

	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
)

func TestPackageDecoderRejectsAmbiguousChanges(t *testing.T) {
	for _, body := range []string{
		`{"patch":{"amount":null}}`,
		`{"patch":{"company":{"tax_periods":[null]}}}`,
		`{"patch":{"unrecognized":1}}`,
		`{"document_ids":[]} {}`,
		`null`,
	} {
		t.Run(body, func(t *testing.T) {
			response := httptest.NewRecorder()
			var target flow.PackageInput
			if decode(response, httptest.NewRequest("POST", "/", strings.NewReader(body)), &target) || response.Code < 400 {
				t.Fatal("ambiguous body accepted")
			}
		})
	}
	response := httptest.NewRecorder()
	var target flow.PackageInput
	if !decode(response, httptest.NewRequest("POST", "/", strings.NewReader(`{"document_ids":[]}`)), &target) {
		t.Fatal("documents-only package rejected")
	}
}
