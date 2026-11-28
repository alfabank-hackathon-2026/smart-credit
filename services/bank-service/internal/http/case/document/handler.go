package documenthandler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
)

const maxDocumentSize = 5 * 1024 * 1024

type CaseReader interface {
	Execute(context.Context, getcase.Input) (getcase.Output, error)
}

type IntakeReader interface {
	Document(context.Context, uuid.UUID, uuid.UUID) (*common.DocumentMetadata, error)
}

type Handler struct {
	intake  IntakeReader
	cases   CaseReader
	client  *http.Client
	baseURL string
}

func New(cases CaseReader, baseURL string, timeout time.Duration, intake ...IntakeReader) *Handler {
	var reader IntakeReader
	if len(intake) > 0 {
		reader = intake[0]
	}
	return &Handler{intake: reader, cases: cases, client: &http.Client{
		Timeout:       timeout,
		Transport:     telemetry.HTTPTransport("client.document.get"),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, baseURL: strings.TrimRight(baseURL, "/")}
}

func (h *Handler) Handle(ctx context.Context, request generated.GetCaseDocumentContentRequestObject) (generated.GetCaseDocumentContentResponseObject, error) {
	document, token, err := h.authorizedDocument(ctx, request.ApplicationId, request.DocumentId)
	if err != nil {
		return nil, err
	}
	upstreamResponse, err := h.getResource(ctx, request.ApplicationId, request.DocumentId, "content", token)
	if err != nil {
		return nil, unavailable()
	}
	defer func() { _ = upstreamResponse.Body.Close() }()
	if upstreamResponse.StatusCode != http.StatusOK || upstreamResponse.ContentLength > maxDocumentSize {
		return nil, unavailable()
	}
	content, err := io.ReadAll(io.LimitReader(upstreamResponse.Body, maxDocumentSize+1))
	if err != nil || len(content) > maxDocumentSize {
		return nil, unavailable()
	}
	checksum := sha256.Sum256(content)
	if hex.EncodeToString(checksum[:]) != document.SHA256 {
		return nil, unavailable()
	}
	return documentResponse{content: content, fileName: document.FileName, download: documentdelivery.Download(ctx)}, nil
}

func (h *Handler) authorizedDocument(ctx context.Context, applicationID, documentID uuid.UUID) (*model.DocumentMetadata, string, error) {
	userID, hasUser := authmiddleware.UserID(ctx)
	token, hasToken := authmiddleware.AccessToken(ctx)
	if !hasUser || !hasToken {
		return nil, "", domainerror.Forbidden("FORBIDDEN", errors.New("требуется доступ сотрудника"))
	}
	document, err := h.findDocument(ctx, userID, applicationID, documentID)
	return document, token, err
}

func (h *Handler) findDocument(ctx context.Context, userID, applicationID, documentID uuid.UUID) (*model.DocumentMetadata, error) {
	if h.intake != nil {
		d, err := h.intake.Document(ctx, applicationID, documentID)
		if err != nil {
			return nil, err
		}
		if d != nil {
			if !authmiddleware.IsAnalyst(ctx) {
				return nil, domainerror.Forbidden("FORBIDDEN", errors.New("требуется роль аналитика"))
			}
			return &model.DocumentMetadata{ID: d.Id, FileName: d.FileName, SHA256: d.Sha256}, nil
		}
	}
	caseItem, err := h.cases.Execute(ctx, getcase.Input{CaseID: applicationID, CurrentUserID: userID})
	if errors.Is(err, getcase.ErrNotFound) {
		return nil, domainerror.NotFound("CASE_NOT_FOUND", err)
	}
	if err != nil {
		return nil, fmt.Errorf("load case for document: %w", err)
	}
	var document *model.DocumentMetadata
	for index := range caseItem.Case.Documents {
		if caseItem.Case.Documents[index].ID == documentID {
			document = &caseItem.Case.Documents[index]
			break
		}
	}
	if document == nil {
		return nil, domainerror.NotFound("DOCUMENT_NOT_FOUND", errors.New("документ отсутствует в деле"))
	}
	return document, nil
}

func (h *Handler) getResource(ctx context.Context, applicationID, documentID uuid.UUID, resource, token string) (*http.Response, error) {
	path, err := url.JoinPath(h.baseURL, "internal/client/applications", applicationID.String(),
		"documents", documentID.String(), resource)
	if err != nil {
		return nil, fmt.Errorf("build client document URL: %w", err)
	}
	upstreamRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, fmt.Errorf("create client document request: %w", err)
	}
	upstreamRequest.Header.Set("Authorization", "Bearer "+token)
	return h.client.Do(upstreamRequest)
}

func unavailable() *domainerror.Error {
	return &domainerror.Error{
		Status: http.StatusBadGateway, Code: "DOCUMENT_UNAVAILABLE",
		Title: "Документ недоступен", Detail: "Не удалось получить исходный файл.",
	}
}

type documentResponse struct {
	content  []byte
	fileName string
	download bool
}

func (r documentResponse) VisitGetCaseDocumentContentResponse(w http.ResponseWriter) error {
	documentdelivery.Headers(w, r.fileName, r.content, "application/octet-stream", r.download)
	w.WriteHeader(http.StatusOK)
	_, err := io.Copy(w, bytes.NewReader(r.content))
	return err
}
