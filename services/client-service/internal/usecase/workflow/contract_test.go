package workflow

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestClientStagesDocumentForRequestedItem(t *testing.T) {
	command := model.WorkflowCommand{
		Actor:        model.Principal{UserID: uuid.New(), OrgID: uuid.New(), Role: "CLIENT"},
		AssistanceID: uuid.New(), DocumentRequestID: uuid.New(), DocumentItemID: uuid.New(),
		Key: uuid.New(), Version: 1,
	}
	params := model.AddApplicationDocumentParams{
		DocumentType: "TAX_DECLARATION_USN", FileName: "declaration.pdf", Content: []byte("%PDF-1.4\n%%EOF"),
	}
	metadata := common.DocumentMetadata{Id: uuid.New()}
	repo := &RepositoryMock{
		StageDocumentFunc: func(_ context.Context, c model.WorkflowCommand, _ model.AddApplicationDocumentParams) (common.DocumentMetadata, error) {
			if c.DocumentRequestID != command.DocumentRequestID || c.DocumentItemID != command.DocumentItemID {
				t.Fatal("document request scope changed")
			}
			return metadata, nil
		},
	}
	usecase := New(repo)
	doc, err := usecase.StageDocument(t.Context(), command, params)
	if err != nil || doc.Id != metadata.Id {
		t.Fatalf("stage requested document: id=%v err=%v", doc.Id, err)
	}
	for name, change := range map[string]func(*model.WorkflowCommand){
		"without item":         func(c *model.WorkflowCommand) { c.DocumentItemID = uuid.Nil },
		"without request":      func(c *model.WorkflowCommand) { c.DocumentRequestID = uuid.Nil },
		"without organization": func(c *model.WorkflowCommand) { c.Actor.OrgID = uuid.Nil },
		"without version":      func(c *model.WorkflowCommand) { c.Version = 0 },
		"other role":           func(c *model.WorkflowCommand) { c.Actor.Role = "ANALYST" },
	} {
		t.Run(name, func(t *testing.T) {
			c := command
			change(&c)
			_, err := usecase.StageDocument(t.Context(), c, params)
			if !errors.Is(err, domain.ErrAssistanceNotFound) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
	if len(repo.StageDocumentCalls()) != 1 {
		t.Fatal("unexpected number of uploads")
	}
}
