package workflow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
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

func TestRecommendationErrorReturnsStructuredDetails(t *testing.T) {
	response := httptest.NewRecorder()
	writeError(response, httptest.NewRequest(http.MethodPost, "/", nil), &domain.WorkflowError{
		Kind: "invalid", Code: "INCOMPLETE_NEED", Detail: "Уточните потребность.",
		RecommendationCheck: &model.RecommendationCheck{
			MissingFields: []string{"requested_amount_kopecks", "requested_term_months"},
			Products:      []model.RecommendationProductMatch{},
		},
	})
	if response.Code != http.StatusUnprocessableEntity || response.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("response: %d %s", response.Code, response.Header().Get("Content-Type"))
	}
	var problem recommendationProblem
	if err := json.Unmarshal(response.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Code != "INCOMPLETE_NEED" || problem.RecommendationCheck == nil || len(problem.RecommendationCheck.MissingFields) != 2 || problem.RecommendationCheck.Products == nil {
		t.Fatalf("problem: %s", response.Body)
	}
}

func TestWorkspaceRecommendationKeepsExistingJSONFields(t *testing.T) {
	var workspace model.WorkflowWorkspace
	if err := json.Unmarshal([]byte(`{"profile_version":2,"recommendation":{"version":1,"input":{"kind":"NO_MATCH","options":[]}}}`), &workspace); err != nil {
		t.Fatal(err)
	}
	if workspace.ProfileVersion != 2 || workspace.Recommendation == nil || workspace.Recommendation.Input.Kind != flow.NOMATCH {
		t.Fatalf("existing workspace fields were lost: %+v", workspace)
	}
	workspace.Recommendation.NoMatchProducts = &[]model.RecommendationProductMatch{}
	raw, err := json.Marshal(workspace)
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Recommendation struct {
			Version  int64                              `json:"version"`
			Products []model.RecommendationProductMatch `json:"no_match_products"`
		} `json:"recommendation"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		t.Fatal(err)
	}
	if response.Recommendation.Version != 1 || response.Recommendation.Products == nil {
		t.Fatalf("recommendation response lost existing or new fields: %s", raw)
	}
}
