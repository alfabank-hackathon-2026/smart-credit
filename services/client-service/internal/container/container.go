package container

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/agentevents"
	bankevents "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/bankevents"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/stream"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http"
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
	loanhandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/loan"
	productget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product/get"
	productlist "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product/list"
	workflowhandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/infra/postgres"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/origination"
	applicationrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	assistancerepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/company"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/documentjobs"
	loanrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/loan"
	productrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/product"
	workflowrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	cancelapplication "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/cancel"
	createapplication "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/create"
	deleteapplication "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/delete"
	addapplicationdocument "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/document"
	getdocumentcontent "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/document/content"
	getapplication "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/get"
	provideinfo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/info"
	listapplications "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/list"
	acceptoffer "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/offer/accept"
	declineoffer "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/offer/decline"
	signcontract "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/sign"
	submitapplication "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/submit"
	gettimeline "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/timeline"
	updateapplication "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/update"
	useassistance "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/assistance"
	getcompany "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/company/get"
	updatecompany "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/company/update"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
	getproduct "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/product/get"
	listproducts "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/product/list"
	workflowcase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentanalysis"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentcleanup"
	clientoutbox "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/outbox"
)

type Container struct {
	Counteroffer     *origination.Service
	Partner          *partnerstream.Worker
	DB               *pgxpool.Pool
	HTTPHandler      http.Handler
	DocumentAnalysis *documentanalysis.Worker
	DocumentCleanup  *documentcleanup.Worker
	Outbox           *clientoutbox.Worker
	BankEvents       *stream.Consumer
	AgentEvents      *stream.Consumer
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*Container, error) {
	serviceIdentity, err := jwt.NewServiceVerifier(cfg.AgentServiceJWT)
	if err != nil {
		return nil, fmt.Errorf("create agent service JWT verifier: %w", err)
	}
	signer, err := partneridentity.NewSigner(cfg.PartnerKeyPath, cfg.PartnerKeyID, "client-service", "agent-service", "partner-invitations")
	if err != nil {
		return nil, err
	}
	agency, err := partneridentity.NewVerifier(cfg.AgentServiceJWT.PublicKeyPath, cfg.AgentServiceJWT.KeyID, cfg.AgentServiceJWT.Issuer, "client-service", "linked-case-access")
	if err != nil {
		return nil, err
	}
	reviewVerifier, err := partneridentity.NewVerifier(cfg.AgentServiceJWT.PublicKeyPath, cfg.AgentServiceJWT.KeyID, "agent-service", "client-service", "counteroffer-review")
	if err != nil {
		return nil, err
	}
	reviewSigner, err := partneridentity.NewSigner(cfg.PartnerKeyPath, cfg.PartnerKeyID, "client-service", "agent-service", "counteroffer-availability")
	if err != nil {
		return nil, err
	}
	userIdentity := jwt.New(cfg.JWT)
	db, err := postgres.New(ctx, cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("create postgres dependency: %w", err)
	}
	documentStorage, err := storage.New(cfg.S3)
	if err != nil {
		db.Close()
		return nil, err
	}
	applicationRepository := applicationrepo.New(applicationrepo.Adapt(db), documentStorage).WithDocumentAnalysis(cfg.DocumentAnalysisMode)
	workflowRepository := workflowrepo.New(db, documentStorage)
	workflowRepository.SetDocumentAnalysisMode(cfg.DocumentAnalysisMode)
	if err := applicationRepository.RestoreDocumentTransfers(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("restore historical document transfers: %w", err)
	}
	assistanceRepository := assistancerepo.New(db)
	if err := assistanceRepository.ReconcileTerminalHistory(ctx); err != nil {
		db.Close()
		return nil, err
	}
	loanRepository := loanrepo.New(db)
	brokers := strings.Split(cfg.KafkaBrokers, ",")
	for index := range brokers {
		brokers[index] = strings.TrimSpace(brokers[index])
	}
	outbox, err := clientoutbox.New(db, brokers, cfg.LoanEventsEnabled)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("create client outbox relay: %w", err)
	}
	bankEvents, err := bankevents.New(brokers, cfg.KafkaConsumerGroup, bankevents.NewProjection(db))
	if err != nil {
		outbox.Close()
		db.Close()
		return nil, fmt.Errorf("create bank events consumer: %w", err)
	}
	agentEvents, err := agentevents.New(db, brokers, cfg.KafkaConsumerGroup+"-assignments")
	if err != nil {
		bankEvents.Close()
		outbox.Close()
		db.Close()
		return nil, fmt.Errorf("create agent events consumer: %w", err)
	}
	var analysisWorker *documentanalysis.Worker
	if documentjobs.Enabled(cfg.DocumentAnalysisMode) {
		analysisWorker = documentanalysis.New(db, documentStorage).
			WithExtractor(cfg.DocumentExtractorURL).
			WithAssistant(cfg.AssistantTarget).
			WithDocumentChunkConcurrency(cfg.DocumentParseSlots)
	}
	var partnerRoutes httpapi.PartnerRoutes
	var partnerWorker *partnerstream.Worker
	var reviewService *origination.Service
	partnerService := origination.New(db, documentStorage, userIdentity, signer, agency, cfg.PartnerAgentURL).WithWorkflowVerifier(serviceIdentity).WithDocumentAnalysis(cfg.DocumentAnalysisMode).WithCounteroffer(reviewVerifier, reviewSigner)
	partnerRoutes = partnerService
	if signer != nil {
		reviewService = partnerService
		partnerRoutes = partnerService
		assistanceRepository.RequirePartnerOrigin()
		partnerWorker, err = partnerstream.New(db, brokers, cfg.KafkaConsumerGroup+"-partner", []string{origination.OriginAgent, origination.IntakeBank, origination.ReviewBank, origination.ReviewAgent}, partnerService.HandleEvent)
		if err != nil {
			agentEvents.Close()
			bankEvents.Close()
			outbox.Close()
			db.Close()
			return nil, err
		}
	}
	return &Container{
		Counteroffer:     reviewService,
		Partner:          partnerWorker,
		DocumentAnalysis: analysisWorker,
		AgentEvents:      agentEvents,
		DB:               db,
		DocumentCleanup:  documentcleanup.New(db, documentStorage),
		Outbox:           outbox,
		BankEvents:       bankEvents,
		HTTPHandler: telemetry.HTTP(httpapi.New(httpapi.Params{
			DB:                      db,
			Partner:                 partnerRoutes,
			Workflow:                workflowhandler.New(workflowcase.New(workflowRepository), serviceIdentity, userIdentity),
			Loans:                   loanhandler.New(loanusecase.New(loanRepository), loanusecase.NewWriter(loanRepository)),
			Assessment:              assessmenthandler.New(db, cfg.AssistantTarget, applicationRepository.GetHelp),
			Assistance:              assistancehandler.New(useassistance.New(assistanceRepository)),
			AssistanceAccess:        assistancehandler.NewAccess(useassistance.NewAccessChecker(assistanceRepository), serviceIdentity, userIdentity),
			ReadinessTimeout:        cfg.ReadinessTimeout,
			Verifier:                userIdentity,
			CompanyGet:              companyget.New(getcompany.New(company.New(db))),
			CompanyUpdate:           companyupdate.New(updatecompany.New(company.New(db))),
			ApplicationCreate:       applicationcreate.New(createapplication.New(applicationRepository)),
			ApplicationDelete:       applicationdelete.New(deleteapplication.New(applicationRepository)),
			ApplicationCancel:       applicationcancel.New(cancelapplication.New(applicationRepository)),
			ApplicationDocument:     applicationdocument.New(addapplicationdocument.New(applicationRepository)),
			DocumentAnalysis:        applicationRepository,
			ShowDocumentAnalysis:    cfg.DocumentAnalysisMode == "on",
			DocumentContent:         documentcontent.New(getdocumentcontent.New(applicationRepository)),
			ApplicationGet:          applicationget.New(getapplication.New(applicationRepository)),
			ApplicationList:         applicationlist.New(listapplications.New(applicationRepository)),
			ApplicationTimeline:     applicationtimeline.New(gettimeline.New(applicationRepository)),
			ApplicationOfferAccept:  applicationofferaccept.New(acceptoffer.New(applicationRepository)),
			ApplicationOfferDecline: applicationofferdecline.New(declineoffer.New(applicationRepository)),
			ApplicationSign:         applicationsign.New(signcontract.New(applicationRepository)),
			ApplicationSubmit:       applicationsubmit.New(submitapplication.New(applicationRepository), logger),
			ApplicationInfo:         applicationinfo.New(provideinfo.New(applicationRepository)),
			ApplicationUpdate:       applicationupdate.New(updateapplication.New(applicationRepository)),
			ProductGet:              productget.New(getproduct.New(productrepo.New(db))),
			ProductList:             productlist.New(listproducts.New(productrepo.New(db))),
		}), logger),
	}, nil
}

func (c *Container) Close() {
	if c.Partner != nil {
		c.Partner.Close()
	}
	if c.Outbox != nil {
		c.Outbox.Close()
	}
	if c.AgentEvents != nil {
		c.AgentEvents.Close()
	}
	if c.BankEvents != nil {
		c.BankEvents.Close()
	}
	c.DB.Close()
}
