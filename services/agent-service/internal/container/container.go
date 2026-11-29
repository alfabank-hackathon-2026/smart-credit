package container

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partneridentity"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/client/clientservice"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/consumer/clientassistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/counteroffer"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http"
	workflowhandler "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
	kafkapublisher "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/kafka"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/postgres"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/servicejwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/origination"
	activationrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/activation"
	agentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/agent"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/coins"
	idempotencyrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/idempotency"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	processedrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/processed"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/settlement"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/activate"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/dispatch"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/expire"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/read"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/respond"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assistance/receive"
	activationworker "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/worker/activation"
	dispatchworker "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/worker/dispatch"
	expirationworker "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/worker/expiration"
	outboxworker "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/worker/outbox"
)

type Container struct {
	Counteroffer     *counteroffer.Service
	PartnerEvents    *partnerevents.Relay
	Partner          *partnerstream.Worker
	DB               *pgxpool.Pool
	ClientAssistance *clientassistance.Consumer
	HTTPHandler      http.Handler
	Dispatch         *dispatchworker.Worker
	Activation       *activationworker.Worker
	Expiration       *expirationworker.Worker
	Outbox           *outboxworker.Worker
	publisher        *kafkapublisher.Publisher
}

func New(ctx context.Context, cfg config.Config) (*Container, error) {
	signer, err := servicejwt.New(cfg.ClientAccess.PrivateKeyPath, cfg.ClientAccess.KeyID, cfg.ClientAccess.Issuer)
	if err != nil {
		return nil, fmt.Errorf("create agent service identity: %w", err)
	}
	partnerVerifier, err := partneridentity.NewVerifier(cfg.PartnerClientPublicKeyPath, cfg.PartnerClientKeyID, "client-service", "agent-service", "partner-invitations")
	if err != nil {
		return nil, err
	}
	partnerSigner, err := partneridentity.NewSigner(cfg.ClientAccess.PrivateKeyPath, cfg.ClientAccess.KeyID, "agent-service", "client-service", "linked-case-access")
	if err != nil {
		return nil, err
	}
	reviewSigner, err := partneridentity.NewSigner(cfg.ClientAccess.PrivateKeyPath, cfg.ClientAccess.KeyID, "agent-service", "client-service", "counteroffer-review")
	if err != nil {
		return nil, err
	}
	availabilityVerifier, err := partneridentity.NewVerifier(cfg.PartnerClientPublicKeyPath, cfg.PartnerClientKeyID, "client-service", "agent-service", "counteroffer-availability")
	if err != nil {
		return nil, err
	}
	access := clientservice.New(cfg.ClientAccess.BaseURL, cfg.ClientAccess.Timeout, signer)

	db, err := postgres.New(ctx, cfg.Database)
	if err != nil {
		return nil, err
	}
	transactions := transaction.New(db)
	requests := assistancerepository.New(db)
	assignments := assignmentrepository.New(db)
	events := outboxrepository.New(db)
	receiver := receive.New(transactions, processedrepository.New(db), requests, assignments, events)
	dispatcher := dispatch.New(transactions, requests, agentrepository.New(db, cfg.Dispatch.ReassignmentCooldown), assignments, events,
		cfg.Dispatch.Capacity, cfg.Dispatch.OfferTTL, cfg.Dispatch.RetryDelay)
	brokers := strings.Split(cfg.KafkaBrokers, ",")
	for i := range brokers {
		brokers[i] = strings.TrimSpace(brokers[i])
	}
	consumer, err := clientassistance.New(brokers, cfg.KafkaConsumerGroup, origination.AssistanceReceiver{DB: db, Legacy: receiver})
	if err != nil {
		db.Close()

		return nil, fmt.Errorf("create assistance consumer: %w", err)
	}

	publisher, err := kafkapublisher.New(brokers, cfg.Outbox.OperationTimeout)
	if err != nil {
		consumer.Close()
		db.Close()

		return nil, err
	}

	settlements := settlement.New(db)
	if cfg.SettlementDemoNow != "" {
		demoNow, err := time.Parse(time.RFC3339, cfg.SettlementDemoNow)
		if err != nil {
			publisher.Close()
			consumer.Close()
			db.Close()
			return nil, err
		}
		settlements.Now = func() time.Time { return demoNow }
	}
	partnerRelay, err := partnerevents.New(db, brokers, cfg.KafkaConsumerGroup+"-settlements", []string{"partner.settlements.bank"}, settlements.Apply)
	if err != nil {
		publisher.Close()
		consumer.Close()
		db.Close()
		return nil, err
	}
	origin := origination.New(db, partnerVerifier, partnerSigner, cfg.ClientAccess.BaseURL, settlements)
	review := counteroffer.New(db, reviewSigner, availabilityVerifier, cfg.ClientAccess.BaseURL, cfg.ClientAccess.Timeout)
	partnerWorker, err := partnerstream.New(db, brokers, cfg.KafkaConsumerGroup+"-origination", []string{"partner.origination.client", "partner.counteroffer.client"}, func(ctx context.Context, e *partnerpb.PartnerEvent) error {
		if e.GetCounterofferRouted() != nil {
			return review.Consume(ctx, e)
		}
		return origin.Consume(ctx, e)
	})
	if err != nil {
		partnerRelay.Close()
		publisher.Close()
		consumer.Close()
		db.Close()
		return nil, err
	}
	verifier := jwt.New(cfg.JWT)
	handler := httpapi.New(db, consumer, cfg.ReadinessTimeout, verifier, read.New(assignments, access, cfg.ClientAccess.ReadTimeout), respond.New(transactions, requests, assignments, idempotencyrepository.New(db), events), coins.New(db), workflowhandler.New(read.New(assignments, access, cfg.ClientAccess.ReadTimeout), access).WithDB(db))
	handler = settlement.NewHandler(settlements, verifier).Wrap(handler)
	return &Container{
		Counteroffer:  review,
		PartnerEvents: partnerRelay,
		Partner:       partnerWorker,
		DB:            db,
		Dispatch:      dispatchworker.New(dispatcher, cfg.Dispatch.PollInterval, cfg.Dispatch.OperationTimeout),
		Expiration: expirationworker.New(
			expire.New(transactions, requests, assignments, events),
			cfg.Expiration.PollInterval,
			cfg.Expiration.OperationTimeout,
		),
		Activation: activationworker.New(
			activate.New(transactions, activationrepository.New(db), requests, assignments, access, events,
				cfg.Activation.LeaseDuration, cfg.Activation.RetryDelay),
			cfg.Activation.PollInterval, cfg.Activation.OperationTimeout,
		),
		Outbox:           outboxworker.New(events, publisher, cfg.Outbox),
		publisher:        publisher,
		ClientAssistance: consumer,
		HTTPHandler:      review.Wrap(origin.Wrap(handler, verifier), verifier),
	}, nil
}

func (c *Container) Close() {
	c.PartnerEvents.Close()
	c.Partner.Close()
	c.publisher.Close()
	c.ClientAssistance.Close()
	c.DB.Close()
}
