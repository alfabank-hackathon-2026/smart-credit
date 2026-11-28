package requirements

import (
	"slices"
	"testing"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

func TestCashFlowStatementCoverage(t *testing.T) {
	r := doc("CASH_FLOW", commonpb.RequirementStage_REQUIREMENT_STAGE_ASSESSMENT, &commonpb.DatePeriod{From: "2026-01-01", To: "2026-03-31"}, 0, commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT)
	file := func(id, from, to string) *commonpb.DocumentMetadata {
		return &commonpb.DocumentMetadata{DocumentId: id, Sha256: id, DocumentType: r.AcceptedDocumentTypes[0], RequirementId: r.Id, CoveragePeriod: &commonpb.DatePeriod{From: from, To: to}}
	}
	jan := file("jan", "2026-01-01", "2026-01-31")
	last := file("later", "2026-02-01", "2026-03-31")
	gap := file("gap", "2026-02-02", "2026-03-31")
	full := file("all", "2026-01-01", "2026-03-31")
	copyOfJan := file("copy", "2026-02-01", "2026-03-31")
	copyOfJan.Sha256 = jan.Sha256
	for _, tc := range []struct {
		name  string
		files []*commonpb.DocumentMetadata
		want  []string
	}{
		{"partial upload", []*commonpb.DocumentMetadata{jan}, nil},
		{"adjacent", []*commonpb.DocumentMetadata{last, jan}, []string{"later", "jan"}},
		{"missing day", []*commonpb.DocumentMetadata{jan, gap}, nil},
		{"same bytes", []*commonpb.DocumentMetadata{jan, copyOfJan}, nil},
		{"single complete file", []*commonpb.DocumentMetadata{jan, full, last}, []string{"all"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchDocuments(r, tc.files); !slices.Equal(tc.want, got) {
				t.Errorf("matched %v, want %v", got, tc.want)
			}
		})
	}
	if !DocumentPeriodMatches(r, jan) || DocumentPeriodMatches(r, file("outside", "2026-06-01", "2026-07-31")) {
		t.Fatal("upload must overlap the requested period")
	}
	r.Status = commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED
	r.DocumentIds = []string{"all"}
	if DocumentReplyProvided(r, r, full, jan) || !DocumentReplyProvided(r, r, full, jan, last) {
		t.Fatal("only a complete new set can replace the previous answer")
	}
}
