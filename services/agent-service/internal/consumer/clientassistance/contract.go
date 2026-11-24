package clientassistance

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -out mocks_test.go . Receiver broker:BrokerMock

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Receiver interface {
	Execute(context.Context, model.AssistanceEvent) (model.ReceiveOutcome, error)
}

type broker interface {
	PollRecords(context.Context, int) kgo.Fetches
	CommitRecords(context.Context, ...*kgo.Record) error
	AllowRebalance()
	CloseAllowingRebalance()
	Ping(context.Context) error
}
