package container

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/client/clientservice"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/consumer/clientassistance"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http"
	workflowhandler "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
	kafkapublisher "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/kafka"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/postgres"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/servicejwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	activationrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/activation"
	agentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/agent"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/coins"
	idempotencyrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/idempotency"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	processedrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/processed"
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
	consumer, err := clientassistance.New(brokers, cfg.KafkaConsumerGroup, receiver)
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

	return &Container{
		DB:       db,
		Dispatch: dispatchworker.New(dispatcher, cfg.Dispatch.PollInterval, cfg.Dispatch.OperationTimeout),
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
		HTTPHandler: httpapi.New(
			db,
			consumer,
			cfg.ReadinessTimeout,
			jwt.New(cfg.JWT),
			read.New(assignments, access, cfg.ClientAccess.ReadTimeout),
			respond.New(transactions, requests, assignments, idempotencyrepository.New(db), events),
			coins.New(db),
			workflowhandler.New(read.New(assignments, access, cfg.ClientAccess.ReadTimeout), access),
		),
	}, nil
}

func (c *Container) Close() {
	c.publisher.Close()
	c.ClientAssistance.Close()
	c.DB.Close()
}
