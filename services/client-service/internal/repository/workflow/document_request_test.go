package workflow

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
)

func TestDocumentRequestValidation(t *testing.T) {
	for _, in := range []*model.DocumentRequestInput{nil, {}, {Items: []model.DocumentRequirementInput{{DocumentType: "PDF", Description: "Выписка"}}}, {Items: []model.DocumentRequirementInput{{DocumentType: "BANK_STATEMENT", Description: " "}}}} {
		if validateDocumentRequest(in) == nil {
			t.Fatal("invalid request accepted")
		}
	}
	for _, count := range []int{1, 3} {
		in := &model.DocumentRequestInput{}
		for range count {
			in.Items = append(in.Items, model.DocumentRequirementInput{DocumentType: "BANK_STATEMENT", Description: "Выписка за период"})
		}
		if err := validateDocumentRequest(in); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageBindingKeepsSourceVersionAndOriginalMetadata(t *testing.T) {
	id := uuid.New()
	source := common.DocumentMetadata{Id: id, DocumentType: "BANK_STATEMENT", FileName: "original.pdf", Sha256: "original hash"}
	docs := []common.DocumentMetadata{source}
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC)
	period := profile.CoverageHTTP(&from, &to)
	if err := bindPackageDocuments(docs, []model.DocumentBinding{{DocumentID: id, RequirementID: "statement-q1", CoveragePeriod: period}}); err != nil {
		t.Fatal(err)
	}
	if source.RequirementId != nil || source.CoveragePeriod != nil || docs[0].Id != source.Id || docs[0].Sha256 != source.Sha256 || *docs[0].RequirementId != "statement-q1" {
		t.Fatal("source metadata or pinned file version changed")
	}
	if err := bindPackageDocuments(docs, []model.DocumentBinding{{DocumentID: uuid.New(), RequirementID: "unknown"}}); err == nil {
		t.Fatal("foreign file bound to package")
	}
	if err := bindPackageDocuments(docs, []model.DocumentBinding{{DocumentID: id, RequirementID: "statement-q1"}, {DocumentID: id, RequirementID: "statement-q2"}}); err == nil {
		t.Fatal("ambiguous binding accepted")
	}
	before := from.AddDate(0, 0, -1)
	if err := bindPackageDocuments(docs, []model.DocumentBinding{{DocumentID: id, RequirementID: "statement-q1", CoveragePeriod: profile.CoverageHTTP(&before, &to)}}); err == nil {
		t.Fatal("source period extended without evidence")
	}
}
