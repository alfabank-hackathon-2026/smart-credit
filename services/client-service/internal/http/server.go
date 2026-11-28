package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated"
	assistanceapi "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/assistance"
	applicationcancel "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/cancel"
	applicationcreate "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/create"
	applicationdelete "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/delete"
	applicationdocument "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/document"
	documentcontent "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/document/content"
	applicationget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/get"
	applicationinfo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/info"
	applicationlist "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/list"
	applicationofferaccept "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/offer/accept"
	applicationofferdecline "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/offer/decline"
	applicationsign "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/sign"
	applicationsubmit "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/submit"
	applicationtimeline "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/timeline"
	applicationupdate "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/update"
	assessmenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assessment"
	assistancehandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/assistance"
	companyget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/company/get"
	companyupdate "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/company/update"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/domainerror"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/health"
	loanhandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	productget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product/get"
	productlist "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product/list"
	workflowhandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/workflow"
)

type server struct {
	documentAnalysis        analysisReader
	showDocumentAnalysis    bool
	health                  *health.Handler
	company                 *companyget.Handler
	update                  *companyupdate.Handler
	application             *applicationcreate.Handler
	applicationDelete       *applicationdelete.Handler
	applicationCancel       *applicationcancel.Handler
	applicationDocument     *applicationdocument.Handler
	documentContent         *documentcontent.Handler
	applicationGet          *applicationget.Handler
	applicationList         *applicationlist.Handler
	applicationTimeline     *applicationtimeline.Handler
	applicationOfferAccept  *applicationofferaccept.Handler
	applicationOfferDecline *applicationofferdecline.Handler
	applicationSign         *applicationsign.Handler
	applicationSubmit       *applicationsubmit.Handler
	applicationInfo         *applicationinfo.Handler
	applicationUpdate       *applicationupdate.Handler
	product                 *productget.Handler
	products                *productlist.Handler
}

var _ generated.StrictServerInterface = (*server)(nil)

type PartnerRoutes interface {
	http.Handler
	IsRoute(string) bool
	WrapBorrowerCommands(http.Handler) http.Handler
}

type Params struct {
	DocumentAnalysis        analysisReader
	ShowDocumentAnalysis    bool
	Partner                 PartnerRoutes
	Workflow                *workflowhandler.Handler
	Loans                   *loanhandler.Handler
	Assessment              *assessmenthandler.Handler
	Assistance              *assistancehandler.Handler
	AssistanceAccess        *assistancehandler.AccessHandler
	DB                      health.Pinger
	ReadinessTimeout        time.Duration
	Verifier                middleware.Verifier
	CompanyGet              *companyget.Handler
	CompanyUpdate           *companyupdate.Handler
	ApplicationCreate       *applicationcreate.Handler
	ApplicationDelete       *applicationdelete.Handler
	ApplicationCancel       *applicationcancel.Handler
	ApplicationDocument     *applicationdocument.Handler
	DocumentContent         *documentcontent.Handler
	ApplicationGet          *applicationget.Handler
	ApplicationList         *applicationlist.Handler
	ApplicationTimeline     *applicationtimeline.Handler
	ApplicationOfferAccept  *applicationofferaccept.Handler
	ApplicationOfferDecline *applicationofferdecline.Handler
	ApplicationSign         *applicationsign.Handler
	ApplicationSubmit       *applicationsubmit.Handler
	ApplicationInfo         *applicationinfo.Handler
	ApplicationUpdate       *applicationupdate.Handler
	ProductGet              *productget.Handler
	ProductList             *productlist.Handler
}

func New(params Params) http.Handler {
	strictHandler := generated.NewStrictHandlerWithOptions(&server{
		documentAnalysis: params.DocumentAnalysis, showDocumentAnalysis: params.ShowDocumentAnalysis,
		health:                  health.New(params.DB, params.ReadinessTimeout),
		company:                 params.CompanyGet,
		update:                  params.CompanyUpdate,
		application:             params.ApplicationCreate,
		applicationDelete:       params.ApplicationDelete,
		applicationCancel:       params.ApplicationCancel,
		applicationDocument:     params.ApplicationDocument,
		documentContent:         params.DocumentContent,
		applicationGet:          params.ApplicationGet,
		applicationList:         params.ApplicationList,
		applicationTimeline:     params.ApplicationTimeline,
		applicationOfferAccept:  params.ApplicationOfferAccept,
		applicationOfferDecline: params.ApplicationOfferDecline,
		applicationSign:         params.ApplicationSign,
		applicationSubmit:       params.ApplicationSubmit,
		applicationInfo:         params.ApplicationInfo,
		applicationUpdate:       params.ApplicationUpdate,
		product:                 params.ProductGet,
		products:                params.ProductList,
	}, nil, generated.StrictHTTPServerOptions{
		ResponseErrorHandlerFunc: responseErrorHandler,
		RequestErrorHandlerFunc:  requestErrorHandler,
	})
	router := chi.NewRouter()
	router.Use(telemetry.CaptureRoute)
	router.Use(documentdelivery.Preference)
	handler := generated.HandlerWithOptions(strictHandler, generated.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: requestErrorHandler})
	if params.Assistance != nil {
		assistanceapi.HandlerWithOptions(params.Assistance, assistanceapi.ChiServerOptions{BaseRouter: router, ErrorHandlerFunc: requestErrorHandler})
	}
	if params.Loans != nil {
		params.Loans.Register(router)
	}
	if params.Workflow != nil {
		params.Workflow.RegisterClient(router)
	}
	clientHandler := handler
	if params.Assessment != nil {
		clientHandler = params.Assessment.Wrap(handler)
	}
	if params.Partner != nil {
		clientHandler = params.Partner.WrapBorrowerCommands(clientHandler)
	}
	protected := middleware.RequireClient(params.Verifier, middleware.ProfileJSON(clientHandler))
	var agentCabinet http.Handler
	if params.Assessment != nil {
		agentCabinet = middleware.RequireAgent(params.Verifier, http.HandlerFunc(params.Assessment.Cabinet))
	}
	staffOnly := middleware.RequireStaff(params.Verifier, handler)
	assistanceInternal := chi.NewRouter()
	assistanceInternal.Use(telemetry.CaptureRoute)
	if params.AssistanceAccess != nil {
		params.AssistanceAccess.Register(assistanceInternal)
	}
	if params.Workflow != nil {
		params.Workflow.RegisterInternal(assistanceInternal)
	}
	return domainerror.Trace(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/help" && agentCabinet != nil {
			agentCabinet.ServeHTTP(w, r)
			return
		}
		if params.Partner != nil && params.Partner.IsRoute(r.URL.Path) {
			params.Partner.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			handler.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/internal/client/assistances/") {
			assistanceInternal.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/internal/client/") {
			staffOnly.ServeHTTP(w, r)
			return
		}
		protected.ServeHTTP(w, r)
	}))
}

func (s *server) ClientHealth(ctx context.Context, request generated.ClientHealthRequestObject) (generated.ClientHealthResponseObject, error) {
	return s.health.Health(ctx, request)
}

func (s *server) ClientReady(ctx context.Context, request generated.ClientReadyRequestObject) (generated.ClientReadyResponseObject, error) {
	return s.health.Ready(ctx, request)
}

func responseErrorHandler(w http.ResponseWriter, r *http.Request, err error) {
	domainerror.Write(w, domainerror.Map(r.Context(), err))
}

func requestErrorHandler(w http.ResponseWriter, r *http.Request, _ error) {
	domainerror.Write(w, domainerror.Problem(r.Context(), http.StatusBadRequest, "BAD_REQUEST", "Некорректный запрос."))
}

func (s *server) GetCompany(ctx context.Context, request generated.GetCompanyRequestObject) (generated.GetCompanyResponseObject, error) {
	return s.company.Handle(ctx, request)
}

func (s *server) UpdateCompany(ctx context.Context, request generated.UpdateCompanyRequestObject) (generated.UpdateCompanyResponseObject, error) {
	return s.update.Handle(ctx, request)
}

func (s *server) CreateApplication(ctx context.Context, request generated.CreateApplicationRequestObject) (generated.CreateApplicationResponseObject, error) {
	return s.application.Handle(ctx, request)
}

func (s *server) AddApplicationDocument(ctx context.Context, request generated.AddApplicationDocumentRequestObject) (generated.AddApplicationDocumentResponseObject, error) {
	return s.applicationDocument.Handle(ctx, request)
}

func (s *server) GetInternalApplicationDocumentContent(ctx context.Context, request generated.GetInternalApplicationDocumentContentRequestObject) (generated.GetInternalApplicationDocumentContentResponseObject, error) {
	return s.documentContent.Handle(ctx, request)
}

func (s *server) GetApplication(ctx context.Context, request generated.GetApplicationRequestObject) (generated.GetApplicationResponseObject, error) {
	return s.applicationGet.Handle(ctx, request)
}

func (s *server) ListApplications(ctx context.Context, request generated.ListApplicationsRequestObject) (generated.ListApplicationsResponseObject, error) {
	return s.applicationList.Handle(ctx, request)
}

func (s *server) SubmitApplication(ctx context.Context, request generated.SubmitApplicationRequestObject) (generated.SubmitApplicationResponseObject, error) {
	return s.applicationSubmit.Handle(ctx, request)
}

func (s *server) ProvideInfo(ctx context.Context, request generated.ProvideInfoRequestObject) (generated.ProvideInfoResponseObject, error) {
	return s.applicationInfo.Handle(ctx, request)
}

func (s *server) AcceptOffer(ctx context.Context, request generated.AcceptOfferRequestObject) (generated.AcceptOfferResponseObject, error) {
	return s.applicationOfferAccept.Handle(ctx, request)
}

func (s *server) DeclineOffer(ctx context.Context, request generated.DeclineOfferRequestObject) (generated.DeclineOfferResponseObject, error) {
	return s.applicationOfferDecline.Handle(ctx, request)
}

func (s *server) SignContract(ctx context.Context, request generated.SignContractRequestObject) (generated.SignContractResponseObject, error) {
	return s.applicationSign.Handle(ctx, request)
}

func (s *server) UpdateApplication(ctx context.Context, request generated.UpdateApplicationRequestObject) (generated.UpdateApplicationResponseObject, error) {
	return s.applicationUpdate.Handle(ctx, request)
}

func (s *server) ListClientProducts(ctx context.Context, request generated.ListClientProductsRequestObject) (generated.ListClientProductsResponseObject, error) {
	return s.products.Handle(ctx, request)
}

func (s *server) GetClientProduct(ctx context.Context, request generated.GetClientProductRequestObject) (generated.GetClientProductResponseObject, error) {
	return s.product.Handle(ctx, request)
}

func (s *server) GetApplicationTimeline(ctx context.Context, request generated.GetApplicationTimelineRequestObject) (generated.GetApplicationTimelineResponseObject, error) {
	return s.applicationTimeline.Handle(ctx, request)
}

func (s *server) CancelApplication(ctx context.Context, request generated.CancelApplicationRequestObject) (generated.CancelApplicationResponseObject, error) {
	return s.applicationCancel.Handle(ctx, request)
}

func (s *server) DeleteApplication(ctx context.Context, request generated.DeleteApplicationRequestObject) (generated.DeleteApplicationResponseObject, error) {
	return s.applicationDelete.Handle(ctx, request)
}

func (s *server) GetApplicationDocumentContent(ctx context.Context, request generated.GetApplicationDocumentContentRequestObject) (generated.GetApplicationDocumentContentResponseObject, error) {
	return s.documentContent.HandleClient(ctx, request), nil
}
