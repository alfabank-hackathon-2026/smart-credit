package container

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	assistantclient "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/client/assistant"
	bureauclient "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/client/bureau"
	scoringclient "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/client/scoring"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/config"
	clientevents "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/consumer/clientevents"
	counteroffer "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/counteroffer"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http"
	assessmenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/assessment"
	documenthandler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/case/document"
	counterofferhandler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/counteroffer"
	loanhandler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/loan"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/partnercollection"
	jwtverifier "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/postgres"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/partnerintake"
	caserepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/case"
	catalogrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/catalog"
	decisionrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/decision"
	disbursementrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/disbursement"
	enrichmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/enrichment"
	loanrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	offerexpiryrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/offerexpiry"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/outbox"
	receiverepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/receive"
	scoringrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/scoring"
	validationrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/validation"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
	auditcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/audit"
	decidecase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
	listcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/list"
	receivecase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
	summarycase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/summary"
	takecase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/take"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
	scoringstage "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/scoring"
	validationstage "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/validation"
	catalogworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/catalog"
	decisionworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/decision"
	disbursementworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/disbursement"
	enrichmentworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/enrichment"
	offerexpiryworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/offerexpiry"
	outboxworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/outbox"
	scoringworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/scoring"
	validationworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/validation"
)

type Container struct {
	PartnerStream      *partnerstream.Worker
	DB                 *pgxpool.Pool
	Transactions       *transaction.Manager
	Scoring            *scoringrepository.Repository
	ScoringWorker      *scoringworker.Worker
	DecisionWorker     *decisionworker.Worker
	DisbursementWorker *disbursementworker.Worker
	OfferExpiryWorker  *offerexpiryworker.Worker
	CatalogWorker      *catalogworker.Worker
	EnrichmentWorker   *enrichmentworker.Worker
	ValidationWorker   *validationworker.Worker
	OutboxWorker       *outboxworker.Worker
	LoanOutboxWorker   *outboxworker.Worker
	ClientEvents       *clientevents.Consumer
	PartnerEvents      *partnerevents.Relay
	HTTPHandler        http.Handler
	scoringClient      *scoringclient.Client
	bureauClient       *bureauclient.Client
	assistantClient    *assistantclient.Client
	outboxPublisher    *outboxworker.KafkaPublisher

	closeOnce sync.Once
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*Container, error) {
	db, err := postgres.New(ctx, postgres.Config{
		URL:               cfg.Database.URL,
		ConnectTimeout:    cfg.Database.ConnectTimeout,
		MaxConnections:    cfg.Database.MaxConnections,
		MinConnections:    cfg.Database.MinConnections,
		MaxConnLifetime:   cfg.Database.MaxConnLifetime,
		MaxConnIdleTime:   cfg.Database.MaxConnIdleTime,
		HealthCheckPeriod: cfg.Database.HealthCheckPeriod,
	})
	if err != nil {
		return nil, fmt.Errorf("create postgres dependency: %w", err)
	}
	caseRepository := caserepository.New(db)
	caseRepository.EnableCounterofferReview(cfg.CounterofferReviewEnabled)
	listCases := listcase.New(caseRepository)
	getCase := getcase.New(caseRepository)
	transactions := transaction.New(db)
	catalogRepository := catalogrepository.New(db, transactions)
	validationCases := validationrepository.New(db)
	validation := validationworker.New(validationstage.New(validationCases, transactions))
	loanUseCase := servicing.New(loanrepository.New(db), transactions)
	receiveCases := receivecase.New(receiverepository.New(db), transactions)
	brokerAddresses := strings.Split(cfg.KafkaBrokers, ",")
	for index := range brokerAddresses {
		brokerAddresses[index] = strings.TrimSpace(brokerAddresses[index])
	}
	consumer, err := clientevents.New(brokerAddresses, cfg.KafkaGroup, &clientevents.Router{Applications: receiveCases, Loans: loanUseCase})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	scoringAttempts := scoringrepository.New(db, transactions)
	enrichmentResults := enrichmentrepository.New(db, transactions)
	takeCase := takecase.New(caseRepository, transactions)
	auditCase := auditcase.New(caseRepository)
	var client *scoringclient.Client
	var worker *scoringworker.Worker
	var bureau *bureauclient.Client
	var assistant *assistantclient.Client
	var enrichment *enrichmentworker.Worker
	if cfg.ScoringTarget != "" {
		client, err = scoringclient.Dial(cfg.ScoringTarget)
		if err != nil {
			consumer.Close()
			db.Close()
			return nil, fmt.Errorf("create scoring dependency: %w", err)
		}
		worker = scoringworker.New(scoringAttempts, scoringstage.New(scoringAttempts, client), scoringAttempts)
	}
	if cfg.BureauTarget != "" {
		bureau, err = bureauclient.Dial(cfg.BureauTarget)
		if err != nil {
			consumer.Close()
			if client != nil {
				_ = client.Close()
			}
			db.Close()
			return nil, fmt.Errorf("create bureau dependency: %w", err)
		}
		enrichment = enrichmentworker.New(enrichmentResults, bureau)
	}
	if cfg.AssistantTarget != "" {
		assistant, err = assistantclient.Dial(cfg.AssistantTarget, cfg.AssistantTimeout)
		if err != nil {
			logger.Warn("Assistant transport unavailable, using bank templates")
		}
	}
	publisher, err := outboxworker.NewKafkaPublisher(brokerAddresses, logger)
	if err != nil {
		consumer.Close()
		if client != nil {
			_ = client.Close()
		}
		if bureau != nil {
			_ = bureau.Close()
		}
		if assistant != nil {
			_ = assistant.Close()
		}
		db.Close()
		return nil, fmt.Errorf("create bank outbox publisher: %w", err)
	}

	var explainer decidecase.Assistant
	if assistant != nil {
		explainer = assistant
	}
	decideCase := decidecase.New(caseRepository, transactions, explainer)
	var summarizer summarycase.Assistant
	if assistant != nil {
		summarizer = assistant
	}
	var loanRelay *outboxworker.Worker
	if cfg.LoanEventsEnabled {
		loanRelay = outboxworker.New(outboxrepository.NewLoan(db), publisher)
	}
	partnerRelay, err := partnerevents.New(db, brokerAddresses, cfg.KafkaGroup+"-partner-settlements", []string{"partner.settlements.agent"}, settlement.New().Apply)
	intakes := partnerintake.New(db)
	var stream *partnerstream.Worker
	if err == nil {
		topics := []string{partnerintake.IncomingTopic}
		handle := intakes.Handle
		if cfg.CounterofferReviewEnabled {
			reviews := counteroffer.New(db, transactions)
			topics = append(topics, "partner.counteroffer.client", "partner.counteroffer.decisions")
			handle = func(ctx context.Context, event *partnerpb.PartnerEvent) error {
				switch event.GetPayload().(type) {
				case *partnerpb.PartnerEvent_CounterofferRouted, *partnerpb.PartnerEvent_CounterofferDecisionAuthorized:
					return reviews.Handle(ctx, event)
				default:
					return intakes.Handle(ctx, event)
				}
			}
		}
		stream, err = partnerstream.New(db, brokerAddresses, cfg.KafkaGroup+"-partner-intake", topics, handle)
	}
	if err != nil {
		if partnerRelay != nil {
			partnerRelay.Close()
		}
		consumer.Close()
		publisher.Close()
		if client != nil {
			_ = client.Close()
		}
		if bureau != nil {
			_ = bureau.Close()
		}
		if assistant != nil {
			_ = assistant.Close()
		}
		db.Close()
		return nil, fmt.Errorf("create partner relay: %w", err)
	}
	return &Container{
		PartnerEvents:      partnerRelay,
		PartnerStream:      stream,
		DB:                 db,
		Transactions:       transactions,
		Scoring:            scoringAttempts,
		ScoringWorker:      worker,
		DecisionWorker:     decisionworker.New(decisionrepository.New(db, transactions)),
		DisbursementWorker: disbursementworker.New(disbursementrepository.New(db, transactions)),
		OfferExpiryWorker:  offerexpiryworker.New(offerexpiryrepository.New(db, transactions)),
		CatalogWorker:      catalogworker.New(catalogRepository),
		EnrichmentWorker:   enrichment,
		ValidationWorker:   validation,
		LoanOutboxWorker:   loanRelay,
		OutboxWorker:       outboxworker.New(outboxrepository.New(db), publisher),
		ClientEvents:       consumer,
		HTTPHandler:        telemetry.HTTP(authmiddleware.RequireEmployee(jwtverifier.New(cfg.JWT), loanhandler.New(loanUseCase).Wrap(assessmenthandler.New(db, transactions, cfg.AssistantTarget).Wrap(httpapi.New(logger, db, cfg.ReadinessTimeout, listCases, getCase, takeCase, decideCase, auditCase, summarycase.New(caseRepository, summarizer), catalogRepository, documenthandler.New(getCase, cfg.ClientDocumentURL, cfg.ClientDocumentTimeout, intakes), partnercollection.New(intakes), counterofferhandler.New(db, transactions, caseRepository, cfg.CounterofferReviewEnabled))))), logger),
		scoringClient:      client,
		bureauClient:       bureau,
		assistantClient:    assistant,
		outboxPublisher:    publisher,
	}, nil
}

func (c *Container) Close() {
	if c == nil {
		return
	}

	c.closeOnce.Do(func() {
		if c.PartnerStream != nil {
			c.PartnerStream.Close()
		}
		if c.PartnerEvents != nil {
			c.PartnerEvents.Close()
		}
		if c.ClientEvents != nil {
			c.ClientEvents.Close()
		}
		if c.outboxPublisher != nil {
			c.outboxPublisher.Close()
		}
		if c.scoringClient != nil {
			_ = c.scoringClient.Close()
		}
		if c.bureauClient != nil {
			_ = c.bureauClient.Close()
		}
		if c.assistantClient != nil {
			_ = c.assistantClient.Close()
		}
		if c.DB != nil {
			c.DB.Close()
		}
	})
}
