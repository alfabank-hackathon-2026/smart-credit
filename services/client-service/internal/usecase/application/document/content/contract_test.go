package content

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type repositoryMock struct {
	document model.DocumentContent
	err      error
	called   bool
}

func (r *repositoryMock) GetDocumentContent(context.Context, model.GetDocumentContentParams) (model.DocumentContent, error) {
	r.called = true
	return r.document, r.err
}

func TestDocumentContentRejectsZeroIdentifiers(t *testing.T) {
	for _, params := range []model.GetDocumentContentParams{{DocumentID: uuid.New()}, {ApplicationID: uuid.New()}} {
		repo := &repositoryMock{}
		if _, err := New(repo).Execute(t.Context(), params); !errors.Is(err, domain.ErrDocumentNotFound) || repo.called {
			t.Fatalf("zero identifier: called=%v, err=%v", repo.called, err)
		}
	}
}

func TestDocumentContentPreservesRepositoryError(t *testing.T) {
	repo := &repositoryMock{err: domain.ErrDocumentNotFound}
	if _, err := New(repo).Execute(t.Context(), model.GetDocumentContentParams{ApplicationID: uuid.New(), DocumentID: uuid.New()}); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("err=%v", err)
	}
}

func TestDocumentContentReturnsStoredDocument(t *testing.T) {
	repo := &repositoryMock{document: model.DocumentContent{FileName: "file.txt", Content: []byte("demo")}}
	params := model.GetDocumentContentParams{ApplicationID: uuid.New(), DocumentID: uuid.New()}
	got, err := New(repo).Execute(t.Context(), params)
	if err != nil || got.FileName != repo.document.FileName || !bytes.Equal(got.Content, repo.document.Content) {
		t.Fatalf("document = %+v, err = %v", got, err)
	}
}
