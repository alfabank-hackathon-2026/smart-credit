package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type analysisReader interface {
	GetDocumentAnalysis(context.Context, model.GetDocumentContentParams) (model.DocumentAnalysis, error)
}

type analysisProblem struct{ common.Problem }

func (p analysisProblem) VisitGetApplicationDocumentAnalysisResponse(w http.ResponseWriter) error {
	w.Header().Set("Cache-Control", "no-store")
	domainerror.Write(w, p.Problem)
	return nil
}

func (p analysisProblem) VisitGetInternalApplicationDocumentAnalysisResponse(w http.ResponseWriter) error {
	return p.VisitGetApplicationDocumentAnalysisResponse(w)
}

type analysisReply struct{ common.DocumentAnalysis }

func (a analysisReply) VisitGetApplicationDocumentAnalysisResponse(w http.ResponseWriter) error {
	w.Header().Set("Cache-Control", "no-store")
	return generated.GetApplicationDocumentAnalysis200JSONResponse(a.DocumentAnalysis).VisitGetApplicationDocumentAnalysisResponse(w)
}

func (a analysisReply) VisitGetInternalApplicationDocumentAnalysisResponse(w http.ResponseWriter) error {
	return a.VisitGetApplicationDocumentAnalysisResponse(w)
}

func (s *server) GetApplicationDocumentAnalysis(ctx context.Context, req generated.GetApplicationDocumentAnalysisRequestObject) (generated.GetApplicationDocumentAnalysisResponseObject, error) {
	actor, ok := middleware.Client(ctx)
	if !ok || actor.OrgID == uuid.Nil {
		return analysisProblem{domainerror.Problem(ctx, 401, "UNAUTHORIZED", "Нужна сессия клиента.")}, nil
	}
	a, p := s.readAnalysis(ctx, model.GetDocumentContentParams{OrgID: actor.OrgID, ApplicationID: req.ApplicationId, DocumentID: req.DocumentId})
	if p != nil {
		return p, nil
	}
	return a, nil
}

func (s *server) GetInternalApplicationDocumentAnalysis(ctx context.Context, req generated.GetInternalApplicationDocumentAnalysisRequestObject) (generated.GetInternalApplicationDocumentAnalysisResponseObject, error) {
	staff, ok := middleware.Staff(ctx)
	if !ok {
		return analysisProblem{domainerror.Problem(ctx, 401, "UNAUTHORIZED", "Нужна сессия сотрудника.")}, nil
	}
	a, p := s.readAnalysis(ctx, model.GetDocumentContentParams{
		ApplicationID: req.ApplicationId, DocumentID: req.DocumentId, AllowPartnerIntake: staff.Role == "ANALYST",
	})
	if p != nil {
		return p, nil
	}
	return a, nil
}

func (s *server) readAnalysis(ctx context.Context, params model.GetDocumentContentParams) (analysisReply, *analysisProblem) {
	if params.ApplicationID == uuid.Nil || params.DocumentID == uuid.Nil {
		return analysisReply{}, &analysisProblem{domainerror.Problem(ctx, 400, "INVALID_DOCUMENT_REQUEST", "Проверьте идентификаторы заявки и документа.")}
	}
	if s.documentAnalysis == nil {
		return analysisReply{}, &analysisProblem{domainerror.Problem(ctx, 503, "ANALYSIS_UNAVAILABLE", "Проверка документа временно недоступна.")}
	}
	result, err := s.documentAnalysis.GetDocumentAnalysis(ctx, params)
	if err != nil {
		return analysisReply{}, &analysisProblem{domainerror.Map(ctx, err)}
	}
	if !s.showDocumentAnalysis {
		return analysisReply{}, &analysisProblem{domainerror.Problem(ctx, 404, "DOCUMENT_ANALYSIS_DISABLED", "Фоновая проверка документов выключена.")}
	}
	if result.DocumentID != params.DocumentID || result.ProfileVersion == "" || result.Revision < 0 || len(result.SHA256) != 64 {
		return analysisReply{}, &analysisProblem{domainerror.Map(ctx, errors.New("inconsistent document analysis identity"))}
	}
	var a common.DocumentAnalysis
	switch common.DocumentAnalysisState(result.State) {
	case common.Ready, common.Partial, common.NeedsReview:
		if err := json.Unmarshal(result.Report, &a); err != nil || string(a.State) != result.State || a.Checks == nil || a.Fields == nil {
			return analysisReply{}, &analysisProblem{domainerror.Map(ctx, errors.New("inconsistent analysis report"))}
		}
		for _, check := range a.Checks {
			if !check.Status.Valid() || check.Code == "" {
				return analysisReply{}, &analysisProblem{domainerror.Map(ctx, errors.New("invalid analysis check"))}
			}
		}
	default:
		if len(result.Report) > 0 {
			return analysisReply{}, &analysisProblem{domainerror.Map(ctx, errors.New("unexpected analysis report"))}
		}
	}
	a.State = common.DocumentAnalysisState(result.State)
	if !a.State.Valid() {
		return analysisReply{}, &analysisProblem{domainerror.Map(ctx, errors.New("unknown analysis state"))}
	}
	a.DocumentId = result.DocumentID
	if len(result.ReplyToDocumentIDs) > 0 {
		a.ReplyToDocumentIds = &result.ReplyToDocumentIDs
	}
	a.Sha256 = result.SHA256
	a.ProfileVersion = result.ProfileVersion
	a.Revision = result.Revision
	a.CompletedAt = result.CompletedAt
	if result.ErrorCode != "" {
		a.ErrorCode = &result.ErrorCode
	}
	if a.Fields == nil {
		a.Fields = []common.DocumentAnalysisField{}
	}
	if a.Checks == nil {
		a.Checks = []common.DocumentAnalysisCheck{}
	}
	return analysisReply{a}, nil
}
