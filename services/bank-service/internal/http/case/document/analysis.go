package documenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
)

// Extracted text can contain up to 100,000 JSON-escaped characters.
const maxAnalysisBytes = 1024 * 1024

func (h *Handler) HandleAnalysis(ctx context.Context, req generated.GetCaseDocumentAnalysisRequestObject) (generated.GetCaseDocumentAnalysisResponseObject, error) {
	document, token, err := h.authorizedDocument(ctx, req.ApplicationId, req.DocumentId)
	if err != nil {
		return nil, err
	}
	res, err := h.getResource(ctx, req.ApplicationId, req.DocumentId, "analysis", token)
	if err != nil {
		return nil, analysisUnavailable(http.StatusBadGateway)
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		var problem common.Problem
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&problem)
		if problem.Code == "DOCUMENT_ANALYSIS_DISABLED" {
			return nil, domainerror.NotFound(problem.Code, errors.New("фоновая проверка документов выключена"))
		}
		return nil, domainerror.NotFound("DOCUMENT_NOT_FOUND", errors.New("документ отсутствует в деле"))
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, domainerror.Forbidden("FORBIDDEN", errors.New("нет доступа к проверке документа"))
	case http.StatusServiceUnavailable:
		return nil, analysisUnavailable(http.StatusServiceUnavailable)
	default:
		return nil, analysisUnavailable(http.StatusBadGateway)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxAnalysisBytes+1))
	var report common.DocumentAnalysis
	if err != nil || len(body) > maxAnalysisBytes || json.Unmarshal(body, &report) != nil || report.DocumentId != document.ID || report.Sha256 != document.SHA256 || !report.State.Valid() || report.Fields == nil || report.Checks == nil || report.ProfileVersion == "" || report.Revision < 0 {
		return nil, analysisUnavailable(http.StatusBadGateway)
	}
	current, _, err := h.authorizedDocument(ctx, req.ApplicationId, req.DocumentId)
	if err != nil {
		return nil, err
	}
	if current.SHA256 != report.Sha256 {
		return nil, analysisUnavailable(http.StatusBadGateway)
	}
	return analysisResponse{report}, nil
}

type analysisResponse struct{ common.DocumentAnalysis }

func (r analysisResponse) VisitGetCaseDocumentAnalysisResponse(w http.ResponseWriter) error {
	w.Header().Set("Cache-Control", "no-store")
	return generated.GetCaseDocumentAnalysis200JSONResponse(r.DocumentAnalysis).VisitGetCaseDocumentAnalysisResponse(w)
}

func analysisUnavailable(status int) *domainerror.Error {
	return &domainerror.Error{Status: status, Code: "ANALYSIS_UNAVAILABLE", Title: "Проверка недоступна", Detail: "Не удалось получить актуальный результат проверки документа."}
}
