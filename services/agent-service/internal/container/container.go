package container

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/consumer/clientassistance"
	httpapi "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/postgres"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	processedrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/processed"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assistance/receive"
)

type Container struct {
	DB               *pgxpool.Pool
	ClientAssistance *clientassistance.Consumer
	HTTPHandler      http.Handler
}

func New(ctx context.Context, cfg config.Config) (*Container, error) {
	db, err := postgres.New(ctx, cfg.Database)
	if err != nil {
		return nil, err
	}
	receiver := receive.New(transaction.New(db), processedrepository.New(db), assistancerepository.New(db),
		assignmentrepository.New(db), outboxrepository.New(db))
	brokers := strings.Split(cfg.KafkaBrokers, ",")
	for i := range brokers {
		brokers[i] = strings.TrimSpace(brokers[i])
	}
	consumer, err := clientassistance.New(brokers, cfg.KafkaConsumerGroup, receiver)
	if err != nil {
		db.Close()

		return nil, fmt.Errorf("create assistance consumer: %w", err)
	}

	return &Container{
		DB:               db,
		ClientAssistance: consumer,
		HTTPHandler:      httpapi.New(db, consumer, cfg.ReadinessTimeout, jwt.New(cfg.JWT)),
	}, nil
}

func (c *Container) Close() {
	c.ClientAssistance.Close()
	c.DB.Close()
}
